package api

import (
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/OptoCloud/ModelVault/internal/store"
)

// Only completed picks are visible. Main means the most recently picked complete revision.
func (s *Server) mirror() http.Handler {
	root := http.NewServeMux()
	mux := http.NewServeMux()
	root.Handle("/api/", mux)
	for _, base := range []string{"models", "datasets"} {
		kind := "model"
		prefix := ""
		if base == "datasets" {
			kind = "dataset"
			prefix = "/datasets"
		}
		handler := func(w http.ResponseWriter, r *http.Request) {
			repo := r.PathValue("owner") + "/" + r.PathValue("repo")
			rev := r.PathValue("revision")
			if r.PathValue("tree") != "" {
				rev = r.PathValue("tree")
			}
			picks, err := s.Store.MirrorPicks(r.Context(), kind, repo, rev)
			if err != nil {
				fail(w, 500, err)
				return
			}
			for _, p := range picks {
				files, err := s.Store.PickFiles(r.Context(), p.ID)
				if err != nil {
					fail(w, 500, err)
					return
				}
				w.Header().Set("Cache-Control", "private, no-cache")
				w.Header().Set("X-Repo-Commit", p.Revision)
				target := r.PathValue("file")
				siblings := []map[string]any{}
				for _, f := range files {
					if f.Corrupt || f.Status != "done" || f.Blob == "" {
						continue
					}
					if target != "" && target == f.Path {
						s.serveBlob(w, r, f)
						return
					}
					if r.PathValue("tree") != "" {
						entry := map[string]any{"type": "file", "path": f.Path, "size": f.Size, "oid": f.GitOID}
						if f.SHA256 != "" {
							entry["lfs"] = map[string]any{"oid": f.SHA256, "size": f.Size, "pointerSize": 0}
						}
						siblings = append(siblings, entry)
						continue
					}
					entry := map[string]any{"rfilename": f.Path, "size": f.Size}
					if f.GitOID != "" {
						entry["blobId"] = f.GitOID
					} else {
						entry["lfs"] = map[string]any{"sha256": f.Blob, "size": f.Size, "pointerSize": 0}
					}
					siblings = append(siblings, entry)
				}
				if target != "" {
					break
				}
				if r.PathValue("tree") != "" {
					writeJSON(w, 200, siblings)
					return
				}
				writeJSON(w, 200, map[string]any{"id": repo, "modelId": repo, "sha": p.Revision, "siblings": siblings, "private": true, "gated": p.Gated})
				return
			}
			http.NotFound(w, r)
		}
		api := "GET /api/" + base + "/{owner}/{repo}"
		mux.HandleFunc(api, handler)
		mux.HandleFunc(api+"/revision/{revision}", handler)
		mux.HandleFunc(api+"/tree/{tree}", handler)
		files := http.NewServeMux()
		root.Handle(prefix+"/", files)
		files.HandleFunc("GET "+prefix+"/{owner}/{repo}/resolve/{revision}/{file...}", handler)
	}
	return root
}

func (s *Server) serveBlob(w http.ResponseWriter, r *http.Request, f store.PickFile) {
	path, err := s.Worker.BlobPath(f.Blob)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(path)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer file.Close()
	st, err := file.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() != f.Size {
		http.Error(w, "invalid blob", 500)
		return
	}
	tag := f.Blob
	if f.GitOID != "" {
		tag = f.GitOID
	}
	w.Header().Set("ETag", fmt.Sprintf("%q", tag))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", "attachment")
	http.ServeContent(w, r, strings.TrimSpace(f.Path), st.ModTime(), file)
}
