package api

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"

	"github.com/OptoCloud/ModelVault/internal/safepath"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/internal/swarm"
)

type shareRequest struct {
	Path    string
	License string
	Confirm bool
	Trace   string
}

func (q shareRequest) check(p *store.Pick, block bool) error {
	if p.Source != "hf" || p.Gated || p.Status != "done" {
		return errors.New("sharing requires a complete public Hub pick")
	}
	license := ""
	if p.Model != nil {
		license = p.Model.License
	}
	unknown := func(v string) bool {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "", "other", "unknown", "none", "noassertion":
			return true
		}
		return false
	}
	if unknown(license) {
		license = q.License
	}
	if unknown(license) {
		return errors.New("enter the licence for this item first")
	}
	switch strings.ToLower(strings.TrimSpace(license)) {
	case "apache-2.0", "mit", "bsd-2-clause", "bsd-3-clause", "cc-by-4.0", "cc-by-3.0":
	default:
		if !q.Confirm {
			return fmt.Errorf("confirm redistribution rights under %s", license)
		}
	}
	switch q.Trace {
	case "covered":
		if block || !q.Confirm {
			return errors.New("TRACE-covered sharing blocked or not confirmed")
		}
	case "outside":
	default:
		return errors.New("review TRACE coverage including the base model")
	}
	return nil
}
func (s *Server) share(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPick(w, r)
	if !ok {
		return
	}
	var q shareRequest
	if err := decode(w, r, &q); err != nil {
		fail(w, 400, err)
		return
	}
	if err := q.check(p, s.Cfg.BlockTrace); err != nil {
		fail(w, 403, err)
		return
	}
	if _, err := safepath.Rel(q.Path); err != nil {
		fail(w, 400, err)
		return
	}
	for _, f := range p.Files {
		if f.Corrupt || f.Path != q.Path || f.Status != "done" || f.SHA256 == "" || f.Blob != f.SHA256 {
			continue
		}
		path, err := s.Worker.BlobPath(f.Blob)
		if err != nil {
			fail(w, 500, err)
			return
		}
		file, err := os.Open(path)
		if err != nil {
			fail(w, 500, err)
			return
		}
		owned := true
		defer func() {
			if owned {
				file.Close()
			}
		}()
		mi, err := swarm.Publish(r.Context(), file, f.Path, f.Blob, f.Size)
		if err != nil {
			fail(w, 409, err)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/seed") {
			if err = s.Seeds.Start(mi, file); err != nil {
				fail(w, 409, err)
				return
			}
			owned = false
			writeJSON(w, 200, s.Seeds.List())
			return
		}
		w.Header().Set("Content-Type", "application/x-bittorrent")
		w.Header().Set("Content-Disposition", "attachment; filename="+mi.HashInfoBytes().HexString()+".torrent")
		if err = mi.Write(w); err != nil {
			s.Log.Warn("publish", "err", err)
		}
		return
	}
	fail(w, 400, errors.New("pick a verified SHA-256 file"))
}
