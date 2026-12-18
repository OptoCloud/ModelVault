package api

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/fit"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/safepath"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/internal/swarm"
)

func decode(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(v)
}

func pathID(r *http.Request) (int64, error) { return strconv.ParseInt(r.PathValue("id"), 10, 64) }

// estimate judges files against every hardware target.
func (s *Server) estimate(ctx context.Context, kind string, files []catalog.File, moe bool, active float64) (fit.Result, error) {
	targets, err := s.Store.Targets(ctx)
	if err != nil {
		return fit.Result{}, err
	}
	if kind == "dataset" {
		return fit.Result{}, nil
	}
	return fit.Estimate(files, moe, active, targets), nil
}

type fitReq struct {
	Kind   string           `json:"kind"`
	MoE    bool             `json:"moe"`
	Active float64          `json:"active"`
	Files  map[string]int64 `json:"files"`
}

func (s *Server) fitCheck(w http.ResponseWriter, r *http.Request) {
	var req fitReq
	if err := decode(w, r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	files := make([]catalog.File, 0, len(req.Files))
	for p, n := range req.Files {
		files = append(files, catalog.File{Path: p, Size: n})
	}
	res, err := s.estimate(r.Context(), req.Kind, files, req.MoE, req.Active)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, res)
}

// checkPick refuses what runs nowhere unless it is kept as archive only, and what does not fit
// on the pool. skip leaves one pick's own pending bytes out (it is being edited).
func (s *Server) checkPick(ctx context.Context, kind string, files []store.RevFile, done map[string]bool, moe bool, active float64, archiveOnly bool, skip int64) (int, error) {
	cf := make([]catalog.File, len(files))
	var need int64
	for i, f := range files {
		cf[i] = catalog.File{Path: f.Path, Size: f.Size}
		if done[f.Path] {
			continue
		}
		if f.SHA256 != "" {
			if have, _ := s.Store.HasBlob(ctx, f.SHA256); have {
				continue
			}
		}
		need += f.Size
	}
	res, err := s.estimate(ctx, kind, cf, moe, active)
	if err != nil {
		return 500, err
	}
	if res.WeightBytes > 0 && len(res.Badges) > 0 && !res.Runs() && !archiveOnly {
		return http.StatusConflict, fmt.Errorf("needs about %s of memory, more than any of your machines has; tick \"archive only\" to keep it anyway",
			gib(res.EstimateBytes))
	}
	pending, err := s.Store.PendingBytes(ctx, skip)
	if err != nil {
		return 500, err
	}
	u, err := s.Worker.Space.Usage()
	if err != nil {
		return 500, err
	}
	if pending+need > u.Room {
		return http.StatusInsufficientStorage, fmt.Errorf("%s picked plus %s already queued, but only %s left before the pool passes %.0f%%",
			gib(need), gib(pending), gib(u.Room), u.MaxFill*100)
	}
	return 0, nil
}

// ---------------------------------------------------------------- create

type createReq struct {
	Torrent     string   `json:"torrent"`
	Source      string   `json:"source"`    // hf | civitai
	RepoType    string   `json:"repo_type"` // hf: model | dataset
	Repo        string   `json:"repo"`      // hf: owner/name; civitai: model id
	Ref         string   `json:"ref"`       // hf: branch, tag or commit
	Version     int64    `json:"version"`   // civitai: version id
	Paths       []string `json:"paths"`     // hf: file paths
	FileIDs     []int64  `json:"file_ids"`  // civitai: file ids
	Kind        string   `json:"kind"`
	Follow      bool     `json:"follow"`
	ArchiveOnly bool     `json:"archive_only"`
}

func (s *Server) createItem(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := decode(w, r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	if !slices.Contains(Kinds, req.Kind) {
		fail(w, 400, fmt.Errorf("kind must be one of %v", Kinds))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()

	var (
		in     store.RevisionInput
		paths  []string
		folder = req.Kind
		dest   string
		ref    = req.Ref
	)
	switch req.Source {
	case "hf":
		if ref == "" {
			ref = "main"
		}
		rv, err := s.resolveHF(ctx, req.RepoType, req.Repo, ref)
		if err != nil {
			fail(w, codeFor(err), err)
			return
		}
		in, paths = rv.in, req.Paths
		if req.RepoType == "dataset" {
			folder = "dataset"
		}
		owner, name, _ := strings.Cut(req.Repo, "/")
		dest = path.Join(folder, "hf", safepath.Segment(owner), safepath.Segment(name)+"@"+rv.info.SHA[:12])
	case "civitai":
		picked := map[int64]bool{}
		for _, id := range req.FileIDs {
			picked[id] = true
		}
		var names map[int64]string
		var err error
		in, names, err = s.civitaiRevision(ctx, req.Repo, req.Version, picked)
		if err != nil {
			fail(w, codeFor(err), err)
			return
		}
		for _, id := range req.FileIDs {
			n, ok := names[id]
			if !ok {
				fail(w, 400, fmt.Errorf("version %d has no file %d", req.Version, id))
				return
			}
			paths = append(paths, n)
		}
		ref = "latest"
		dest = path.Join(folder, "civitai", safepath.Segment(strings.ToLower(in.Owner)),
			fmt.Sprintf("%s-%s", in.ExtID, safepath.Segment(in.Title)), "v"+in.Ref)
	default:
		fail(w, 400, fmt.Errorf("source must be hf or civitai"))
		return
	}
	picked, err := pickedFiles(in.Files, paths)
	if err != nil {
		fail(w, 400, err)
		return
	}
	revID, err := s.Store.SaveRevision(ctx, in)
	if err != nil {
		fail(w, 500, err)
		return
	}
	// The same revision is one item: change its files instead of adding another.
	if dup, err := s.Store.ExistingPick(ctx, revID); err != nil {
		fail(w, 500, err)
		return
	} else if dup != 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error": fmt.Sprintf("already in the list as item %d; edit its files instead", dup), "existing_id": dup,
		})
		return
	}
	g := in.Guess
	if code, err := s.checkPick(ctx, folder, picked, nil, g.MoE, activeShare(g.ParamsTotal, g.ParamsActive), req.ArchiveOnly, 0); err != nil {
		fail(w, code, err)
		return
	}
	if req.Torrent != "" {
		if !s.Cfg.Torrents || req.Source != "hf" || in.Gated || !slices.ContainsFunc(picked, func(f store.RevFile) bool { return f.SHA256 != "" }) {
			fail(w, 400, errors.New("torrent needs an enabled server and a public Hub pick with SHA-256 files"))
			return
		}
		if err := swarm.Validate(req.Torrent); err != nil {
			fail(w, 400, err)
			return
		}
	}
	id, err := s.Store.CreateWithPlan(ctx, revID, folder, dest, user(r), req.ArchiveOnly, paths, req.Torrent)
	if err != nil {
		fail(w, 409, err)
		return
	}
	if req.Follow {
		p, err := s.Store.GetPick(ctx, id)
		if err == nil {
			err = s.Store.SetFollow(ctx, p.RepoID, true, ref)
		}
		if err != nil {
			s.Log.Warn("follow", "item", id, "err", err)
		}
	}
	s.Log.Info("queued", "item", id, "source", in.Source, "repo", in.ExtID, "rev", in.Ref, "files", len(paths), "by", user(r))
	s.Worker.Wake()
	writeJSON(w, 201, map[string]any{"id": id})
}

func codeFor(err error) int {
	if errors.Is(err, hf.ErrNotFound) || errors.Is(err, hf.ErrGated) || errors.Is(err, civitai.ErrNotFound) {
		return upstreamCode(err)
	}
	return 400
}

// pickedFiles checks that every asked-for path is in the revision and safe to use as a name.
func pickedFiles(all []store.RevFile, paths []string) ([]store.RevFile, error) {
	if len(paths) == 0 {
		return nil, fmt.Errorf("pick at least one file")
	}
	byPath := map[string]store.RevFile{}
	for _, f := range all {
		byPath[f.Path] = f
	}
	var out []store.RevFile
	seen := map[string]bool{}
	for _, p := range paths {
		f, ok := byPath[p]
		if !ok {
			return nil, fmt.Errorf("not in this revision: %s", p)
		}
		if _, err := safepath.Rel(p); err != nil {
			return nil, err
		}
		if !seen[p] {
			seen[p] = true
			out = append(out, f)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- list and detail

type itemView struct {
	Corrupt bool `json:"corrupt,omitempty"`
	*store.Pick
	InFlight int64      `json:"in_flight"`
	Speed    int64      `json:"speed"`
	Phase    string     `json:"phase,omitempty"` // running: starting, checking, downloading
	QueuePos int        `json:"queue_pos,omitempty"`
	Summary  string     `json:"summary"`
	Fit      fit.Result `json:"fit"`
	// Parent is the model this repo derives from, when that is another repo; ParentArchived
	// says whether a live pick of it exists.
	Parent         string `json:"parent,omitempty"`
	ParentArchived bool   `json:"parent_archived"`
	// Group is the model this repo is a form of, for grouping the queue by model.
	Group catalog.Group `json:"group"`
}

// listContext is what one item's view needs to know about the others.
type listContext struct {
	targets []fit.Target
	repos   map[string]bool // lower-case repo ids with a pick that is not cancelled
	pos     map[int64]int   // queue position of queued picks, 1 = next
	groups  map[string]catalog.Group
	files   map[int64][]store.PickFile
}

func (s *Server) listContext(ctx context.Context, picks []*store.Pick) (listContext, error) {
	lc := listContext{repos: map[string]bool{}, pos: map[int64]int{}, files: map[int64][]store.PickFile{}}
	var err error
	if lc.targets, err = s.Store.Targets(ctx); err != nil {
		return lc, err
	}
	var lineage []catalog.Lineage
	seen := map[string]bool{}
	queued := map[string][]*store.Pick{}
	for _, p := range picks {
		files, err := s.Store.PickFiles(ctx, p.ID)
		if err != nil {
			return lc, err
		}
		lc.files[p.ID] = files
		if k := strings.ToLower(p.Repo); !seen[k] && p.Source == "hf" {
			seen[k] = true
			l := catalog.Lineage{Repo: p.Repo, OwnerRole: p.OwnerRole}
			if p.Model != nil {
				l.Parent, l.Relation = p.Model.Name, p.Model.Relation
			}
			l.GGUF = slices.ContainsFunc(files, func(f store.PickFile) bool {
				return catalog.Format(f.Path) == "gguf" && catalog.IsWeight(f.Path) && catalog.AuxKind(f.Path) == ""
			})
			lineage = append(lineage, l)
		}
		if p.Status != "cancelled" {
			lc.repos[strings.ToLower(p.Repo)] = true
		}
		if p.Status == "queued" && !p.Paused {
			queued[p.Source] = append(queued[p.Source], p)
		}
	}
	for _, group := range queued {
		slices.SortFunc(group, func(a, b *store.Pick) int {
			return cmp.Or(cmp.Compare(b.Priority, a.Priority), cmp.Compare(a.Position, b.Position), cmp.Compare(a.ID, b.ID))
		})
		for i, pick := range group {
			lc.pos[pick.ID] = i + 1
		}
	}
	lc.groups = catalog.Groups(lineage)
	return lc, nil
}

func (s *Server) view(p *store.Pick, files []store.PickFile, lc listContext) itemView {
	v := itemView{Pick: p, QueuePos: lc.pos[p.ID], Corrupt: slices.ContainsFunc(files, func(f store.PickFile) bool { return f.Corrupt })}
	if p.Status == "running" {
		l := s.Worker.Live(p.ID)
		v.InFlight, v.Speed, v.Phase = l.InFlight, l.Speed, l.Phase
		if v.Phase == "" {
			v.Phase = "starting"
		}
	}
	cf := make([]catalog.File, len(files))
	for i, f := range files {
		cf[i] = catalog.File{Path: f.Path, Size: f.Size}
	}
	v.Summary = catalog.Summary(cf, catalog.RepoQuant(p.Repo))
	if p.Folder != "dataset" {
		moe, active := false, 0.0
		if p.Model != nil {
			moe, active = p.Model.MoE, activeShare(p.Model.ParamsTotal, p.Model.ParamsActive)
		}
		v.Fit = fit.Estimate(cf, moe, active, lc.targets)
	}
	if g, ok := lc.groups[strings.ToLower(p.Repo)]; ok {
		v.Group = g
	} else {
		v.Group = catalog.Group{Key: "repo:" + strings.ToLower(p.Repo), Name: p.Title, Order: "1|" + strings.ToLower(p.Repo)}
	}
	if p.Model != nil && p.Model.Name != "" && !strings.EqualFold(p.Model.Name, p.Repo) && p.Source == "hf" {
		v.Parent = p.Model.Name
		v.ParentArchived = lc.repos[strings.ToLower(p.Model.Name)]
	}
	return v
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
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
	out := make([]itemView, 0, len(picks))
	for _, p := range picks {
		out = append(out, s.view(p, lc.files[p.ID], lc))
	}
	writeJSON(w, 200, out)
}

func (s *Server) loadPick(w http.ResponseWriter, r *http.Request) (*store.Pick, bool) {
	id, err := pathID(r)
	if err != nil {
		fail(w, 400, err)
		return nil, false
	}
	p, err := s.Store.GetPick(r.Context(), id)
	if errors.Is(err, store.ErrNoPick) {
		fail(w, 404, err)
		return nil, false
	}
	if err != nil {
		fail(w, 500, err)
		return nil, false
	}
	return p, true
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPick(w, r)
	if !ok {
		return
	}
	picks, err := s.Store.ListPicks(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	lc, err := s.listContext(r.Context(), picks)
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, s.view(p, p.Files, lc))
}

// ---------------------------------------------------------------- actions

func (s *Server) itemAction(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPick(w, r)
	if !ok {
		return
	}
	action := path.Base(r.URL.Path)
	ctx := r.Context()
	var err error
	switch action {
	case "pause", "resume", "high", "normal", "low", "up", "down":
		err = s.Store.QueueAction(ctx, p.ID, action)
		if err == nil && action == "pause" {
			err = s.Worker.Stop(ctx, p.ID)
		}
		if err == nil {
			s.Worker.Wake()
		}
	case "cancel":
		switch p.Status {
		case "running":
			s.Worker.Cancel(p.ID)
		case "queued":
			var cancelled bool
			cancelled, err = s.Store.FromQueue(ctx, p.ID, "cancelled")
			if err == nil && !cancelled {
				s.Worker.Cancel(p.ID)
			}
		default:
			err = fmt.Errorf("item is %s", p.Status)
		}
	case "retry", "direct":
		// Old gated picks may have saved an LFS pointer as a Git blob.
		if p.Source == "hf" && p.Gated && slices.ContainsFunc(p.Files, func(f store.PickFile) bool { return f.Status != "done" && f.GitOID != "" }) {
			var rev *hfRevision
			rev, err = s.resolveHF(ctx, p.RepoType, p.Repo, p.Revision)
			if err != nil {
				break
			}
			if rev.info.SHA != p.Revision {
				err = errors.New("upstream changed pinned revision")
				break
			}
			if _, err = s.Store.SaveRevision(ctx, rev.in); err != nil {
				break
			}
		}
		if err = s.Store.Requeue(ctx, p.ID, action == "direct"); err == nil {
			s.Worker.Wake()
		}
	case "verify":
		var bad []string
		bad, err = s.Worker.Verify(ctx, p.ID)
		if err == nil {
			writeJSON(w, 200, map[string]any{"bad": bad, "checked": p.DoneFiles})
			return
		}
	case "follow", "unfollow":
		ref := "main"
		if p.Source == "civitai" {
			ref = "latest"
		}
		err = s.Store.SetFollow(ctx, p.RepoID, action == "follow", ref)
	case "check":
		if !p.Follow {
			err = fmt.Errorf("turn on update checks for it first")
			break
		}
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		var latest string
		latest, err = s.Worker.Latest(cctx, p.Source, p.RepoType, p.Repo, p.FollowRef)
		cancel()
		if err == nil {
			err = s.Store.SetLatest(ctx, p.RepoID, latest)
		}
	case "archive", "unarchive":
		err = s.Store.SetArchiveOnly(ctx, p.ID, action == "archive")
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, 200, map[string]string{"ok": action})
}

type editReq struct {
	Paths       []string `json:"paths"`
	ArchiveOnly bool     `json:"archive_only"`
}

// editFiles changes which files of a pick's revision are fetched. A running pick is stopped
// first and requeued. A dropped finished file loses its library name; its bytes stay in the store.
func (s *Server) editFiles(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPick(w, r)
	if !ok {
		return
	}
	var req editReq
	if err := decode(w, r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	all, err := s.Store.RevisionFiles(ctx, p.RevisionID)
	if err != nil {
		fail(w, 500, err)
		return
	}
	picked, err := pickedFiles(all, req.Paths)
	if err != nil {
		fail(w, 400, err)
		return
	}
	done := map[string]bool{}
	for _, f := range p.Files {
		if f.Status == "done" {
			done[f.Path] = true
		}
	}
	moe, active := false, 0.0
	if p.Model != nil {
		moe, active = p.Model.MoE, activeShare(p.Model.ParamsTotal, p.Model.ParamsActive)
	}
	archiveOnly := req.ArchiveOnly
	if code, err := s.checkPick(ctx, p.Folder, picked, done, moe, active, archiveOnly, p.ID); err != nil {
		fail(w, code, err)
		return
	}
	if err := s.Worker.Stop(ctx, p.ID); err != nil {
		fail(w, 500, err)
		return
	}
	dropped, err := s.Store.ReplacePickFiles(ctx, p.ID, req.Paths)
	if err != nil {
		fail(w, 500, err)
		return
	}
	if archiveOnly != p.ArchiveOnly {
		_ = s.Store.SetArchiveOnly(ctx, p.ID, archiveOnly)
	}
	for _, f := range dropped {
		if f.Status == "done" {
			s.Worker.Unlink(p.Dest, f.Path, f.Blob)
		}
	}
	s.Worker.DropPartials(ctx, p.ID, dropped)
	s.Worker.WriteSums(ctx, p.ID)
	s.Log.Info("edited", "item", p.ID, "repo", p.Repo, "files", len(req.Paths), "dropped", len(dropped), "by", user(r))
	s.Worker.Wake()
	s.Worker.Export(ctx)
	writeJSON(w, 200, map[string]any{"id": p.ID, "dropped": len(dropped)})
}

// removeItem forgets a cancelled or failed pick with nothing finished, and clears its partial
// files. Finished files are only ever removed by hand.
func (s *Server) removeItem(w http.ResponseWriter, r *http.Request) {
	p, ok := s.loadPick(w, r)
	if !ok {
		return
	}
	switch p.Status {
	case "cancelled", "failed":
	case "done":
		fail(w, http.StatusConflict, fmt.Errorf("finished items stay in the archive; edit its files to drop some"))
		return
	default:
		fail(w, http.StatusConflict, fmt.Errorf("item is %s; cancel it first", p.Status))
		return
	}
	if p.DoneFiles > 0 {
		fail(w, http.StatusConflict, fmt.Errorf("%d file(s) of it are downloaded; edit its files to drop them first", p.DoneFiles))
		return
	}
	s.Worker.DropPartials(r.Context(), p.ID, p.Files)
	if err := s.Store.DeletePick(r.Context(), p.ID); err != nil {
		fail(w, 500, err)
		return
	}
	s.Worker.Export(context.WithoutCancel(r.Context()))
	s.Log.Info("removed", "item", p.ID, "repo", p.Repo, "by", user(r))
	writeJSON(w, 200, map[string]any{"removed": p.ID})
}

// ---------------------------------------------------------------- catalog corrections

type modelReq struct {
	Model        string `json:"model"`
	Family       string `json:"family"`
	Relation     string `json:"relation"`
	ParamsTotal  int64  `json:"params_total"`
	ParamsActive int64  `json:"params_active"`
	MoE          bool   `json:"moe"`
}

func (s *Server) setModel(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	var req modelReq
	if err := decode(w, r, &req); err != nil {
		fail(w, 400, err)
		return
	}
	if err := s.Store.SetModel(r.Context(), id, strings.TrimSpace(req.Model), strings.TrimSpace(req.Family), req.Relation,
		req.ParamsTotal, req.ParamsActive, req.MoE); err != nil {
		fail(w, 400, err)
		return
	}
	s.Worker.Export(r.Context())
	writeJSON(w, 200, map[string]any{"ok": true})
}

// ---------------------------------------------------------------- hardware targets

func (s *Server) listTargets(w http.ResponseWriter, r *http.Request) {
	t, err := s.Store.Targets(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, t)
}

func (s *Server) saveTarget(w http.ResponseWriter, r *http.Request) {
	var t fit.Target
	if err := decode(w, r, &t); err != nil {
		fail(w, 400, err)
		return
	}
	id, err := s.Store.SaveTarget(r.Context(), t)
	if err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, map[string]any{"id": id})
}

func (s *Server) deleteTarget(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r)
	if err != nil {
		fail(w, 400, err)
		return
	}
	if err := s.Store.DeleteTarget(r.Context(), id); err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": id})
}
