package fetch

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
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
	st, err := store.Open(filepath.Join(t.TempDir(), "db.sqlite"))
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
	id, err := st.Create(ctx, &store.Item{Source: "hf", RepoType: "model", Repo: "a/b", Ref: "main",
		Revision: strings.Repeat("a", 40), Title: "a/b", Kind: "llm", Dest: "llm/hf/a/b@aaaaaaaaaaaa"},
		[]store.File{
			{Path: "w.safetensors", URL: srv.URL + "/w.safetensors", Size: int64(len(big)), SHA256: sum(big)},
			{Path: "config.json", URL: srv.URL + "/config.json", Size: int64(len(small)), GitOID: gitOID(small)},
		})
	if err != nil {
		t.Fatal(err)
	}
	it, _ := st.Get(ctx, id)
	start := time.Now()
	w.process(ctx, it)
	if time.Since(start) > 30*time.Second {
		t.Fatal("too slow; retry backoff misbehaving")
	}
	it, _ = st.Get(ctx, id)
	if it.Status != "done" {
		t.Fatalf("status %s: %s %+v", it.Status, it.Error, it.Files)
	}
	got, err := os.ReadFile(filepath.Join(root, it.Dest, "w.safetensors"))
	if err != nil || sum(got) != sum(big) {
		t.Fatalf("archived file wrong: %v", err)
	}
	var m Manifest
	b, err := os.ReadFile(filepath.Join(root, it.Dest, "MANIFEST.json"))
	if err != nil || json.Unmarshal(b, &m) != nil || len(m.Files) != 2 {
		t.Fatalf("manifest: %v %s", err, b)
	}
	if _, err := os.Stat(filepath.Join(root, it.Dest, partialDir)); !os.IsNotExist(err) {
		t.Fatalf(".partial left behind: %v", err)
	}
	if bad, err := w.Verify(ctx, id); err != nil || len(bad) != 0 {
		t.Fatalf("verify: %v %v", bad, err)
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
	id, _ := st.Create(ctx, &store.Item{Source: "hf", RepoType: "model", Repo: "a/b", Ref: "main",
		Revision: strings.Repeat("b", 40), Title: "a/b", Kind: "llm", Dest: "llm/x"},
		[]store.File{{Path: "x.bin", URL: srv.URL + "/x.bin", Size: int64(len(body)), SHA256: sum([]byte("other"))}})
	it, _ := st.Get(ctx, id)
	w.process(ctx, it) // retries back off for longer than the context; cancelled is fine
	if _, err := os.Stat(filepath.Join(root, "llm/x/x.bin")); !os.IsNotExist(err) {
		t.Fatal("a file with the wrong hash took its final name")
	}
}

func TestSpaceGuard(t *testing.T) {
	root := t.TempDir()
	s := Space{Root: root, PoolBytes: 0, MaxFill: 0.000001}
	if ok, _, err := s.Allow(1 << 40); err != nil || ok {
		t.Fatalf("1 TiB allowed on a nearly full budget: ok=%v err=%v", ok, err)
	}
}
