package hf

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaskedLFS(t *testing.T) {
	hash := strings.Repeat("a", 64)
	for _, tc := range []struct {
		status int
		etag   string
		ok     bool
	}{{302, "\"" + hash + "\"", true}, {200, hash, true}, {302, "***", false}, {403, hash, false}, {200, "", false}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer secret" {
				t.Error("missing authentication")
			}
			if strings.HasPrefix(r.URL.Path, "/api/") {
				fmt.Fprintf(w, `[{"type":"file","path":"a b","oid":"%s","lfs":{"oid":"***","size":7}}]`, strings.Repeat("b", 40))
				return
			}
			if r.Method != "HEAD" || !strings.HasSuffix(r.URL.Path, "/a b") {
				t.Error(r.URL)
			}
			w.Header().Set("Location", "/unexpected")
			w.Header().Set("X-Linked-Etag", tc.etag)
			w.WriteHeader(tc.status)
		}))
		c := Client{Endpoint: srv.URL, HTTP: srv.Client(), Token: "secret"}
		files, err := c.Tree(t.Context(), "model", "a/b", strings.Repeat("c", 40))
		srv.Close()
		if (err == nil) != tc.ok || tc.status == 403 && !errors.Is(err, ErrGated) || tc.ok && (len(files) != 1 || files[0].SHA256 != hash || files[0].GitOID != "" || files[0].Size != 7) {
			t.Fatalf("%+v: %+v %v", tc, files, err)
		}
	}
}
