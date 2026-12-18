package api

import (
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path/filepath"

	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/store"
)

func (s *Server) archive(w http.ResponseWriter, r *http.Request) {
	origins, err := s.Store.Origins(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	blobs, err := s.Store.Blobs(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"origins": origins, "blobs": blobs})
}

func (s *Server) quarantine(w http.ResponseWriter, r *http.Request) {
	evidence, err := s.Store.Evidence(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	known := map[string]bool{}
	for _, e := range evidence {
		known[e.Actual] = true
	}
	// Older versions kept only the bytes and their digest.
	files, err := os.ReadDir(filepath.Join(s.Worker.Root, "quarantine"))
	if err != nil && !os.IsNotExist(err) {
		fail(w, 500, err)
		return
	}
	for _, f := range files {
		hash := f.Name()
		if _, err := hex.DecodeString(hash); err == nil && len(hash) == 64 && f.Type().IsRegular() && !known[hash] {
			evidence = append(evidence, store.Evidence{Actual: hash})
		}
	}
	writeJSON(w, 200, evidence)
}
func (s *Server) policy(w http.ResponseWriter, r *http.Request) {
	var p fetch.Policy
	if err := decode(w, r, &p); err != nil {
		fail(w, 400, err)
		return
	}
	if err := s.Worker.Configure(r.Context(), p); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, s.Worker.ScanState())
}
func (s *Server) startScan(w http.ResponseWriter, r *http.Request) {
	if !s.Worker.RequestScan() {
		fail(w, 409, fmt.Errorf("scan already running"))
		return
	}
	writeJSON(w, 202, s.Worker.ScanState())
}
