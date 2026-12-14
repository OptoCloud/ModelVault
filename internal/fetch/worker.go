// Package fetch runs the download queue: one item at a time, files resumed from .part files,
// every file checked against the hash its source publishes before it takes its final name.
package fetch

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/safepath"
	"github.com/OptoCloud/ModelVault/internal/store"
)

const (
	attempts     = 6
	stallTimeout = 2 * time.Minute
	checkEvery   = 6 * time.Hour
	partialDir   = ".partial"
)

type Worker struct {
	Store   *store.Store
	Root    string
	Space   Space
	HF      *hf.Client
	Civitai *civitai.Client
	HTTP    *http.Client
	Log     *slog.Logger

	wake     chan struct{}
	mu       sync.Mutex
	cancels  map[int64]context.CancelFunc
	progress map[int64]*atomic.Int64 // bytes of the file in flight, per running item
	speed    map[int64]*atomic.Int64 // bytes/s, smoothed
}

func (w *Worker) init() {
	w.wake = make(chan struct{}, 1)
	w.cancels = map[int64]context.CancelFunc{}
	w.progress = map[int64]*atomic.Int64{}
	w.speed = map[int64]*atomic.Int64{}
}

func NewWorker(w *Worker) *Worker { w.init(); return w }

// Wake nudges the loop after something was queued.
func (w *Worker) Wake() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// Cancel stops a running item; its .part files stay for a later resume.
func (w *Worker) Cancel(id int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if c, ok := w.cancels[id]; ok {
		c()
		return true
	}
	return false
}

// Live returns in-flight bytes and speed for a running item.
func (w *Worker) Live(id int64) (inFlight, bps int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p, ok := w.progress[id]; ok {
		inFlight = p.Load()
	}
	if s, ok := w.speed[id]; ok {
		bps = s.Load()
	}
	return
}

func (w *Worker) Run(ctx context.Context) {
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	lastCheck := time.Time{}
	for {
		for {
			it, err := w.Store.NextQueued(ctx)
			if err != nil {
				w.Log.Error("queue", "err", err)
				break
			}
			if it == nil || ctx.Err() != nil {
				break
			}
			w.process(ctx, it)
		}
		if time.Since(lastCheck) > 10*time.Minute {
			w.checkUpdates(ctx)
			lastCheck = time.Now()
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-tick.C:
		}
	}
}

func (w *Worker) process(parent context.Context, it *store.Item) {
	ctx, cancel := context.WithCancel(parent)
	prog, speed := &atomic.Int64{}, &atomic.Int64{}
	w.mu.Lock()
	w.cancels[it.ID], w.progress[it.ID], w.speed[it.ID] = cancel, prog, speed
	w.mu.Unlock()
	defer func() {
		cancel()
		w.mu.Lock()
		delete(w.cancels, it.ID)
		delete(w.progress, it.ID)
		delete(w.speed, it.ID)
		w.mu.Unlock()
	}()

	log := w.Log.With("item", it.ID, "repo", it.Repo, "rev", it.Revision)
	_ = w.Store.SetStatus(parent, it.ID, "running", "")
	log.Info("start")

	dest, err := w.destDir(it)
	if err != nil {
		_ = w.Store.SetStatus(parent, it.ID, "failed", err.Error())
		return
	}
	failed := 0
	for _, f := range it.Files {
		if f.Status == "done" {
			continue
		}
		prog.Store(0)
		got, err := w.fetchFile(ctx, it, f, dest, prog, speed)
		if ctx.Err() != nil {
			if parent.Err() != nil { // shutting down: resume on next start
				_ = w.Store.SetStatus(context.Background(), it.ID, "queued", "")
			} else {
				_ = w.Store.SetStatus(parent, it.ID, "cancelled", "partial files kept for resume")
			}
			log.Info("stopped")
			return
		}
		if err != nil {
			failed++
			log.Warn("file failed", "path", f.Path, "err", err)
			_ = w.Store.SetFile(parent, it.ID, f.Path, "failed", got, err.Error())
			if errors.Is(err, errNoSpace) {
				_ = w.Store.SetStatus(parent, it.ID, "failed", err.Error())
				return
			}
			continue
		}
		_ = w.Store.SetFile(parent, it.ID, f.Path, "done", got, "")
	}
	if failed > 0 {
		_ = w.Store.SetStatus(parent, it.ID, "failed", fmt.Sprintf("%d file(s) failed; retry resumes them", failed))
		return
	}
	if err := w.writeManifest(parent, it.ID, dest); err != nil {
		_ = w.Store.SetStatus(parent, it.ID, "failed", "manifest: "+err.Error())
		return
	}
	_ = os.Remove(filepath.Join(dest, partialDir)) // only if empty
	_ = w.Store.SetStatus(parent, it.ID, "done", "")
	log.Info("done")
}

func (w *Worker) destDir(it *store.Item) (string, error) {
	rel, err := safepath.Rel(it.Dest)
	if err != nil {
		return "", err
	}
	d, err := safepath.Under(w.Root, rel)
	if err != nil {
		return "", err
	}
	return d, os.MkdirAll(d, 0o755)
}

var errNoSpace = errors.New("not enough room")

type permanent struct{ error }

func (w *Worker) fetchFile(ctx context.Context, it *store.Item, f store.File, dest string, prog, speed *atomic.Int64) (string, error) {
	rel, err := safepath.Rel(f.Path)
	if err != nil {
		return "", err
	}
	final, err := safepath.Under(dest, rel)
	if err != nil {
		return "", err
	}
	part, err := safepath.Under(filepath.Join(dest, partialDir), rel+".part")
	if err != nil {
		return "", err
	}

	// Already there (another pick of the same revision, or a re-verify): check, never overwrite.
	if _, err := os.Stat(final); err == nil {
		got, ok, err := verifyFile(final, f)
		if err != nil {
			return "", err
		}
		if !ok {
			return got, permanent{fmt.Errorf("%s exists with different content; left alone", f.Path)}
		}
		return got, nil
	}

	var have int64
	if st, err := os.Stat(part); err == nil {
		have = st.Size()
	}
	if ok, u, err := w.Space.Allow(f.Size - have); err != nil {
		return "", err
	} else if !ok {
		return "", fmt.Errorf("%w: %s needs %s, %s left before the pool passes %.0f%%",
			errNoSpace, f.Path, human(f.Size-have), human(u.Room), u.MaxFill*100)
	}

	if err := os.MkdirAll(filepath.Dir(part), 0o755); err != nil {
		return "", err
	}
	var lastErr error
	for a := 0; a < attempts; a++ {
		if a > 0 {
			select {
			case <-ctx.Done():
				return "", ctx.Err()
			case <-time.After(time.Duration(5<<a) * time.Second):
			}
		}
		got, err := w.download(ctx, it, f, part, prog, speed)
		if err == nil {
			if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
				return got, err
			}
			if err := os.Rename(part, final); err != nil {
				return got, err
			}
			return got, nil
		}
		lastErr = err
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		var p permanent
		if errors.As(err, &p) {
			return got, err
		}
		w.Log.Info("retrying", "item", it.ID, "path", f.Path, "attempt", a+1, "err", err)
	}
	return "", lastErr
}

type hashers struct {
	sha  hash.Hash
	git  hash.Hash
	both io.Writer
}

func newHashers(f store.File) *hashers {
	h := &hashers{sha: sha256.New()}
	if f.GitOID != "" {
		h.git = sha1.New()
		fmt.Fprintf(h.git, "blob %d\x00", f.Size)
		h.both = io.MultiWriter(h.sha, h.git)
	} else {
		h.both = h.sha
	}
	return h
}

func (h *hashers) check(f store.File) (string, bool) {
	got := hex.EncodeToString(h.sha.Sum(nil))
	if f.SHA256 != "" {
		return got, strings.EqualFold(got, f.SHA256)
	}
	if h.git != nil {
		return got, hex.EncodeToString(h.git.Sum(nil)) == f.GitOID
	}
	return got, false // no published hash: refuse rather than archive unverified
}

func verifyFile(p string, f store.File) (string, bool, error) {
	fh, err := os.Open(p)
	if err != nil {
		return "", false, err
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return "", false, err
	}
	if st.Size() != f.Size {
		return "", false, nil
	}
	h := newHashers(f)
	if _, err := io.Copy(h.both, fh); err != nil {
		return "", false, err
	}
	got, ok := h.check(f)
	return got, ok, nil
}

func (w *Worker) download(ctx context.Context, it *store.Item, f store.File, part string, prog, speed *atomic.Int64) (string, error) {
	fh, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return "", err
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return "", err
	}
	off := st.Size()
	if off > f.Size {
		if err := fh.Truncate(0); err != nil {
			return "", err
		}
		off = 0
	}
	h := newHashers(f)
	if off > 0 { // resume: the bytes already here count toward the hash
		if _, err := io.Copy(h.both, io.NewSectionReader(fh, 0, off)); err != nil {
			return "", err
		}
	}
	prog.Store(off)

	if off < f.Size {
		rctx, cancel := context.WithCancel(ctx)
		defer cancel()
		req, err := http.NewRequestWithContext(rctx, http.MethodGet, f.URL, nil)
		if err != nil {
			return "", err
		}
		if off > 0 {
			req.Header.Set("Range", "bytes="+strconv.FormatInt(off, 10)+"-")
		}
		if it.Source == "civitai" {
			w.Civitai.Auth(req)
		} else {
			w.HF.Auth(req)
		}
		res, err := w.HTTP.Do(req)
		if err != nil {
			return "", err
		}
		defer res.Body.Close()
		switch res.StatusCode {
		case http.StatusPartialContent:
		case http.StatusOK:
			if off > 0 { // server ignored the range: start over
				if err := fh.Truncate(0); err != nil {
					return "", err
				}
				off = 0
				h = newHashers(f)
				prog.Store(0)
			}
		case http.StatusUnauthorized, http.StatusForbidden:
			return "", permanent{fmt.Errorf("%s: %s (gated, private, or the token lacks access)", f.Path, res.Status)}
		case http.StatusNotFound, http.StatusGone:
			return "", permanent{fmt.Errorf("%s: %s upstream", f.Path, res.Status)}
		default:
			return "", fmt.Errorf("%s: %s", f.Path, res.Status)
		}
		if _, err := fh.Seek(off, io.SeekStart); err != nil {
			return "", err
		}

		// Stall watchdog: a connection that stops sending is dropped and resumed.
		var lastRead atomic.Int64
		lastRead.Store(time.Now().UnixNano())
		done := make(chan struct{})
		defer close(done)
		go func() {
			t := time.NewTicker(5 * time.Second)
			defer t.Stop()
			var prev int64 = prog.Load()
			for {
				select {
				case <-done:
					return
				case <-t.C:
					cur := prog.Load()
					speed.Store((speed.Load()*3 + (cur-prev)/5) / 4)
					prev = cur
					if time.Since(time.Unix(0, lastRead.Load())) > stallTimeout {
						cancel()
						return
					}
				}
			}
		}()

		buf := make([]byte, 4<<20)
		mw := io.MultiWriter(fh, h.both)
		for {
			n, rerr := res.Body.Read(buf)
			if n > 0 {
				if off+int64(n) > f.Size {
					return "", fmt.Errorf("%s: upstream sent more than the published %d bytes", f.Path, f.Size)
				}
				if _, err := mw.Write(buf[:n]); err != nil {
					return "", err
				}
				off += int64(n)
				prog.Store(off)
				lastRead.Store(time.Now().UnixNano())
			}
			if rerr == io.EOF {
				break
			}
			if rerr != nil {
				if rctx.Err() != nil && ctx.Err() == nil {
					return "", fmt.Errorf("%s: stalled for %s", f.Path, stallTimeout)
				}
				return "", rerr
			}
		}
		if off != f.Size {
			return "", fmt.Errorf("%s: got %d of %d bytes", f.Path, off, f.Size)
		}
	}
	if err := fh.Sync(); err != nil {
		return "", err
	}
	got, ok := h.check(f)
	if !ok {
		// a corrupt .part must not be resumed from
		_ = fh.Truncate(0)
		if f.SHA256 == "" && f.GitOID == "" {
			return got, permanent{fmt.Errorf("%s: upstream publishes no hash; not archiving it unverified", f.Path)}
		}
		return got, fmt.Errorf("%s: hash mismatch (got sha256 %s)", f.Path, got)
	}
	return got, nil
}

// Manifest is written next to the files so the archive explains itself without the database.
type Manifest struct {
	Source    string          `json:"source"`
	RepoType  string          `json:"repo_type"`
	Repo      string          `json:"repo"`
	Ref       string          `json:"ref"`
	Revision  string          `json:"revision"`
	Title     string          `json:"title"`
	Kind      string          `json:"kind"`
	Meta      json.RawMessage `json:"meta,omitempty"`
	UpdatedAt string          `json:"updated_at"`
	Files     []ManifestFile  `json:"files"`
}

type ManifestFile struct {
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	UpstreamSHA256 string `json:"upstream_sha256,omitempty"`
	UpstreamGitOID string `json:"upstream_git_oid,omitempty"`
	URL            string `json:"url"`
	Item           int64  `json:"item"`
}

func (w *Worker) writeManifest(ctx context.Context, id int64, dest string) error {
	it, err := w.Store.Get(ctx, id)
	if err != nil {
		return err
	}
	p := filepath.Join(dest, "MANIFEST.json")
	m := Manifest{}
	if b, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(b, &m) // another pick of the same revision: merge
	}
	m.Source, m.RepoType, m.Repo, m.Ref, m.Revision = it.Source, it.RepoType, it.Repo, it.Ref, it.Revision
	m.Title, m.Kind, m.Meta = it.Title, it.Kind, it.Meta
	m.UpdatedAt = time.Now().UTC().Format(time.RFC3339)
	byPath := map[string]int{}
	for i, f := range m.Files {
		byPath[f.Path] = i
	}
	for _, f := range it.Files {
		mf := ManifestFile{Path: f.Path, Size: f.Size, SHA256: f.GotSHA256, UpstreamSHA256: strings.ToLower(f.SHA256),
			UpstreamGitOID: f.GitOID, URL: f.URL, Item: it.ID}
		if i, ok := byPath[f.Path]; ok {
			m.Files[i] = mf
		} else {
			m.Files = append(m.Files, mf)
		}
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// checkUpdates looks at followed items. It only records what is newer; fetching it is the user's call.
func (w *Worker) checkUpdates(ctx context.Context) {
	items, err := w.Store.Followed(ctx, time.Now().Add(-checkEvery))
	if err != nil {
		w.Log.Error("follow", "err", err)
		return
	}
	for _, it := range items {
		if latest, err := w.Latest(ctx, it); err != nil {
			w.Log.Warn("update check", "item", it.ID, "err", err)
		} else {
			_ = w.Store.SetLatest(ctx, it.ID, latest)
		}
	}
}

// Latest is the revision the item's ref points at upstream now.
func (w *Worker) Latest(ctx context.Context, it *store.Item) (string, error) {
	switch it.Source {
	case "hf":
		info, err := w.HF.Revision(ctx, it.RepoType, it.Repo, it.Ref)
		if err != nil {
			return "", err
		}
		return info.SHA, nil
	case "civitai":
		id, err := strconv.ParseInt(it.Repo, 10, 64)
		if err != nil {
			return "", err
		}
		m, err := w.Civitai.Model(ctx, id)
		if err != nil {
			return "", err
		}
		if len(m.Versions) == 0 {
			return "", fmt.Errorf("no versions")
		}
		return strconv.FormatInt(m.Versions[0].ID, 10), nil
	}
	return "", fmt.Errorf("unknown source %q", it.Source)
}

// Verify re-reads every done file of an item and checks it against what was recorded.
func (w *Worker) Verify(ctx context.Context, id int64) (bad []string, err error) {
	it, err := w.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	dest, err := w.destDir(it)
	if err != nil {
		return nil, err
	}
	for _, f := range it.Files {
		if f.Status != "done" {
			continue
		}
		rel, err := safepath.Rel(f.Path)
		if err != nil {
			return nil, err
		}
		p, err := safepath.Under(dest, rel)
		if err != nil {
			return nil, err
		}
		if _, ok, err := verifyFile(p, f); err != nil || !ok {
			bad = append(bad, f.Path)
		}
		if ctx.Err() != nil {
			return bad, ctx.Err()
		}
	}
	return bad, nil
}

func human(n int64) string {
	const u = 1024
	if n < u {
		return fmt.Sprintf("%d B", n)
	}
	d, e := int64(u), 0
	for m := n / u; m >= u; m /= u {
		d *= u
		e++
	}
	return fmt.Sprintf("%.1f %ciB", float64(n)/float64(d), "KMGTPE"[e])
}

// Running reports whether the item is being fetched right now.
func (w *Worker) Running(id int64) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	_, ok := w.cancels[id]
	return ok
}

// Stop cancels a running item and waits until the loop has let go of it.
func (w *Worker) Stop(ctx context.Context, id int64) error {
	if !w.Cancel(id) {
		return nil
	}
	for w.Running(id) {
		select {
		case <-ctx.Done():
			return fmt.Errorf("item %d did not stop: %w", id, ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	return nil
}

// DropPartials removes the .part files of picks that were taken out of an item.
func (w *Worker) DropPartials(it *store.Item, paths []string) {
	dest, err := w.itemDir(it)
	if err != nil {
		return
	}
	for _, p := range paths {
		rel, err := safepath.Rel(p)
		if err != nil {
			continue
		}
		if part, err := safepath.Under(filepath.Join(dest, partialDir), rel+".part"); err == nil {
			_ = os.Remove(part)
		}
	}
}

// Forget clears what a removed item left: its .partial tree, and its directory if that is then
// empty. Finished files are never touched; the caller refuses items that have any.
func (w *Worker) Forget(it *store.Item) error {
	dest, err := w.itemDir(it)
	if err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(dest, partialDir)); err != nil {
		return err
	}
	_ = os.Remove(dest) // only if empty
	return nil
}

// itemDir is destDir without creating it.
func (w *Worker) itemDir(it *store.Item) (string, error) {
	rel, err := safepath.Rel(it.Dest)
	if err != nil {
		return "", err
	}
	return safepath.Under(w.Root, rel)
}
