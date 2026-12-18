package swarm

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"golang.org/x/time/rate"

	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/openface-ai/openface/pkg/manifest"
)

func descriptor(plan string) (*torrent.TorrentSpec, error) {
	if strings.HasPrefix(plan, "magnet:?") {
		return torrent.TorrentSpecFromMagnetUri(plan)
	}
	raw, err := base64.StdEncoding.DecodeString(plan)
	if err != nil {
		return nil, err
	}
	mi, err := metainfo.Load(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	return torrent.TorrentSpecFromMetaInfoErr(mi)
}
func Validate(plan string) error {
	if plan == "openface" {
		return nil
	}
	_, err := descriptor(plan)
	return err
}

func catalog(ctx context.Context, path string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, "GET", "https://openface.co/api/v1/"+path, nil)
	if err != nil {
		return nil, err
	}
	res, err := (&http.Client{Timeout: 30 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return nil, fmt.Errorf("OpenFace: %s", res.Status)
	}
	return io.ReadAll(io.LimitReader(res.Body, 25<<20))
}

func lookup(ctx context.Context, p *store.Pick, f store.PickFile, keys []string) (*torrent.TorrentSpec, string, error) {
	return resolve(ctx, p, f, keys, catalog)
}
func resolve(ctx context.Context, p *store.Pick, f store.PickFile, keys []string, catalog func(context.Context, string) ([]byte, error)) (*torrent.TorrentSpec, string, error) {
	raw, err := catalog(ctx, "repos/"+p.RepoType+"/"+p.Repo+"?revision="+url.QueryEscape(p.Revision))
	if err != nil {
		return nil, "", err
	}
	var entry struct{ Manifest manifest.Manifest }
	if err = json.Unmarshal(raw, &entry); err != nil {
		return nil, "", err
	}
	m := entry.Manifest
	if m.RepoID != p.Repo || m.Revision != p.Revision || m.RepoType != p.RepoType || !slices.ContainsFunc(m.Files, func(e manifest.FileEntry) bool {
		return e.Path == f.Path && e.SizeBytes == f.Size && e.SHA256 == f.SHA256
	}) {
		return nil, "", errors.New("OpenFace manifest does not match pinned Hub file")
	}
	witness := "none"
	if len(m.Attestations) > manifest.MaxAttestations {
		return nil, "", errors.New("too many attestations")
	}
	for _, a := range m.Attestations {
		if slices.Contains(keys, a.PublicKeyHex) && m.VerifyAttestation(a) {
			witness = a.PublicKeyHex
			break
		}
	}
	if len(keys) > 0 && witness == "none" {
		return nil, "", errors.New("no trusted OpenFace witness")
	}
	if b, e := hex.DecodeString(m.InfoHashV2); e != nil || len(b) != 32 {
		return nil, "", errors.New("invalid manifest infohash")
	}
	data, err := catalog(ctx, "torrents/"+m.InfoHashV2+".torrent")
	if err != nil {
		return nil, "", err
	}
	mi, err := metainfo.Load(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if fmt.Sprintf("%x", sha256.Sum256(mi.InfoBytes)) != m.InfoHashV2 {
		return nil, "", errors.New("torrent differs from manifest")
	}
	spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
	return spec, witness, err
}

// Web seeds can redirect. Limit every hop to the pinned catalog path.
type webSeed struct {
	prefix, file, resolve, cache string
	limiter                      *rate.Limiter
}
type limitedBody struct {
	io.ReadCloser
	ctx     context.Context
	limiter *rate.Limiter
}

func (b limitedBody) Read(buf []byte) (int, error) {
	n, err := b.ReadCloser.Read(buf[:min(len(buf), b.limiter.Burst())])
	if n > 0 {
		if e := b.limiter.WaitN(b.ctx, n); e != nil {
			return 0, e
		}
	}
	return n, err
}

func (w webSeed) RoundTrip(r *http.Request) (*http.Response, error) {
	if !w.allowed(r.URL) {
		return nil, errors.New("unexpected web seed request")
	}
	res, err := http.DefaultTransport.RoundTrip(r)
	// The torrent client limits peer connections separately from web seeds.
	if err == nil && w.limiter != nil {
		res.Body = limitedBody{res.Body, r.Context(), w.limiter}
	}
	return res, err
}
func (w webSeed) allowed(u *url.URL) bool {
	// OpenFace redirects small files to the pinned Hub revision.
	if u.Scheme == "https" && u.Host == "huggingface.co" && u.User == nil && (u.Path == w.resolve && u.RawQuery == "" || u.Path == w.cache) {
		return true
	}
	root, path, ok := strings.Cut(strings.TrimPrefix(u.Path, w.prefix), "/")
	if u.Scheme != "https" || u.Host != "openface.co" || !strings.HasPrefix(u.Path, w.prefix) || !ok || root == "" || root == "." || root == ".." || path != w.file || u.RawQuery != "" || u.User != nil {
		return false
	}
	return true
}

func Download(ctx context.Context, plan string, p *store.Pick, f store.PickFile, keys []string, root, part string, progress func(int64), limiter *rate.Limiter) error {
	if p.Source != "hf" || len(f.SHA256) != 64 {
		return errors.New("torrent requires a published Hub SHA-256")
	}
	var spec *torrent.TorrentSpec
	var err error
	witness := "none"
	if plan == "openface" {
		spec, witness, err = lookup(ctx, p, f, keys)
	} else {
		spec, err = descriptor(plan)
	}
	if err != nil {
		return err
	}
	// Never let a supplied descriptor direct server-side HTTP or tracker requests.
	spec.Trackers = nil
	spec.PeerAddrs = nil
	spec.DhtNodes = nil
	spec.Sources = nil
	spec.Webseeds = nil
	cfg := config()
	cfg.DownloadRateLimiter = limiter
	cfg.DisableWebseeds = true
	if plan == "openface" {
		prefix := "/ws/" + p.RepoType + "/" + p.Repo + "/" + p.Revision + "/"
		repo := p.Repo
		if p.RepoType == "dataset" {
			repo = "datasets/" + repo
		}
		pinned := "/" + p.Revision + "/" + f.Path
		cfg.WebTransport = webSeed{limiter: limiter, prefix: prefix, file: f.Path, resolve: "/" + repo + "/resolve" + pinned, cache: "/api/resolve-cache/" + p.RepoType + "s/" + p.Repo + pinned}
		cfg.DisableWebseeds = false
		spec.Webseeds = []string{"https://openface.co" + prefix}
	}
	c, err := torrent.NewClient(cfg)
	if err != nil {
		return err
	}
	defer c.Close()
	out, err := os.OpenFile(part, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 24*time.Hour)
	defer cancel()
	err = receive(ctx, c, spec, f.Path, f.Size, out, progress)
	closeErr := out.Close()
	if err != nil {
		return err
	}
	if closeErr != nil {
		return closeErr
	}
	return Verify(ctx, part, root, f.SHA256, "torrent", witness)
}
