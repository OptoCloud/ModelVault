package swarm

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/anacrolix/torrent"
	"github.com/anacrolix/torrent/bencode"
	"github.com/anacrolix/torrent/metainfo"
	"github.com/openface-ai/openface/pkg/manifest"
)

type counted struct {
	http.ResponseWriter
	n *atomic.Int64
}

func (w counted) Write(b []byte) (int, error) {
	n, e := w.ResponseWriter.Write(b)
	w.n.Add(int64(n))
	return n, e
}
func TestSelectiveWebseed(t *testing.T) {
	for _, resume := range []bool{false, true} {
		t.Run(fmt.Sprint("resume=", resume), func(t *testing.T) { testWebseed(t, resume) })
	}
}
func testWebseed(t *testing.T, resume bool) {
	dir := t.TempDir()
	data := bytes.Repeat([]byte("test"), 65537)
	for _, name := range []string{"a", "b", "c", "d", "e", "f", "g", "h"} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	info := metainfo.Info{PieceLength: 65536}
	layers, err := info.BuildHybridFromFilePath(dir)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := bencode.Marshal(&info)
	if err != nil {
		t.Fatal(err)
	}
	var sent atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if filepath.Base(r.URL.Path) != "c" {
			t.Errorf("unpicked request %s", r.URL)
			http.NotFound(w, r)
			return
		}
		http.ServeContent(counted{w, &sent}, r, "c", time.Time{}, bytes.NewReader(data))
	}))
	defer srv.Close()
	spec, err := torrent.TorrentSpecFromMetaInfoErr(&metainfo.MetaInfo{InfoBytes: raw, PieceLayers: layers})
	if err != nil {
		t.Fatal(err)
	}
	spec.Webseeds = []string{srv.URL + "/"}
	cfg := config()
	cfg.NoDHT = true
	cfg.DisableIPv6 = true
	cfg.SetListenAddr("127.0.0.1:0")
	c, err := torrent.NewClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	f, err := os.CreateTemp(t.TempDir(), "pick")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := int64(len(data))
	if resume {
		prefix := bytes.Clone(data[:3*65536])
		prefix[65536] ^= 1
		if _, err = f.Write(prefix); err != nil {
			t.Fatal(err)
		}
		want -= 2 * 65536
	}
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	err = receive(ctx, c, spec, "c", int64(len(data)), f, func(int64) {})
	got, _ := os.ReadFile(f.Name())
	if err != nil || sent.Load() != want || !bytes.Equal(got, data) {
		t.Fatalf("picked %d sent %d stored %d: %v", len(data), sent.Load(), len(got), err)
	}
}
func TestSeedsAndQuarantine(t *testing.T) {
	root := t.TempDir()
	seeds := new(Seeds)
	defer func() {
		for _, s := range seeds.List() {
			seeds.Stop(s.ID)
		}
	}()
	for _, name := range []string{"dir/one", "two", "three"} {
		data := bytes.Repeat([]byte(name), 100000)
		sha := fmt.Sprintf("%x", sha256.Sum256(data))
		dir := filepath.Join(root, "store", sha[:2])
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, sha)
		if err := os.WriteFile(path, data, 0444); err != nil {
			t.Fatal(err)
		}
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		mi, err := Publish(t.Context(), f, name, sha, int64(len(data)))
		if err != nil {
			t.Fatal(err)
		}
		cfg := config()
		cfg.NoDHT = true
		cfg.DisableIPv6 = true
		cfg.SetListenAddr("127.0.0.1:0")
		if err := seeds.start(mi, f, cfg); err != nil {
			t.Fatal(err)
		}
		if !seeds.active[mi.HashInfoBytes().HexString()].t.Complete().Bool() {
			t.Fatal("seed incomplete")
		}
		if name == "dir/one" {
			clientCfg := config()
			clientCfg.NoDHT = true
			clientCfg.DisableIPv6 = true
			clientCfg.SetListenAddr("127.0.0.1:0")
			client, err := torrent.NewClient(clientCfg)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			spec, err := torrent.TorrentSpecFromMetaInfoErr(mi)
			if err != nil {
				t.Fatal(err)
			}
			spec.PeerAddrs = []string{fmt.Sprintf("127.0.0.1:%d", seeds.client.LocalPort())}
			out, err := os.CreateTemp(root, "download")
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			if err = receive(ctx, client, spec, name, int64(len(data)), out, func(int64) {}); err != nil {
				t.Fatal(err)
			}
			if err = Verify(ctx, out.Name(), root, sha, "torrent", "none"); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(seeds.List()) != 3 {
		t.Fatal("missing seeds")
	}
	path := filepath.Join(root, "bad")
	if err := os.WriteFile(path, []byte("bad"), 0600); err != nil {
		t.Fatal(err)
	}
	if Verify(t.Context(), path, root, "wrong", "torrent", "none") == nil {
		t.Fatal("accepted corruption")
	}
	data, err := os.ReadFile(filepath.Join(root, "quarantine", fmt.Sprintf("%x", sha256.Sum256([]byte("bad")))))
	if err != nil || string(data) != "bad" {
		t.Fatal("quarantine", err)
	}
}

func TestCatalogBinding(t *testing.T) {
	data := []byte("verified")
	sha := fmt.Sprintf("%x", sha256.Sum256(data))
	file, err := os.CreateTemp(t.TempDir(), "input")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err = file.Write(data); err != nil {
		t.Fatal(err)
	}
	mi, err := Publish(t.Context(), file, "x", sha, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err = mi.Write(&buf); err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	key := hex.EncodeToString(pub)
	p := &store.Pick{RepoType: "model", Repo: "org/model", Revision: strings.Repeat("a", 40)}
	f := store.PickFile{Path: "x", Size: int64(len(data)), SHA256: sha}
	m := manifest.Manifest{RepoID: p.Repo, RepoType: p.RepoType, Revision: p.Revision, InfoHashV2: fmt.Sprintf("%x", sha256.Sum256(mi.InfoBytes)), Files: []manifest.FileEntry{{Path: f.Path, SizeBytes: f.Size, SHA256: f.SHA256}}}
	if err = m.Sign("test", priv); err != nil {
		t.Fatal(err)
	}
	get := func(_ context.Context, path string) ([]byte, error) {
		if strings.HasPrefix(path, "repos/") {
			return json.Marshal(map[string]any{"manifest": m})
		}
		return buf.Bytes(), nil
	}
	check := func(want bool) {
		t.Helper()
		_, w, err := resolve(t.Context(), p, f, []string{key}, get)
		if (err == nil) != want || want && w != key {
			t.Fatalf("witness %s: %v", w, err)
		}
	}
	check(true)
	f.SHA256 = "different"
	check(false)
	f.SHA256 = sha
	p.Revision = "other"
	check(false)
	p.Revision = m.Revision
	m.Attestations[0].SignatureHex = "invalid"
	check(false)
}

func TestWebSeedRedirects(t *testing.T) {
	w := webSeed{prefix: "/ws/model/org/repo/rev/", file: "dir/a", resolve: "/org/repo/resolve/rev/dir/a", cache: "/api/resolve-cache/models/org/repo/rev/dir/a"}
	for raw, want := range map[string]bool{
		"https://openface.co/ws/model/org/repo/rev/root/dir/a":                        true,
		"https://huggingface.co/org/repo/resolve/rev/dir/a":                           true,
		"https://huggingface.co/api/resolve-cache/models/org/repo/rev/dir/a?etag=abc": true,
		"https://huggingface.co/org/repo/resolve/main/dir/a":                          false,
		"https://huggingface.co/org/repo/resolve/rev/dir/b":                           false,
		"https://example.org/org/repo/resolve/rev/dir/a":                              false,
		"http://huggingface.co/org/repo/resolve/rev/dir/a":                            false,
	} {
		u, err := url.Parse(raw)
		if err != nil || w.allowed(u) != want {
			t.Fatal(raw, err)
		}
	}
}
