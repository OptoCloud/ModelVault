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
	"strconv"
	"strings"
	"time"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/civitai"
	"github.com/OptoCloud/ModelVault/internal/config"
	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/hf"
	"github.com/OptoCloud/ModelVault/internal/store"
	"github.com/OptoCloud/ModelVault/internal/swarm"
)

var Kinds = []string{"llm", "image", "audio", "embed", "vision", "dataset", "other"}

type Server struct {
	Seeds   swarm.Seeds
	Cfg     *config.Config
	Store   *store.Store
	Worker  *fetch.Worker
	HF      *hf.Client
	Civitai *civitai.Client
	UI      fs.FS
	Log     *slog.Logger
	Version string // shown in status, so an open page notices an update
}

type ctxKey struct{}

func user(r *http.Request) string { s, _ := r.Context().Value(ctxKey{}).(string); return s }

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok\n")) })

	api := http.NewServeMux()
	api.HandleFunc("GET /api/status", s.status)
	if s.Cfg.Torrents {
		api.HandleFunc("POST /api/items/{id}/torrent", s.share)
		api.HandleFunc("POST /api/items/{id}/seed", s.share)
		api.HandleFunc("POST /api/seeds/{hash}/stop", func(w http.ResponseWriter, r *http.Request) {
			s.Seeds.Stop(r.PathValue("hash"))
			writeJSON(w, 200, s.Seeds.List())
		})
	}
	api.HandleFunc("GET /api/search", s.search)
	api.HandleFunc("GET /api/hf/repo", s.hfRepo)
	api.HandleFunc("GET /api/civitai/model", s.civitaiModel)
	api.HandleFunc("POST /api/fit", s.fitCheck)
	api.HandleFunc("GET /api/items", s.listItems)
	api.HandleFunc("POST /api/items", s.createItem)
	api.HandleFunc("GET /api/items/{id}", s.getItem)
	api.HandleFunc("POST /api/items/{id}/cancel", s.itemAction)
	for _, action := range []string{"pause", "resume", "high", "normal", "low", "up", "down"} {
		api.HandleFunc("POST /api/items/{id}/"+action, s.itemAction)
	}
	api.HandleFunc("GET /api/archive", s.archive)
	api.HandleFunc("GET /api/quarantine", s.quarantine)
	api.HandleFunc("POST /api/policy", s.policy)
	api.HandleFunc("POST /api/scan", s.startScan)
	api.HandleFunc("POST /api/items/{id}/retry", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/direct", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/verify", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/follow", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/unfollow", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/check", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/archive", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/unarchive", s.itemAction)
	api.HandleFunc("POST /api/items/{id}/files", s.editFiles)
	api.HandleFunc("POST /api/items/{id}/remove", s.removeItem)
	api.HandleFunc("POST /api/repos/{id}/model", s.setModel)
	api.HandleFunc("GET /api/targets", s.listTargets)
	api.HandleFunc("GET /api/library", s.library)
	api.HandleFunc("GET /api/tidy", s.getTidy)
	api.HandleFunc("POST /api/tidy", s.applyTidy)
	api.HandleFunc("POST /api/targets", s.saveTarget)
	api.HandleFunc("POST /api/targets/{id}/delete", s.deleteTarget)
	mux.Handle("/api/", s.auth(api))
	if s.Cfg.Mirror {
		mux.Handle("/mirror/", s.auth(http.StripPrefix("/mirror", s.mirror())))
	}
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
	running := map[string]int64{}
	picks, err := s.Store.RunningPicks(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	for _, p := range picks {
		running[p.Source] = p.ID
	}
	pending, _ := s.Store.PendingBytes(r.Context(), 0)
	targets, err := s.Store.Targets(r.Context())
	if err != nil {
		fail(w, 500, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"mirror": s.Cfg.Mirror, "witness_count": len(s.Cfg.Witnesses), "scan": s.Worker.ScanState(), "user": user(r), "space": u, "torrents": s.Cfg.Torrents, "seeds": s.Seeds.List(), "block_trace": s.Cfg.BlockTrace, "running": running, "pending_bytes": pending, "targets": targets,
		"kinds": Kinds, "hf_token": s.HF.Token != "", "civitai_token": s.Civitai.Token != "",
		"labs": catalog.Labs, "quantizers": catalog.Quantizers, "version": s.Version,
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

func keys[K comparable](m map[K]bool) []K {
	out := make([]K, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

func gib(n int64) string {
	if n < 1<<30 {
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
}
