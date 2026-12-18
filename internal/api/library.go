package api

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/fit"
	"github.com/OptoCloud/ModelVault/internal/store"
)

// libraryItem is one pick in full, for the queue's JSON copy: everything selected for storage,
// file by file, and whether it is kept to run or only for the archive.
type libraryItem struct {
	ID          int64          `json:"id"`
	Model       string         `json:"model"` // the group it sits under: Gemma 4 31B
	Tier        string         `json:"tier"`  // original | quant | derivative
	Repo        string         `json:"repo"`
	Source      string         `json:"source"`
	RepoType    string         `json:"repo_type"`
	Kind        string         `json:"kind"`
	Owner       string         `json:"owner"`
	OwnerRole   string         `json:"owner_role"`
	Revision    string         `json:"revision"`
	Label       string         `json:"label,omitempty"`
	Page        string         `json:"page"`
	Gated       bool           `json:"gated"`
	Status      string         `json:"status"`
	Error       string         `json:"error,omitempty"`
	Purpose     string         `json:"purpose"` // run | archive
	ArchiveOnly bool           `json:"archive_only"`
	Lineage     *store.Model   `json:"lineage,omitempty"`
	Pick        string         `json:"pick"`
	Path        string         `json:"path"` // library/...
	Follow      string         `json:"follow,omitempty"`
	RequestedBy string         `json:"requested_by"`
	CreatedAt   string         `json:"created_at"`
	FinishedAt  string         `json:"finished_at,omitempty"`
	Files       int            `json:"file_count"`
	DoneFiles   int            `json:"done_files"`
	Bytes       int64          `json:"bytes"`
	DoneBytes   int64          `json:"done_bytes"`
	Fit         []fit.Badge    `json:"fit,omitempty"`
	Components  []libraryGroup `json:"components"`
}

type libraryGroup struct {
	Key     string        `json:"key"`
	Role    string        `json:"role"` // weights | aux | config | docs
	AuxKind string        `json:"aux_kind,omitempty"`
	Quant   string        `json:"quant,omitempty"`
	Format  string        `json:"format,omitempty"`
	IsCopy  bool          `json:"is_copy,omitempty"`
	Bytes   int64         `json:"bytes"`
	Files   []libraryFile `json:"files"`
}

type libraryFile struct {
	Transport string `json:"transport,omitempty"`
	Path      string `json:"path"`
	Size      int64  `json:"size"`
	Status    string `json:"status"`
	SHA256    string `json:"sha256,omitempty"` // published upstream
	Blob      string `json:"blob,omitempty"`   // the stored bytes' SHA-256
	Library   string `json:"library"`          // library/.../path
	Store     string `json:"store,omitempty"`  // store/ab/<sha>, once stored
	Error     string `json:"error,omitempty"`
}

func (s *Server) library(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	picks, err := s.Store.ListPicks(ctx)
	if err != nil {
		fail(w, 500, err)
		return
	}
	lc, err := s.listContext(ctx, picks)
	if err != nil {
		fail(w, 500, err)
		return
	}
	tiers := []string{"original", "quant", "derivative"}
	out := make([]libraryItem, 0, len(picks))
	for _, p := range picks {
		files := lc.files[p.ID]
		v := s.view(p, files, lc)
		it := libraryItem{
			ID: p.ID, Model: v.Group.Name, Tier: tiers[min(max(v.Group.Tier, 0), 2)],
			Repo: p.Repo, Source: p.Source, RepoType: p.RepoType, Kind: p.Folder, Owner: p.Owner, OwnerRole: p.OwnerRole,
			Revision: p.Revision, Label: p.Label, Page: p.Page, Gated: p.Gated, Status: p.Status, Error: p.Error,
			Purpose: "run", ArchiveOnly: p.ArchiveOnly, Lineage: p.Model, Pick: v.Summary, Path: "library/" + p.Dest,
			RequestedBy: p.RequestedBy, CreatedAt: p.CreatedAt, FinishedAt: p.FinishedAt, Files: len(files),
		}
		if p.ArchiveOnly {
			it.Purpose = "archive"
		} else {
			it.Fit = v.Fit.Badges
		}
		if p.Follow {
			it.Follow = p.FollowRef
		}
		byPath := map[string]store.PickFile{}
		cf := make([]catalog.File, len(files))
		for i, f := range files {
			byPath[f.Path] = f
			cf[i] = catalog.File{Path: f.Path, Size: f.Size}
			it.Bytes += f.Size
			if f.Status == "done" {
				it.DoneFiles++
				it.DoneBytes += f.Size
			}
		}
		for _, c := range catalog.Classify(cf, catalog.RepoQuant(p.Repo)) {
			g := libraryGroup{Key: c.Key, Role: c.Role, AuxKind: c.AuxKind, Quant: c.Quant, Format: c.Format, IsCopy: c.IsCopy, Bytes: c.Bytes}
			for _, path := range c.Paths {
				f := byPath[path]
				lf := libraryFile{Transport: f.Transport, Path: f.Path, Size: f.Size, Status: f.Status, SHA256: f.SHA256, Blob: f.Blob,
					Library: it.Path + "/" + f.Path, Error: f.Error}
				if len(f.Blob) == 64 {
					lf.Store = "store/" + f.Blob[:2] + "/" + f.Blob
				}
				g.Files = append(g.Files, lf)
			}
			it.Components = append(it.Components, g)
		}
		rank := map[string]int{"weights": 0, "aux": 1, "config": 2, "docs": 3}
		slices.SortStableFunc(it.Components, func(a, b libraryGroup) int { return rank[a.Role] - rank[b.Role] })
		out = append(out, it)
	}
	writeJSON(w, 200, out)
}
