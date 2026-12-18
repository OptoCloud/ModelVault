package api

import (
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/internal/storetest"
)

func TestMirror(t *testing.T) {
	ctx := t.Context()
	db, err := store.Open(storetest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := fetch.NewWorker(&fetch.Worker{Store: db, Root: t.TempDir()})
	s := Server{Store: db, Worker: w}
	handler := s.mirror()
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte("hello")))
	commit := strings.Repeat("a", 40)
	id, err := db.SaveRevision(ctx, store.RevisionInput{Source: "hf", RepoType: "model", Owner: "a", ExtID: "a/b", Ref: commit, Files: []store.RevFile{{Path: "dir/f", Size: 5, SHA256: hash}, {Path: "other", Size: 5, SHA256: hash}}})
	if err != nil {
		t.Fatal(err)
	}
	pick, err := db.CreatePick(ctx, id, "llm", "llm/a/b", "test", false, []string{"dir/f"})
	if err != nil {
		t.Fatal(err)
	}
	tmp := filepath.Join(w.Root, "tmp")
	for _, err := range []error{os.WriteFile(tmp, []byte("hello"), 0600), w.Put(tmp, hash), db.FileDone(ctx, pick, "dir/f", hash, 5), db.SetStatus(ctx, pick, "done", "")} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/api/models/a/b/revision/main", 200, "dir/f"},
		{"GET", "/api/models/a/b/tree/" + commit + "?recursive=true", 200, hash},
		{"HEAD", "/a/b/resolve/main/dir/f", 200, ""},
		{"GET", "/a/b/resolve/" + commit + "/dir/f", 206, "ell"},
		{"GET", "/a/b/resolve/main/other", 404, ""},
		{"GET", "/datasets/a/b/resolve/main/dir/f", 404, ""},
		{"GET", "/a/b/resolve/unknown/dir/f", 404, ""},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		if tc.code == 206 {
			req.Header.Set("Range", "bytes=1-3")
		}
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != tc.code || !strings.Contains(res.Body.String(), tc.body) || strings.Contains(res.Body.String(), "other") || tc.code < 400 && res.Header().Get("X-Repo-Commit") != commit {
			t.Fatalf("%s: %d %s", tc.path, res.Code, res.Body)
		}
	}
}
