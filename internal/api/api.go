// Package api is the JSON API the SvelteKit UI calls, and the static UI itself.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/config"
	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/fit"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/safepath"
	"github.com/OptoCloud/ModelVault/internal/store"
)

var Kinds = []string{"llm", "image", "audio", "embed", "vision", "dataset", "other"}

type Server struct {
	Cfg     *config.Config
	Store   *store.Store
	Worker  *fetch.Worker
	HF      *hf.Client
	Civitai *civitai.Client
	UI      fs.FS
	Log     *slog.Logger
}

type ctxKey struct{}

func user(r *http.Request) string { s, _ := r.Context().Value(ctxKey{}).(string); return s }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })

	api := http.NewServeMux()
	api.HandleFunc("GET /api/status", s.status)
	api.HandleFunc("GET /api/search", s.search)
	api.HandleFunc("GET /api/hf/repo", s.hfRepo)
	api.HandleFunc("GET /api/civitai/model", s.civitaiModel)
	api.HandleFunc("POST /api/fit", s.fitCheck)
	api.HandleFunc("GET /api/items", s.listItems)
	api.HandleFunc("POST /api/items", s.createItem)
	api.HandleFunc("GET /api/items/{id}", s.getItem)
	api.HandleFunc("POST /api/items/{id}/cancel", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/retry", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/verify", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/follow", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/unfollow", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/check", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/files", s.editFiles)
	api.HandleFunc("POST /api/items/{id}/remove", s.removeItem)
	mux.Handle("/api/", s.auth(api))
	mux.Handle("/", s.auth(s.static()))
	return securityHeaders(mux)
}

// auth trusts the SSO proxy's user header only from the proxy's own address. Writes must be
// JSON from the same origin, which a cross-site form cannot send.
func (s *Server) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := ""
		if s.Cfg.NoAuth {
			u = "dev"
		} else if s.trusted(r.RemoteAddr) {
			u = r.Header.Get(s.Cfg.UserHeader)
		}
		if u == "" {
			http.Error(w, "not signed in through the gate", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
				http.Error(w, "JSON only", http.StatusUnsupportedMediaType)
				return
			}
			if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
				http.Error(w, "cross-site request refused", http.StatusForbidden)
				return
			}
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, u)))
	})
}

func (s *Server) trusted(remote string) bool {
	host, _, err := net.SplitHostPort(remote)
	if err != nil {
		return false
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	a = a.Unmap()
	for _, p := range s.Cfg.TrustedProxies {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: https:; style-src 'self' 'unsafe-inline'; script-src 'self' 'unsafe-inline'; connect-src 'self'; frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

// static serves the SvelteKit build; unknown paths get the SPA shell.
func (s *Server) static() http.Handler {
	files := http.FileServerFS(s.UI)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(path.Clean(r.URL.Path), "/")
		if p == "" {
			p = "index.html"
		}
		if _, err := fs.Stat(s.UI, p); err != nil {
			// a missing script or asset is a 404, not the page shell served as JavaScript
			if strings.HasPrefix(p, "_app/") || path.Ext(p) != "" {
				http.NotFound(w, r)
				return
			}
			r2 := r.Clone(r.Context())
			r2.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
			files.ServeHTTP(w, r2)
			return
		}
		if strings.HasPrefix(p, "_app/immutable/") {
			w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func fail(w http.ResponseWriter, code int, err error) {
	writeJSON(w, code, map[string]string{"error": err.Error()})
}

func upstreamCode(err error) int {
	switch {
	case errors.Is(err, hf.ErrNotFound), errors.Is(err, civitai.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, hf.ErrGated):
		return http.StatusForbidden
	}
	return http.StatusBadGateway
}

// ---------------------------------------------------------------- status and search

func (s *Server) status(w http.ResponseWriter, r *http.Request) {
	u, err := s.Worker.Space.Usage()
	if err != nil {
		fail(w, 500, err)
		return
	}
	pending, _ := s.Store.PendingBytes(r.Context())
	writeJSON(w, 200, map[string]any{
		"user": user(r), "space": u, "pending_bytes": pending, "budget_bytes": s.Cfg.BudgetBytes,
		"kinds": Kinds, "hf_token": s.HF.Token != "", "civitai_token": s.Civitai.Token != "",
	})
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := strings.TrimSpace(r.URL.Query().Get("q"))
	if q == "" || len(q) > 200 {
		fail(w, 400, fmt.Errorf("q is required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	switch src := r.URL.Query().Get("source"); src {
	case "hf-model", "hf-dataset":
		hits, err := s.HF.Search(ctx, strings.TrimPrefix(src, "hf-"), q, 40)
		if err != nil {
			fail(w, upstreamCode(err), err)
			return
		}
		writeJSON(w, 200, hits)
	case "civitai":
		items, err := s.Civitai.Search(ctx, q, 30)
		if err != nil {
			fail(w, upstreamCode(err), err)
			return
		}
		writeJSON(w, 200, items)
	default:
		fail(w, 400, fmt.Errorf("source must be hf-model, hf-dataset or civitai"))
	}
}

// ---------------------------------------------------------------- one repo / model

type hfFile struct {
	hf.File
	Weight bool `json:"weight"`
}

func (s *Server) resolveHF(ctx context.Context, repoType, repo, ref string) (*hf.Info, []hf.File, bool, error) {
	info, err := s.HF.Revision(ctx, repoType, repo, ref)
	if err != nil {
		return nil, nil, false, err
	}
	files, err := s.HF.Tree(ctx, repoType, repo, info.SHA)
	if err != nil {
		return nil, nil, false, err
	}
	moe := false
	if repoType == "model" {
		var cfg map[string]any
		if slices.ContainsFunc(files, func(f hf.File) bool { return f.Path == "config.json" }) {
			cfg, _ = s.HF.Config(ctx, repo, info.SHA)
		}
		moe = fit.LooksMoE(repo, info.Tags, cfg)
	}
	return info, files, moe, nil
}

func (s *Server) hfRepo(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	repoType, repo, ref := q.Get("type"), q.Get("repo"), q.Get("ref")
	if repoType == "" {
		repoType = "model"
	}
	if ref == "" {
		ref = "main"
	}
	if !hf.ValidRepo(repo) || !hf.ValidRevision(ref) {
		fail(w, 400, fmt.Errorf("repo must be owner/name"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	info, files, moe, err := s.resolveHF(ctx, repoType, repo, ref)
	if err != nil {
		fail(w, upstreamCode(err), err)
		return
	}
	out := make([]hfFile, len(files))
	for i, f := range files {
		out[i] = hfFile{f, isWeight(f.Path)}
	}
	writeJSON(w, 200, map[string]any{
		"info": info, "ref": ref, "files": out, "moe": moe,
		"suggested_kind": suggestKind(repoType, info.PipelineTag, info.Tags),
	})
}

func isWeight(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".safetensors", ".gguf", ".bin", ".pt", ".pth", ".ckpt", ".onnx", ".pte", ".npz", ".h5", ".msgpack", ".tflite":
		return true
	}
	return false
}

func suggestKind(repoType, pipeline string, tags []string) string {
	if repoType == "dataset" {
		return "dataset"
	}
	switch pipeline {
	case "text-generation", "image-text-to-text", "text2text-generation", "conversational", "any-to-any", "video-text-to-text":
		return "llm"
	case "text-to-image", "image-to-image", "text-to-video", "image-to-video", "unconditional-image-generation", "text-to-3d", "image-to-3d":
		return "image"
	case "automatic-speech-recognition", "text-to-speech", "text-to-audio", "audio-to-audio", "audio-classification", "voice-activity-detection":
		return "audio"
	case "feature-extraction", "sentence-similarity", "text-ranking":
		return "embed"
	case "image-classification", "object-detection", "image-segmentation", "zero-shot-image-classification",
		"depth-estimation", "image-feature-extraction", "mask-generation", "zero-shot-object-detection", "keypoint-detection":
		return "vision"
	}
	for _, t := range tags {
		switch t {
		case "diffusers", "lora", "stable-diffusion", "flux":
			return "image"
		case "gguf", "llama.cpp", "mlx":
			return "llm"
		case "sentence-transformers":
			return "embed"
		}
	}
	return "other"
}

func (s *Server) civitaiModel(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.URL.Query().Get("id"), 10, 64)
	if err != nil || id <= 0 {
		fail(w, 400, fmt.Errorf("id must be a Civitai model id"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	m, err := s.Civitai.Model(ctx, id)
	if err != nil {
		fail(w, upstreamCode(err), err)
		return
	}
	writeJSON(w, 200, m)
}

type fitReq struct {
	Repo  string           `json:"repo"`
	Kind  string           `json:"kind"`
	MoE   bool             `json:"moe"`
	Files map[string]int64 `json:"files"`
}

func (s *Server) fitCheck(w http.ResponseWriter, r *http.Request) {
	var req fitReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	writeJSON(w, 200, s.estimate(req.Kind, req.Files, req.MoE))
}

func (s *Server) estimate(kind string, files map[string]int64, moe bool) fit.Result {
	res := fit.Estimate(files, moe, s.Cfg.BudgetBytes)
	if kind == "dataset" {
		res.Verdict = fit.NA
	}
	return res
}

// ---------------------------------------------------------------- items

type createReq struct {
	Source   string   `json:"source"`    // hf | civitai
	RepoType string   `json:"repo_type"` // hf: model | dataset
	Repo     string   `json:"repo"`      // hf: owner/name; civitai: model id
	Ref      string   `json:"ref"`       // hf: branch, tag or commit
	Version  int64    `json:"version"`   // civitai: version id
	Paths    []string `json:"paths"`     // hf: file paths
	FileIDs  []int64  `json:"file_ids"`  // civitai: file ids
	Kind     string   `json:"kind"`
	Follow   bool     `json:"follow"`
	Override bool     `json:"override"` // queue even though it is over the memory budget
}

func (s *Server) createItem(w http.ResponseWriter, r *http.Request) {
	var req createReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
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
		it    *store.Item
		files []store.File
		err   error
	)
	// The file list and hashes come from upstream again here, never from the browser.
	switch req.Source {
	case "hf":
		it, files, err = s.planHF(ctx, req)
	case "civitai":
		it, files, err = s.planCivitai(ctx, req)
	default:
		err = fmt.Errorf("source must be hf or civitai")
	}
	if err != nil {
		code := 400
		if errors.Is(err, hf.ErrNotFound) || errors.Is(err, hf.ErrGated) || errors.Is(err, civitai.ErrNotFound) {
			code = upstreamCode(err)
		}
		fail(w, code, err)
		return
	}
	if len(files) == 0 {
		fail(w, 400, fmt.Errorf("pick at least one file"))
		return
	}
	// The same repo at the same revision is one item: change its files instead of adding another.
	if dup, err := s.Store.Existing(ctx, it.Source, it.Repo, it.Revision); err != nil {
		fail(w, 500, err)
		return
	} else if dup != 0 {
		writeJSON(w, http.StatusConflict, map[string]any{
			"error":       fmt.Sprintf("already in the list as item %d; edit its files instead", dup),
			"existing_id": dup,
		})
		return
	}
	fitJSON, code, err := s.checkPick(ctx, req.Kind, files, it.Meta, req.Override, 0)
	if err != nil {
		fail(w, code, err)
		return
	}
	it.Fit = fitJSON
	var total int64
	for _, f := range files {
		total += f.Size
	}

	it.Kind, it.Follow, it.RequestedBy = req.Kind, req.Follow, user(r)
	id, err := s.Store.Create(ctx, it, files)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.Log.Info("queued", "item", id, "source", it.Source, "repo", it.Repo, "rev", it.Revision, "files", len(files), "bytes", total, "by", it.RequestedBy)
	s.Worker.Wake()
	writeJSON(w, 201, map[string]any{"id": id})
}

// checkPick estimates memory and checks space for a pick; skip leaves one item's own pending
// bytes out (it is being edited). It returns the fit to store, or an HTTP code and the reason.
func (s *Server) checkPick(ctx context.Context, kind string, files []store.File, metaJSON json.RawMessage, override bool, skip int64) (json.RawMessage, int, error) {
	sizes := map[string]int64{}
	var total int64
	for _, f := range files {
		sizes[f.Path] = f.Size
		if f.Status != "done" {
			total += f.Size
		}
	}
	var meta struct {
		MoE bool `json:"moe"`
	}
	_ = json.Unmarshal(metaJSON, &meta)
	res := s.estimate(kind, sizes, meta.MoE)
	if res.Verdict == fit.TooBig && !override {
		return nil, http.StatusConflict, fmt.Errorf("needs about %s of memory, over the %s budget; tick \"download anyway\" to keep it as archive only",
			gib(res.EstimateBytes), gib(res.BudgetBytes))
	}
	fitJSON, _ := json.Marshal(res)
	pending, err := s.Store.PendingBytesExcept(ctx, skip)
	if err != nil {
		return nil, 500, err
	}
	u, err := s.Worker.Space.Usage()
	if err != nil {
		return nil, 500, err
	}
	if pending+total > u.Room {
		return nil, http.StatusInsufficientStorage, fmt.Errorf("%s picked plus %s already queued, but only %s left before the pool passes %.0f%%",
			gib(total), gib(pending), gib(u.Room), u.MaxFill*100)
	}
	return fitJSON, 0, nil
}

func (s *Server) planHF(ctx context.Context, req createReq) (*store.Item, []store.File, error) {
	if req.RepoType != "model" && req.RepoType != "dataset" {
		return nil, nil, fmt.Errorf("repo_type must be model or dataset")
	}
	if req.Ref == "" {
		req.Ref = "main"
	}
	if !hf.ValidRepo(req.Repo) || !hf.ValidRevision(req.Ref) {
		return nil, nil, fmt.Errorf("repo must be owner/name")
	}
	info, tree, moe, err := s.resolveHF(ctx, req.RepoType, req.Repo, req.Ref)
	if err != nil {
		return nil, nil, err
	}
	want := map[string]bool{}
	for _, p := range req.Paths {
		want[p] = true
	}
	var files []store.File
	for _, f := range tree {
		if !want[f.Path] {
			continue
		}
		if _, err := safepath.Rel(f.Path); err != nil {
			return nil, nil, err
		}
		files = append(files, store.File{Path: f.Path, URL: s.HF.ResolveURL(req.RepoType, req.Repo, info.SHA, f.Path),
			Size: f.Size, SHA256: f.SHA256, GitOID: f.GitOID})
		delete(want, f.Path)
	}
	if len(want) > 0 {
		return nil, nil, fmt.Errorf("not in %s@%s: %v", req.Repo, info.SHA[:12], keys(want))
	}
	owner, name, _ := strings.Cut(req.Repo, "/")
	kind := req.Kind
	if req.RepoType == "dataset" {
		kind = "dataset"
	}
	var repoBytes int64
	for _, f := range tree {
		repoBytes += f.Size
	}
	meta, _ := json.Marshal(map[string]any{
		"repo_files": len(tree), "repo_bytes": repoBytes,
		"moe": moe, "pipeline_tag": info.PipelineTag, "tags": info.Tags, "gated": info.Gated,
		"card": info.CardData, "page": fmt.Sprintf("%s/%s%s", s.HF.Endpoint, map[string]string{"dataset": "datasets/"}[req.RepoType], req.Repo),
	})
	return &store.Item{
		Source: "hf", RepoType: req.RepoType, Repo: req.Repo, Ref: req.Ref, Revision: info.SHA,
		Title: req.Repo, Kind: kind, Meta: meta,
		Dest: path.Join(kind, "hf", safepath.Segment(owner), safepath.Segment(name)+"@"+info.SHA[:12]),
	}, files, nil
}

func (s *Server) planCivitai(ctx context.Context, req createReq) (*store.Item, []store.File, error) {
	id, err := strconv.ParseInt(req.Repo, 10, 64)
	if err != nil || id <= 0 {
		return nil, nil, fmt.Errorf("repo must be a Civitai model id")
	}
	m, err := s.Civitai.Model(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	var v *civitai.Version
	for i := range m.Versions {
		if m.Versions[i].ID == req.Version {
			v = &m.Versions[i]
		}
	}
	if v == nil {
		return nil, nil, fmt.Errorf("model %d has no version %d", id, req.Version)
	}
	want := map[int64]bool{}
	for _, f := range req.FileIDs {
		want[f] = true
	}
	var files []store.File
	seen := map[string]bool{}
	for _, f := range v.Files {
		if !want[f.ID] {
			continue
		}
		sha := strings.ToLower(f.Hashes.SHA256)
		if len(sha) != 64 {
			return nil, nil, fmt.Errorf("%s: Civitai publishes no SHA-256 for it", f.Name)
		}
		if !strings.HasPrefix(f.DownloadURL, s.Civitai.Endpoint+"/") {
			return nil, nil, fmt.Errorf("%s: download URL is not on Civitai", f.Name)
		}
		name := safepath.Segment(f.Name)
		if seen[name] {
			name = fmt.Sprintf("%d-%s", f.ID, name)
		}
		seen[name] = true
		files = append(files, store.File{Path: name, URL: f.DownloadURL, Size: int64(f.SizeKB * 1024), SHA256: sha})
		delete(want, f.ID)
	}
	if len(want) > 0 {
		return nil, nil, fmt.Errorf("version %d has no file(s) %v", v.ID, keys(want))
	}
	// sizeKB is rounded; the real size comes from the response and the hash decides.
	for i := range files {
		files[i].Size, err = s.civitaiSize(ctx, files[i].URL, files[i].Size)
		if err != nil {
			return nil, nil, err
		}
	}
	meta, _ := json.Marshal(map[string]any{
		"type": m.Type, "base_model": v.BaseModel, "version_name": v.Name, "nsfw": m.NSFW, "tags": m.Tags,
		"creator": m.Creator, "page": fmt.Sprintf("%s/models/%d?modelVersionId=%d", s.Civitai.Endpoint, m.ID, v.ID),
	})
	return &store.Item{
		Source: "civitai", RepoType: "model", Repo: strconv.FormatInt(m.ID, 10), Ref: "latest",
		Revision: strconv.FormatInt(v.ID, 10), Title: m.Name + " / " + v.Name, Kind: req.Kind, Meta: meta,
		Dest: path.Join(req.Kind, "civitai", safepath.Segment(strings.ToLower(m.Type)),
			fmt.Sprintf("%d-%s", m.ID, safepath.Segment(m.Name)), fmt.Sprintf("v%d", v.ID)),
	}, files, nil
}

// civitaiSize asks for the exact length with a one-byte range request; Civitai's sizeKB is rounded.
func (s *Server) civitaiSize(ctx context.Context, u string, approx int64) (int64, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Range", "bytes=0-0")
	s.Civitai.Auth(req)
	res, err := s.Worker.HTTP.Do(req)
	if err != nil {
		return 0, err
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case http.StatusPartialContent:
		cr := res.Header.Get("Content-Range") // bytes 0-0/12345
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if n, err := strconv.ParseInt(cr[i+1:], 10, 64); err == nil && n > 0 {
				return n, nil
			}
		}
	case http.StatusOK:
		if res.ContentLength > 0 {
			return res.ContentLength, nil
		}
	case http.StatusUnauthorized, http.StatusForbidden:
		return 0, fmt.Errorf("civitai refused the download (%s): this one needs an API key or early access", res.Status)
	}
	return 0, fmt.Errorf("could not learn the exact size of %s (approx %d bytes, %s)", u, approx, res.Status)
}

func (s *Server) listItems(w http.ResponseWriter, r *http.Request) {
	items, err := s.Store.List(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	type liveItem struct {
		*store.Item
		InFlight  int64  `json:"in_flight"`
		Speed     int64  `json:"speed"`
		Summary   string `json:"summary"`
		DoneFiles int    `json:"done_files"`
	}
	out := make([]liveItem, 0, len(items))
	for _, it := range items {
		l := liveItem{Item: it}
		if it.Status == "running" {
			l.InFlight, l.Speed = s.Worker.Live(it.ID)
		}
		files, err := s.Store.Files(r.Context(), it.ID)
		if err != nil {
			fail(w, 500, err)
			return
		}
		paths := make([]string, len(files))
		for i, f := range files {
			paths[i] = f.Path
			if f.Status == "done" {
				l.DoneFiles++
			}
		}
		l.Summary = Summary(paths)
		out = append(out, l)
	}
	writeJSON(w, 200, out)
}

func (s *Server) getItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, err)
		return
	}
	it, err := s.Store.Get(r.Context(), id)
	if errors.Is(err, store.ErrNoItem) {
		fail(w, 404, err)
		return
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, it)
}

func (s *Server) itemAction(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, err)
		return
	}
	it, err := s.Store.Get(r.Context(), id)
	if errors.Is(err, store.ErrNoItem) {
		fail(w, 404, err)
		return
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	action := path.Base(r.URL.Path)
	ctx := r.Context()
	switch action {
	case "cancel":
		switch it.Status {
		case "running":
			s.Worker.Cancel(id)
		case "queued":
			err = s.Store.SetStatus(ctx, id, "cancelled", "")
		default:
			err = fmt.Errorf("item is %s", it.Status)
		}
	case "retry":
		if err = s.Store.Requeue(ctx, id); err == nil {
			s.Worker.Wake()
		}
	case "verify":
		var bad []string
		bad, err = s.Worker.Verify(ctx, id)
		if err == nil {
			writeJSON(w, 200, map[string]any{"bad": bad, "checked": it.FileCount})
			return
		}
	case "follow", "unfollow":
		err = s.Store.SetFollow(ctx, id, action == "follow")
	case "check":
		var latest string
		cctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		latest, err = s.Worker.Latest(cctx, it)
		cancel()
		if err == nil {
			err = s.Store.SetLatest(ctx, id, latest)
		}
	}
	if err != nil {
		fail(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, 200, map[string]string{"ok": action})
}

type editReq struct {
	Paths    []string `json:"paths"`
	Override bool     `json:"override"`
}

// editFiles changes which files of a Hugging Face item are fetched, at the item's pinned
// revision. A running item is stopped first and requeued; partial files of dropped picks go.
func (s *Server) editFiles(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, err)
		return
	}
	var req editReq
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20)).Decode(&req); err != nil {
		fail(w, 400, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	it, err := s.Store.Get(ctx, id)
	if errors.Is(err, store.ErrNoItem) {
		fail(w, 404, err)
		return
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	if it.Source != "hf" {
		fail(w, 400, fmt.Errorf("only Hugging Face items can change their files"))
		return
	}
	_, planned, err := s.planHF(ctx, createReq{RepoType: it.RepoType, Repo: it.Repo, Ref: it.Revision, Paths: req.Paths, Kind: it.Kind})
	if err != nil {
		fail(w, upstreamCode(err), err)
		return
	}
	if len(planned) == 0 {
		fail(w, 400, fmt.Errorf("pick at least one file, or cancel the item"))
		return
	}
	done := map[string]bool{}
	for _, f := range it.Files {
		if f.Status == "done" {
			done[f.Path] = true
		}
	}
	for i := range planned {
		if done[planned[i].Path] {
			planned[i].Status = "done"
			delete(done, planned[i].Path)
		}
	}
	if len(done) > 0 {
		fail(w, http.StatusConflict, fmt.Errorf("already downloaded, so they stay: %v", keys(done)))
		return
	}
	fitJSON, code, err := s.checkPick(ctx, it.Kind, planned, it.Meta, req.Override, id)
	if err != nil {
		fail(w, code, err)
		return
	}
	if err := s.Worker.Stop(ctx, id); err != nil {
		fail(w, 500, err)
		return
	}
	dropped, err := s.Store.ReplaceFiles(ctx, id, planned, fitJSON)
	if err != nil {
		fail(w, 500, err)
		return
	}
	s.Worker.DropPartials(it, dropped)
	s.Log.Info("edited", "item", id, "repo", it.Repo, "files", len(planned), "dropped", len(dropped), "by", user(r))
	s.Worker.Wake()
	writeJSON(w, 200, map[string]any{"id": id, "dropped": dropped})
}

// removeItem forgets a cancelled or failed item that has nothing finished on disk, and clears
// its partial files. Finished downloads are only ever removed by hand.
func (s *Server) removeItem(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		fail(w, 400, err)
		return
	}
	it, err := s.Store.Get(r.Context(), id)
	if errors.Is(err, store.ErrNoItem) {
		fail(w, 404, err)
		return
	}
	if err != nil {
		fail(w, 500, err)
		return
	}
	if it.Status != "cancelled" && it.Status != "failed" {
		fail(w, http.StatusConflict, fmt.Errorf("item is %s; cancel it first", it.Status))
		return
	}
	for _, f := range it.Files {
		if f.Status == "done" {
			fail(w, http.StatusConflict, fmt.Errorf("%s is already downloaded under %s; remove that directory by hand", f.Path, it.Dest))
			return
		}
	}
	if err := s.Worker.Forget(it); err != nil {
		fail(w, 500, err)
		return
	}
	if err := s.Store.Delete(r.Context(), id); err != nil {
		fail(w, 500, err)
		return
	}
	s.Log.Info("removed", "item", id, "repo", it.Repo, "by", user(r))
	writeJSON(w, 200, map[string]any{"removed": id})
}

func keys[K comparable](m map[K]bool) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func gib(n int64) string { return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30)) }
