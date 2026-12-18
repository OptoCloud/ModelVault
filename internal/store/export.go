package store

import (
	"context"
	"encoding/json"
	"time"
)

// Catalog is catalog.json: the map from hash to model, enough to re-index store/ without the
// database. Only finished files are in it.
type Catalog struct {
	Origins     []Origin       `json:"origins"`
	GeneratedAt string         `json:"generated_at"`
	Layout      string         `json:"layout"`
	Picks       []CatalogEntry `json:"picks"`
}

type CatalogEntry struct {
	Source   string        `json:"source"`
	Repo     string        `json:"repo"`
	Title    string        `json:"title"`
	Revision string        `json:"revision"`
	Kind     string        `json:"kind"`
	Library  string        `json:"library"`
	Page     string        `json:"page"`
	Model    *Model        `json:"model,omitempty"`
	Files    []CatalogFile `json:"files"`
}

type CatalogFile struct {
	Transport      string `json:"transport,omitempty"`
	Path           string `json:"path"`
	Size           int64  `json:"size"`
	SHA256         string `json:"sha256"`
	UpstreamSHA256 string `json:"upstream_sha256,omitempty"`
	UpstreamGitOID string `json:"upstream_git_oid,omitempty"`
	URL            string `json:"url"`
}

func (s *Store) Export(ctx context.Context) ([]byte, error) {
	picks, err := s.ListPicks(ctx)
	if err != nil {
		return nil, err
	}
	c := Catalog{GeneratedAt: time.Now().UTC().Format(time.RFC3339), Layout: "store/<first two hex digits>/<sha256>; library/<kind>/... are hardlinks to them"}
	for i := len(picks) - 1; i >= 0; i-- {
		p := picks[i]
		files, err := s.PickFiles(ctx, p.ID)
		if err != nil {
			return nil, err
		}
		e := CatalogEntry{Source: p.Source, Repo: p.Repo, Title: p.Title, Revision: p.Revision, Kind: p.Folder,
			Library: "library/" + p.Dest, Page: p.Page, Model: p.Model}
		for _, f := range files {
			if f.Status == "done" && f.Blob != "" {
				e.Files = append(e.Files, CatalogFile{Transport: f.Transport, Path: f.Path, Size: f.Size, SHA256: f.Blob,
					UpstreamSHA256: f.SHA256, UpstreamGitOID: f.GitOID, URL: f.URL})
			}
		}
		if len(e.Files) > 0 {
			c.Picks = append(c.Picks, e)
		}
	}
	c.Origins, err = s.Origins(ctx)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(c, "", "  ")
}
