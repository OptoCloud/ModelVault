package api

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"regexp"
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
)

// card is the part of a model card the catalog reads.
type card struct {
	BaseModel    any    `json:"base_model"`
	BaseRelation string `json:"base_model_relation"`
}

func baseModels(raw json.RawMessage) ([]string, string) {
	var c card
	if len(raw) == 0 || json.Unmarshal(raw, &c) != nil {
		return nil, ""
	}
	switch v := c.BaseModel.(type) {
	case string:
		return []string{v}, c.BaseRelation
	case []any:
		var out []string
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out, c.BaseRelation
	}
	return nil, c.BaseRelation
}

// hfRevision is one Hub revision read fresh from upstream, with the catalog's guesses.
type hfRevision struct {
	info  *hf.Info
	files []hf.File
	in    store.RevisionInput
}

// resolveHF pins ref to a commit and describes it for the catalog. The file list and hashes
// always come from upstream, never from the browser.
func (s *Server) resolveHF(ctx context.Context, repoType, repo, ref string) (*hfRevision, error) {
	if repoType != "model" && repoType != "dataset" {
		return nil, fmt.Errorf("repo_type must be model or dataset")
	}
	if !hf.ValidRepo(repo) || !hf.ValidRevision(ref) {
		return nil, fmt.Errorf("repo must be owner/name")
	}
	info, err := s.HF.Revision(ctx, repoType, repo, ref)
	if err != nil {
		return nil, err
	}
	files, err := s.HF.Tree(ctx, repoType, repo, info.SHA)
	if err != nil {
		return nil, err
	}
	owner, _, _ := strings.Cut(repo, "/")
	var card struct{ Description, Summary string }
	_ = json.Unmarshal(info.CardData, &card)
	in := store.RevisionInput{
		Description: cmp.Or(info.Description, card.Description, card.Summary),
		Source:      "hf", ExtID: repo, Owner: owner, Title: repo, RepoType: repoType,
		Gated: info.Private || info.Gated != nil && info.Gated != false, Tags: info.Tags, Ref: info.SHA,
		Page: fmt.Sprintf("%s/%s%s", s.HF.Endpoint, map[string]string{"dataset": "datasets/"}[repoType], repo),
	}
	for _, f := range files {
		in.Files = append(in.Files, store.RevFile{Path: f.Path, Size: f.Size, SHA256: f.SHA256, GitOID: f.GitOID,
			URL: s.HF.ResolveURL(repoType, repo, info.SHA, f.Path)})
	}
	if repoType == "model" {
		bases, rel := baseModels(info.CardData)
		g := catalog.GuessModel(repo, bases, rel, info.Tags)
		var cfg map[string]any
		if slices.ContainsFunc(files, func(f hf.File) bool { return f.Path == "config.json" }) {
			cfg, _ = s.HF.Config(ctx, repo, info.SHA)
		}
		g.MoE = g.MoE || fit.LooksMoE(repo, info.Tags, cfg)
		switch {
		case info.GGUF != nil && info.GGUF.Total > 0:
			g.ParamsTotal, g.Architecture = info.GGUF.Total, info.GGUF.Architecture
		case info.Safetensors != nil && info.Safetensors.Total > 0:
			g.ParamsTotal = info.Safetensors.Total
		}
		if mt, ok := cfg["model_type"].(string); ok && g.Architecture == "" {
			g.Architecture = mt
		}
		in.Guess = g
		in.RepoQuant = catalog.RepoQuant(repo)
	}
	return &hfRevision{info: info, files: files, in: in}, nil
}

// activeShare is the part of a mixture of experts used per token, 0 when unknown.
func activeShare(total, active int64) float64 {
	if total <= 0 || active <= 0 || active >= total {
		return 0
	}
	return float64(active) / float64(total)
}

type hfFile struct {
	hf.File
	Weight  bool   `json:"weight"`
	AuxKind string `json:"aux_kind,omitempty"`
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
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	rv, err := s.resolveHF(ctx, repoType, repo, ref)
	if err != nil {
		fail(w, upstreamCode(err), err)
		return
	}
	out := make([]hfFile, len(rv.files))
	for i, f := range rv.files {
		out[i] = hfFile{f, catalog.IsWeight(f.Path), catalog.AuxKind(f.Path)}
	}
	g := rv.in.Guess
	writeJSON(w, 200, map[string]any{
		"description": rv.in.Description, "info": rv.info, "ref": ref, "files": out, "moe": g.MoE,
		"active": activeShare(g.ParamsTotal, g.ParamsActive),
		"guess": map[string]any{"architecture": g.Architecture, "model": g.ModelName, "family": g.Family, "relation": g.Relation,
			"params_total": g.ParamsTotal, "params_active": g.ParamsActive, "license": g.License},
		"suggested_kind": suggestKind(repoType, rv.info.PipelineTag, rv.info.Tags),
	})
}

// civitaiRevision describes one Civitai model version for the catalog. Sizes of the picked
// files are exact (asked upstream); the rest are Civitai's rounded sizeKB.
func (s *Server) civitaiRevision(ctx context.Context, repo string, version int64, picked map[int64]bool) (store.RevisionInput, map[int64]string, error) {
	var in store.RevisionInput
	id, err := strconv.ParseInt(repo, 10, 64)
	if err != nil || id <= 0 {
		return in, nil, fmt.Errorf("repo must be a Civitai model id")
	}
	m, err := s.Civitai.Model(ctx, id)
	if err != nil {
		return in, nil, err
	}
	var v *civitai.Version
	for i := range m.Versions {
		if m.Versions[i].ID == version {
			v = &m.Versions[i]
		}
	}
	if v == nil {
		return in, nil, fmt.Errorf("model %d has no version %d", id, version)
	}
	owner := "civitai"
	if m.Creator != nil && m.Creator.Username != "" {
		owner = m.Creator.Username
	}
	in = store.RevisionInput{
		Description: html.UnescapeString(regexp.MustCompile("<[^>]*>").ReplaceAllString(m.Description, " ")),
		Source:      "civitai", ExtID: strconv.FormatInt(m.ID, 10), Owner: owner, Title: m.Name, RepoType: "model",
		Tags: m.Tags, Ref: strconv.FormatInt(v.ID, 10), Label: v.Name,
		Page:  fmt.Sprintf("%s/models/%d?modelVersionId=%d", s.Civitai.Endpoint, m.ID, v.ID),
		Guess: catalog.Guess{ModelOrg: owner, ModelName: owner + "/" + m.Name, Family: v.BaseModel, Relation: "original"},
	}
	names := map[int64]string{}
	seen := map[string]bool{}
	for _, f := range v.Files {
		sha := strings.ToLower(f.Hashes.SHA256)
		if len(sha) != 64 {
			if picked[f.ID] {
				return in, nil, fmt.Errorf("%s: Civitai publishes no SHA-256 for it", f.Name)
			}
			continue
		}
		if !strings.HasPrefix(f.DownloadURL, s.Civitai.Endpoint+"/") {
			if picked[f.ID] {
				return in, nil, fmt.Errorf("%s: download URL is not on Civitai", f.Name)
			}
			continue
		}
		name := safepath.Segment(f.Name)
		if seen[name] {
			name = fmt.Sprintf("%d-%s", f.ID, name)
		}
		seen[name] = true
		names[f.ID] = name
		size := int64(f.SizeKB * 1024)
		if picked[f.ID] {
			if size, err = s.civitaiSize(ctx, f.DownloadURL, size); err != nil {
				return in, nil, err
			}
		}
		in.Files = append(in.Files, store.RevFile{Path: name, Size: size, SHA256: sha, URL: f.DownloadURL})
	}
	return in, names, nil
}

// DescribeLegacy describes a 0.3 item's revision fresh from upstream, for migrate.
func (s *Server) DescribeLegacy(ctx context.Context, it store.LegacyItem) (store.RevisionInput, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	switch it.Source {
	case "hf":
		rv, err := s.resolveHF(ctx, it.RepoType, it.Repo, it.Revision)
		if err != nil {
			return store.RevisionInput{}, err
		}
		return rv.in, nil
	case "civitai":
		v, err := strconv.ParseInt(it.Revision, 10, 64)
		if err != nil {
			return store.RevisionInput{}, err
		}
		in, _, err := s.civitaiRevision(ctx, it.Repo, v, nil)
		return in, err
	}
	return store.RevisionInput{}, fmt.Errorf("unknown source %q", it.Source)
}
