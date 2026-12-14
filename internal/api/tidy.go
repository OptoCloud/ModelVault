package api

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"path"
	"slices"
	"strconv"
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
	Addons    []tidyAddon       `json:"addons,omitempty"`  // add-ons the repo has and the pick lacks
}

// tidyAddon is one add-on kind a pick could gain, with its precisions; Sel is the usual one.
type tidyAddon struct {
	Kind     string         `json:"kind"`
	Text     string         `json:"text"`
	Variants []addonVariant `json:"variants"`
	Sel      string         `json:"sel"`
}

type addonVariant struct {
	Label string   `json:"label"`
	Bytes int64    `json:"bytes"`
	Paths []string `json:"-"`
}

const dismissedKey = "tidy_dismissed"

// dismissed proposals are remembered as "<item>:<rule>", rule being drop, archive or addon:<kind>.
func (s *Server) dismissed(ctx context.Context) (map[string]bool, error) {
	v, err := s.Store.Setting(ctx, dismissedKey)
	if err != nil || v == "" {
		return map[string]bool{}, err
	}
	var list []string
	if err := json.Unmarshal([]byte(v), &list); err != nil {
		return map[string]bool{}, nil
	}
	m := map[string]bool{}
	for _, k := range list {
		m[k] = true
	}
	return m, nil
}

// missingAddons lists add-on kinds the revision offers in the pick's weight format and the
// pick has none of: picks queued before add-ons were offered went without them.
func (s *Server) missingAddons(ctx context.Context, p *store.Pick, files []store.PickFile) ([]tidyAddon, error) {
	picked := make([]catalog.File, len(files))
	for i, f := range files {
		picked[i] = catalog.File{Path: f.Path, Size: f.Size}
	}
	gguf, weights := false, false
	have := map[string]bool{}
	for _, c := range catalog.Classify(picked, "") {
		switch {
		case c.Role == "aux":
			have[c.AuxKind] = true
		case c.Role == "weights" && !c.IsCopy:
			weights = true
			gguf = gguf || c.Format == "gguf"
		}
	}
	if !weights {
		return nil, nil
	}
	all, err := s.Store.RevisionFiles(ctx, p.RevisionID)
	if err != nil {
		return nil, err
	}
	rf := make([]catalog.File, len(all))
	for i, f := range all {
		rf[i] = catalog.File{Path: f.Path, Size: f.Size}
	}
	byKind := map[string]*tidyAddon{}
	var kinds []string
	for _, c := range catalog.Classify(rf, "") {
		// an importance matrix is for making quants, not for running one: not offered
		if c.Role != "aux" || have[c.AuxKind] || c.AuxKind == "imatrix" || (c.Format == "gguf") != gguf {
			continue
		}
		a := byKind[c.AuxKind]
		if a == nil {
			a = &tidyAddon{Kind: c.AuxKind, Text: catalog.AuxKinds[c.AuxKind]}
			byKind[c.AuxKind] = a
			kinds = append(kinds, c.AuxKind)
		}
		label := c.Quant
		if label == "" {
			label = path.Base(c.Paths[0])
		}
		a.Variants = append(a.Variants, addonVariant{Label: label, Bytes: c.Bytes, Paths: c.Paths})
	}
	var out []tidyAddon
	for _, k := range kinds {
		a := byKind[k]
		slices.SortFunc(a.Variants, func(x, y addonVariant) int { return int(x.Bytes - y.Bytes) })
		// the model page's choice: F16 for a vision adapter, Q8_0 otherwise, else the smallest
		want := "Q8_0"
		if k == "mmproj" {
			want = "F16"
		}
		a.Sel = a.Variants[0].Label
		for _, v := range a.Variants {
			if strings.EqualFold(v.Label, want) {
				a.Sel = v.Label
			}
		}
		out = append(out, *a)
	}
	return out, nil
}

// heldGGUF names a GGUF pick in the library that derives from repo, if there is one.
func heldGGUF(repo string, picks []*store.Pick, lc listContext) string {
	parent := map[string]string{}
	for _, q := range picks {
		if q.Model != nil {
			parent[strings.ToLower(q.Repo)] = strings.ToLower(q.Model.Name)
		}
	}
	target := strings.ToLower(repo)
	for _, q := range picks {
		if q.Status == "cancelled" || strings.EqualFold(q.Repo, repo) {
			continue
		}
		if !slices.ContainsFunc(lc.files[q.ID], func(f store.PickFile) bool {
			return catalog.Format(f.Path) == "gguf" && catalog.AuxKind(f.Path) == ""
		}) {
			continue
		}
		cur := strings.ToLower(q.Repo)
		for range 8 {
			next, ok := parent[cur]
			if !ok || next == cur {
				break
			}
			if next == target {
				return q.Repo
			}
			cur = next
		}
	}
	return ""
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
	gone, err := s.dismissed(ctx)
	if err != nil {
		return nil, nil, err
	}
	byID := map[int64]*store.Pick{}
	var out []tidyProposal
	for _, p := range picks {
		files := lc.files[p.ID]
		p.Files = files
		byID[p.ID] = p
		cf := make([]catalog.File, len(files))
		for i, f := range files {
			cf[i] = catalog.File{Path: f.Path, Size: f.Size}
		}
		tp := tidyProposal{ID: p.ID, Repo: p.Repo, Status: p.Status}
		key := func(rule string) string { return strconv.FormatInt(p.ID, 10) + ":" + rule }
		// Proposals are worked out from the files as they are now, so a change already made
		// (by Tidy or by hand) proposes nothing. Files only change on items still fetching.
		if (p.Status == "queued" || p.Status == "running") && !gone[key("drop")] {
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
		if p.Status != "cancelled" && !gone[key("archive")] {
			v := s.view(p, files, lc)
			tp.Archive = originalFull(p, cf, v.Fit)
			if tp.Archive == "" && !p.ArchiveOnly && v.Group.Tier == 2 && v.Fit.WeightBytes >= 8<<30 &&
				!slices.ContainsFunc(cf, func(f catalog.File) bool { return catalog.Format(f.Path) == "gguf" }) {
				if q := heldGGUF(p.Repo, picks, lc); q != "" {
					tp.Archive = "derivative full weights; its GGUF " + q + " is in the library"
				}
			}
		}
		if p.Status == "queued" || p.Status == "running" || p.Status == "done" {
			addons, err := s.missingAddons(ctx, p, files)
			if err != nil {
				return nil, nil, err
			}
			for _, a := range addons {
				if !gone[key("addon:"+a.Kind)] {
					tp.Addons = append(tp.Addons, a)
				}
			}
		}
		if len(tp.Drop) > 0 || tp.Archive != "" || len(tp.Addons) > 0 {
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
		ID      int64             `json:"id"`
		Drop    bool              `json:"drop"`
		Archive bool              `json:"archive"`
		Addons  map[string]string `json:"addons"`  // kind -> precision label to add
		Dismiss []string          `json:"dismiss"` // drop, archive, addon:<kind>: stop proposing it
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
	gone, err := s.dismissed(ctx)
	if err != nil {
		fail(w, 500, err)
		return
	}
	dropped, added, archived, dismissed := 0, 0, 0, 0
	for _, it := range req.Items {
		for _, d := range it.Dismiss {
			if d == "drop" || d == "archive" || strings.HasPrefix(d, "addon:") {
				gone[strconv.FormatInt(it.ID, 10)+":"+d] = true
				dismissed++
			}
		}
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
		var add []string
		for _, a := range tp.Addons {
			label, ok := it.Addons[a.Kind]
			if !ok {
				continue
			}
			j := slices.IndexFunc(a.Variants, func(v addonVariant) bool { return v.Label == label })
			if j < 0 {
				continue
			}
			add = append(add, a.Variants[j].Paths...)
		}
		drop := it.Drop && len(tp.Drop) > 0
		if !drop && len(add) == 0 {
			continue
		}
		var keep []string
		for _, f := range p.Files {
			if !drop || tp.Drop[f.Path] == "" {
				keep = append(keep, f.Path)
			}
		}
		keep = append(keep, add...)
		if err := s.Worker.Stop(ctx, p.ID); err != nil {
			fail(w, 500, err)
			return
		}
		out, err := s.Store.ReplacePickFiles(ctx, p.ID, keep)
		if err != nil {
			fail(w, 500, err)
			return
		}
		s.Worker.DropPartials(ctx, p.ID, out)
		s.Worker.WriteSums(ctx, p.ID)
		dropped += len(out)
		added += len(add)
		s.Log.Info("tidied", "item", p.ID, "repo", p.Repo, "dropped", len(out), "added", len(add), "by", user(r))
	}
	if dismissed > 0 {
		list := slices.Sorted(maps.Keys(gone))
		b, _ := json.Marshal(list)
		if err := s.Store.SetSetting(ctx, dismissedKey, string(b)); err != nil {
			fail(w, 500, err)
			return
		}
	}
	if dropped+added > 0 {
		s.Worker.Wake()
	}
	s.Worker.Export(ctx)
	writeJSON(w, 200, map[string]int{"dropped_files": dropped, "added_files": added, "archived": archived, "dismissed": dismissed})
}
