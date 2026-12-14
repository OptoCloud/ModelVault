package api

import (
	"context"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/fit"
	"github.com/OptoCloud/ModelVault/internal/store"
)

// Tidy brings items queued by older versions in line with today's pick rules. Nothing is
// changed until the user ticks a proposal and applies it.

type tidyProposal struct {
	ID        int64             `json:"id"`
	Repo      string            `json:"repo"`
	Status    string            `json:"status"`
	Drop      map[string]string `json:"drop,omitempty"` // path -> why
	DropBytes int64             `json:"drop_bytes"`
	Archive   string            `json:"archive,omitempty"` // why it could be marked archive only
}

// originalFull says why a pick is a lab's or an original's full weights that run quickly on
// none of the machines: those are kept to have them, not to run them.
func originalFull(p *store.Pick, cf []catalog.File, res fit.Result) string {
	if p.ArchiveOnly || p.Folder == "dataset" || len(res.Badges) == 0 || res.WeightBytes == 0 {
		return ""
	}
	if p.OwnerRole != "lab" && (p.Model == nil || p.Model.Relation != "original") {
		return ""
	}
	if catalog.RepoQuant(p.Repo) != "" {
		return ""
	}
	for _, c := range catalog.Classify(cf, "") {
		if c.Format == "gguf" && c.Role == "weights" {
			return ""
		}
	}
	for _, b := range res.Badges {
		if b.Verdict == fit.Fits || b.Verdict == fit.Experts {
			return ""
		}
	}
	return "full-precision original weights that run quickly on none of your machines"
}

func (s *Server) tidyProposals(ctx context.Context) ([]tidyProposal, map[int64]*store.Pick, error) {
	picks, err := s.Store.ListPicks(ctx)
	if err != nil {
		return nil, nil, err
	}
	lc, err := s.listContext(ctx, picks)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]*store.Pick{}
	var out []tidyProposal
	for _, p := range picks {
		files, err := s.Store.PickFiles(ctx, p.ID)
		if err != nil {
			return nil, nil, err
		}
		p.Files = files
		byID[p.ID] = p
		cf := make([]catalog.File, len(files))
		for i, f := range files {
			cf[i] = catalog.File{Path: f.Path, Size: f.Size}
		}
		tp := tidyProposal{ID: p.ID, Repo: p.Repo, Status: p.Status}
		// files only change on items still fetching; a finished file is kept
		if p.Status == "queued" || p.Status == "running" {
			for path, why := range catalog.Tidy(cf) {
				i := slices.IndexFunc(files, func(f store.PickFile) bool { return f.Path == path })
				if i >= 0 && files[i].Status != "done" {
					if tp.Drop == nil {
						tp.Drop = map[string]string{}
					}
					tp.Drop[path] = why
					tp.DropBytes += files[i].Size
				}
			}
		}
		if p.Status != "cancelled" {
			tp.Archive = originalFull(p, cf, s.view(p, files, lc).Fit)
		}
		if len(tp.Drop) > 0 || tp.Archive != "" {
			out = append(out, tp)
		}
	}
	slices.SortFunc(out, func(a, b tidyProposal) int { return int(a.ID - b.ID) })
	return out, byID, nil
}

func (s *Server) getTidy(w http.ResponseWriter, r *http.Request) {
	out, _, err := s.tidyProposals(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	if out == nil {
		out = []tidyProposal{}
	}
	writeJSON(w, 200, out)
}

type tidyReq struct {
	Items []struct {
		ID      int64 `json:"id"`
		Drop    bool  `json:"drop"`
		Archive bool  `json:"archive"`
	} `json:"items"`
}

// applyTidy applies the ticked proposals, recomputed here: the browser only says which.
func (s *Server) applyTidy(w http.ResponseWriter, r *http.Request) {
	var req tidyReq
	if err := decode(w, r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	props, picks, err := s.tidyProposals(ctx)
	if err != nil {
		fail(w, 500, err)
		return
	}
	dropped, archived := 0, 0
	for _, it := range req.Items {
		i := slices.IndexFunc(props, func(tp tidyProposal) bool { return tp.ID == it.ID })
		if i < 0 {
			continue
		}
		tp, p := props[i], picks[it.ID]
		if it.Archive && tp.Archive != "" {
			if err := s.Store.SetArchiveOnly(ctx, p.ID, true); err != nil {
				fail(w, 500, err)
				return
			}
			archived++
		}
		if !it.Drop || len(tp.Drop) == 0 {
			continue
		}
		var keep []string
		for _, f := range p.Files {
			if tp.Drop[f.Path] == "" {
				keep = append(keep, f.Path)
			}
		}
		if err := s.Worker.Stop(ctx, p.ID); err != nil {
			fail(w, 500, err)
			return
		}
		gone, err := s.Store.ReplacePickFiles(ctx, p.ID, keep)
		if err != nil {
			fail(w, 500, err)
			return
		}
		s.Worker.DropPartials(ctx, p.ID, gone)
		s.Worker.WriteSums(ctx, p.ID)
		dropped += len(gone)
		s.Log.Info("tidied", "item", p.ID, "repo", p.Repo, "dropped", len(gone), "by", user(r),
			"paths", strings.Join(slices.Sorted(maps.Keys(tp.Drop)), ","))
	}
	if dropped > 0 {
		s.Worker.Wake()
	}
	s.Worker.Export(ctx)
	writeJSON(w, 200, map[string]int{"dropped_files": dropped, "archived": archived})
}
