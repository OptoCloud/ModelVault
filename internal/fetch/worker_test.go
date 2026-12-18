package fetch

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/internal/storetest"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func gitOID(b []byte) string {
	h := sha1.New()
	fmt.Fprintf(h, "blob %d\x00", len(b))
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil))
}

// server serves blobs with Range support; cut makes the first full response stop half way.
func server(t *testing.T, blobs map[string][]byte, cut *atomic.Bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := blobs[r.URL.Path]
		if !ok {
			http.NotFound(w, r)
			return
		}
		start := 0
		if rg := r.Header.Get("Range"); rg != "" {
			start, _ = strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(rg, "bytes="), "-"))
			w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, len(b)-1, len(b)))
			w.WriteHeader(http.StatusPartialContent)
		}
		body := b[start:]
		if cut != nil && cut.CompareAndSwap(true, false) {
			w.Write(body[:len(body)/2])
			w.(http.Flusher).Flush()
			if hj, ok := w.(http.Hijacker); ok {
				c, _, _ := hj.Hijack()
				c.Close()
			}
			return
		}
		w.Write(body)
	}))
}

func newWorker(t *testing.T, root string) (*Worker, *store.Store) {
	st, err := store.Open(storetest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	c := &http.Client{}
	w := NewWorker(&Worker{
		Store: st, Root: root, HTTP: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		HF:      &hf.Client{Endpoint: "http://unused", HTTP: c},
		Civitai: &civitai.Client{Endpoint: "http://unused", HTTP: c},
		Space:   Space{Root: root, PoolBytes: 0, MaxFill: 1},
	})
	return w, st
}

// pick saves a revision with these files and queues all of them.
func pick(t *testing.T, st *store.Store, repo, rev string, files []store.RevFile) *store.Pick {
	return sourcePick(t, st, "hf", repo, rev, files)
}
func sourcePick(t *testing.T, st *store.Store, source, repo, rev string, files []store.RevFile) *store.Pick {
	t.Helper()
	ctx := context.Background()
	revID, err := st.SaveRevision(ctx, store.RevisionInput{Source: source, ExtID: repo, Owner: strings.Split(repo, "/")[0],
		Title: repo, RepoType: "model", Ref: rev, Files: files})
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range files {
		paths = append(paths, f.Path)
	}
	id, err := st.CreatePick(ctx, revID, "llm", "llm/"+source+"/"+repo+"@"+rev[:12], "test", false, paths)
	if err != nil {
		t.Fatal(err)
	}
	p, err := st.GetPick(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDownloadResumesAndVerifies(t *testing.T) {
	big := make([]byte, 9<<20)
	for i := range big {
		big[i] = byte(i * 7)
	}
	small := []byte(`{"model_type":"llama"}`)
	cut := &atomic.Bool{}
	cut.Store(true)
	srv := server(t, map[string][]byte{"/w.safetensors": big, "/config.json": small}, cut)
	defer srv.Close()

	root := t.TempDir()
	w, st := newWorker(t, root)
	ctx := context.Background()
	p := pick(t, st, "a/b", strings.Repeat("a", 40), []store.RevFile{
		{Path: "w.safetensors", URL: srv.URL + "/w.safetensors", Size: int64(len(big)), SHA256: sum(big)},
		{Path: "config.json", URL: srv.URL + "/config.json", Size: int64(len(small)), GitOID: gitOID(small)},
	})
	start := time.Now()
	w.process(ctx, p)
	if time.Since(start) > 30*time.Second {
		t.Fatal("too slow; retry backoff misbehaving")
	}
	p, _ = st.GetPick(ctx, p.ID)
	if p.Status != "done" {
		t.Fatalf("status %s: %s %+v", p.Status, p.Error, p.Files)
	}
	// bytes in store/ab/<sha>, read-only, under their hash
	blob := filepath.Join(root, "store", sum(big)[:2], sum(big))
	bst, err := os.Stat(blob)
	if err != nil || bst.Mode().Perm() != 0o444 {
		t.Fatalf("blob: %v %v", err, bst)
	}
	// the git-only file is stored under the SHA-256 we computed
	if _, err := os.Stat(filepath.Join(root, "store", sum(small)[:2], sum(small))); err != nil {
		t.Fatal(err)
	}
	// upstream names in library/ are the same inodes
	lst, err := os.Stat(filepath.Join(root, "library", p.Dest, "w.safetensors"))
	if err != nil || !os.SameFile(bst, lst) {
		t.Fatalf("library link is not the blob: %v", err)
	}
	if ents, _ := os.ReadDir(filepath.Join(root, ".partial")); len(ents) != 0 {
		t.Fatalf(".partial left behind: %v", ents)
	}
	if b, err := os.ReadFile(filepath.Join(root, "catalog.json")); err != nil || !strings.Contains(string(b), sum(big)) {
		t.Fatalf("catalog.json: %v %s", err, b)
	}
	if bad, err := w.Verify(ctx, p.ID); err != nil || len(bad) != 0 {
		t.Fatalf("verify: %v %v", bad, err)
	}
}

func TestSameBytesFetchedOnce(t *testing.T) {
	body := []byte("shared weights")
	var hits atomic.Int32
	inner := server(t, map[string][]byte{"/x": body, "/y": body}, nil)
	defer inner.Close()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		http.Redirect(w, r, inner.URL+r.URL.Path, http.StatusFound)
	}))
	defer srv.Close()
	root := t.TempDir()
	w, st := newWorker(t, root)
	ctx := context.Background()
	a := pick(t, st, "a/one", strings.Repeat("1", 40), []store.RevFile{{Path: "m.gguf", URL: srv.URL + "/x", Size: int64(len(body)), SHA256: sum(body)}})
	b := pick(t, st, "b/two", strings.Repeat("2", 40), []store.RevFile{{Path: "copy.gguf", URL: srv.URL + "/y", Size: int64(len(body)), SHA256: sum(body)}})
	w.process(ctx, a)
	w.process(ctx, b)
	if hits.Load() != 1 {
		t.Fatalf("fetched %d times, want once", hits.Load())
	}
	a1, _ := os.Stat(filepath.Join(root, "library", a.Dest, "m.gguf"))
	b1, _ := os.Stat(filepath.Join(root, "library", b.Dest, "copy.gguf"))
	if a1 == nil || b1 == nil || !os.SameFile(a1, b1) {
		t.Fatal("both names should be the one stored blob")
	}
}

func TestUnlinkKeepsBlob(t *testing.T) {
	body := []byte("keep me")
	srv := server(t, map[string][]byte{"/x": body}, nil)
	defer srv.Close()
	root := t.TempDir()
	w, st := newWorker(t, root)
	ctx := context.Background()
	p := pick(t, st, "a/b", strings.Repeat("c", 40), []store.RevFile{{Path: "sub/m.gguf", URL: srv.URL + "/x", Size: int64(len(body)), SHA256: sum(body)}})
	w.process(ctx, p)
	sums, err := os.ReadFile(filepath.Join(root, "library", p.Dest, "SHA256SUMS"))
	if err != nil || string(sums) != sum(body)+"  sub/m.gguf\n" {
		t.Fatalf("SHA256SUMS: %v %q", err, sums)
	}
	w.Unlink(p.Dest, "sub/m.gguf", sum(body))
	if _, err := os.Stat(filepath.Join(root, "library", p.Dest, "sub")); !os.IsNotExist(err) {
		t.Fatalf("empty library dirs left: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "store", sum(body)[:2], sum(body))); err != nil {
		t.Fatal("blob went with the link")
	}
	if n, err := w.Relink(ctx); err != nil || n != 1 {
		t.Fatalf("relink: %d %v", n, err)
	}
}

func TestHashMismatchNeverLands(t *testing.T) {
	body := []byte("not what was published")
	srv := server(t, map[string][]byte{"/x.bin": body}, nil)
	defer srv.Close()
	root := t.TempDir()
	w, st := newWorker(t, root)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	other := sum([]byte("other"))
	p := pick(t, st, "a/b", strings.Repeat("b", 40), []store.RevFile{{Path: "x.bin", URL: srv.URL + "/x.bin", Size: int64(len(body)), SHA256: other}})
	w.process(ctx, p) // retries back off for longer than the context; cancelled is fine
	for _, sha := range []string{other, sum(body)} {
		if _, err := os.Stat(filepath.Join(root, "store", sha[:2], sha)); !os.IsNotExist(err) {
			t.Fatal("bytes with the wrong hash entered the store")
		}
	}
}

func TestBlobPathRefusesNonHashes(t *testing.T) {
	w := &Worker{Root: "/r"}
	for _, bad := range []string{"", "../etc", strings.Repeat("g", 64), strings.Repeat("a", 63)} {
		if _, err := w.BlobPath(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if p, _ := w.BlobPath(strings.Repeat("AB", 32)); p != filepath.Join("/r", "store", "ab", strings.Repeat("ab", 32)) {
		t.Fatalf("got %s", p)
	}
}

func TestSpaceGuard(t *testing.T) {
	root := t.TempDir()
	s := Space{Root: root, PoolBytes: 0, MaxFill: 0.000001}
	if ok, _, err := s.Allow(1 << 40); err != nil || ok {
		t.Fatalf("1 TiB allowed on a nearly full budget: ok=%v err=%v", ok, err)
	}
}

func TestSourceLanes(t *testing.T) {
	for _, same := range []bool{true, false} {
		t.Run(fmt.Sprint(same), func(t *testing.T) {
			w, st := newWorker(t, t.TempDir())
			started := make(chan string, 4)
			release := make(chan struct{})
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				started <- r.URL.Path
				select {
				case <-release:
				case <-r.Context().Done():
					return
				}
				io.WriteString(rw, r.URL.Path)
			}))
			defer srv.Close()
			makePick := func(source, name string) *store.Pick {
				return sourcePick(t, st, source, "org/"+source, strings.Repeat("a", 40), []store.RevFile{{Path: "a.bin", SHA256: sum([]byte(name)), Size: int64(len(name)), URL: srv.URL + name}})
			}
			a := makePick("hf", "/first")
			name := "/second"
			if same {
				name = "/first"
			}
			b := makePick("civitai", name)
			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() { defer close(done); w.Run(ctx) }()
			defer func() { cancel(); <-done }()
			deadline := time.After(10 * time.Second)
			for _, p := range []*store.Pick{a, b} {
				for !w.Running(p.ID) {
					select {
					case <-deadline:
						t.Fatal("lanes did not overlap")
					case <-time.After(time.Millisecond * 10):
					}
				}
			}
			want := 2
			if same {
				want = 1
			}
			for range want {
				select {
				case <-started:
				case <-deadline:
					t.Fatal("requests did not overlap")
				}
			}
			close(release)
			for _, p := range []*store.Pick{a, b} {
				for w.Running(p.ID) {
					select {
					case <-deadline:
						t.Fatal("stalled")
					case <-time.After(time.Millisecond * 10):
					}
				}
				got, err := st.GetPick(ctx, p.ID)
				if err != nil || got.Status != "done" {
					t.Fatalf("%+v %v", got, err)
				}
			}
			if int(requests.Load()) != want {
				t.Fatal(requests.Load())
			}
		})
	}
}
func TestSpaceReservations(t *testing.T) {
	w, _ := newWorker(t, t.TempDir())
	u, err := w.Space.Usage()
	if err != nil {
		t.Fatal(err)
	}
	if err = w.reserve("a", u.Room*3/4); err != nil {
		t.Fatal(err)
	}
	if err = w.reserve("b", u.Room/2); !errors.Is(err, errNoSpace) {
		t.Fatal(err)
	}
}

func TestPartialCatalogAndBackgroundScan(t *testing.T) {
	ctx := t.Context()
	root := t.TempDir()
	w, s := newWorker(t, root)
	data := []byte("good")
	sha := sum(data)
	srv := server(t, map[string][]byte{"/good": data}, nil)
	defer srv.Close()
	p := pick(t, s, "a/b", strings.Repeat("b", 40), []store.RevFile{
		{Path: "good", URL: srv.URL + "/good", Size: 4, SHA256: sha},
		{Path: "missing", URL: srv.URL + "/missing", Size: 4, SHA256: sum([]byte("lost"))},
	})
	w.process(ctx, p)
	raw, err := os.ReadFile(filepath.Join(root, "catalog.json"))
	if err != nil || !strings.Contains(string(raw), sha) {
		t.Fatal(string(raw), err)
	}
	if err = s.DeletePick(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	path, err := w.BlobPath(sha)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("oops"), 0600); err != nil {
		t.Fatal(err)
	}
	if err = w.Configure(ctx, Policy{DownloadMiB: 2}); err != nil {
		t.Fatal(err)
	}
	restarted := NewWorker(&Worker{Root: root, Store: s})
	if restarted.limiter.Limit() != 2<<20 {
		t.Fatal("lost limit")
	}
	if !restarted.RequestScan() || restarted.RequestScan() {
		t.Fatal("scan overlap")
	}
	scanCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); restarted.scanLoop(scanCtx) }()
	defer func() { cancel(); <-done }()
	deadline := time.Now().Add(5 * time.Second)
	for restarted.ScanState().Running && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if st := restarted.ScanState(); st.Bad != 1 || st.Done != 1 || st.Finished == "" {
		t.Fatal(st)
	}
	blobs, err := s.Blobs(ctx)
	if err != nil || len(blobs) != 1 || blobs[0].OK == nil || *blobs[0].OK {
		t.Fatal(blobs, err)
	}
}

func TestPauseRunningPick(t *testing.T) {
	w, s := newWorker(t, t.TempDir())
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	p := pick(t, s, "a/b", strings.Repeat("a", 40), []store.RevFile{{Path: "file", Size: 10, SHA256: strings.Repeat("a", 64), URL: srv.URL + "/file"}})
	done := make(chan struct{})
	go func() { defer close(done); w.process(ctx, p) }()
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := s.QueueAction(ctx, p.ID, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := w.Stop(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	<-done
	got, err := s.GetPick(ctx, p.ID)
	if err != nil || !got.Paused || got.Status != "queued" {
		t.Fatal(got, err)
	}
	if next, err := s.NextQueued(ctx, "hf"); err != nil || next != nil {
		t.Fatal(next, err)
	}
	if err = s.QueueAction(ctx, p.ID, "resume"); err != nil {
		t.Fatal(err)
	}
	if next, err := s.NextQueued(ctx, "hf"); err != nil || next == nil || next.ID != p.ID {
		t.Fatal(next, err)
	}
}
