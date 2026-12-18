// Package hf talks to the Hugging Face Hub HTTP API: search, pin a revision, list its files
// with the hashes the Hub publishes.
package hf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client
}

var repoID = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,95}/[A-Za-z0-9][A-Za-z0-9._-]{0,95}$`)
var revRe = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)

// ValidRepo reports whether id looks like owner/name.
func ValidRepo(id string) bool { return repoID.MatchString(id) && !strings.Contains(id, "..") }

func ValidRevision(r string) bool { return revRe.MatchString(r) && !strings.Contains(r, "..") }

// RepoType is "model" or "dataset".
func apiBase(repoType string) (string, error) {
	switch repoType {
	case "model":
		return "models", nil
	case "dataset":
		return "datasets", nil
	}
	return "", fmt.Errorf("unknown repo type %q", repoType)
}

type SearchHit struct {
	ID           string   `json:"id"`
	Downloads    int64    `json:"downloads"`
	Likes        int64    `json:"likes"`
	PipelineTag  string   `json:"pipeline_tag,omitempty"`
	Tags         []string `json:"tags,omitempty"`
	LastModified string   `json:"lastModified,omitempty"`
	Gated        any      `json:"gated,omitempty"`
}

func (c *Client) Search(ctx context.Context, repoType, q string, limit int) ([]SearchHit, error) {
	base, err := apiBase(repoType)
	if err != nil {
		return nil, err
	}
	v := url.Values{}
	v.Set("search", q)
	v.Set("limit", fmt.Sprint(limit))
	v.Set("sort", "downloads")
	v.Set("direction", "-1")
	// The list leaves lastModified out unless asked, and expand replaces the default fields.
	for _, f := range []string{"downloads", "likes", "pipeline_tag", "tags", "lastModified", "gated"} {
		v.Add("expand[]", f)
	}
	var hits []SearchHit
	_, err = c.getJSON(ctx, c.Endpoint+"/api/"+base+"?"+v.Encode(), &hits)
	return hits, err
}

// Info is the pinned state of one repo at one revision.
type Info struct {
	Description string          `json:"description,omitempty"`
	ID          string          `json:"id"`
	SHA         string          `json:"sha"`
	PipelineTag string          `json:"pipeline_tag,omitempty"`
	Tags        []string        `json:"tags,omitempty"`
	Gated       any             `json:"gated,omitempty"`
	Private     bool            `json:"private,omitempty"`
	CardData    json.RawMessage `json:"cardData,omitempty"`
	Safetensors *struct {
		Total int64 `json:"total"`
	} `json:"safetensors,omitempty"`
	GGUF *struct {
		Total        int64  `json:"total"`
		Architecture string `json:"architecture"`
	} `json:"gguf,omitempty"`
	LastModified string `json:"lastModified,omitempty"`
}

func (c *Client) Revision(ctx context.Context, repoType, repo, rev string) (*Info, error) {
	base, err := apiBase(repoType)
	if err != nil {
		return nil, err
	}
	if !ValidRepo(repo) || !ValidRevision(rev) {
		return nil, fmt.Errorf("bad repo or revision")
	}
	var info Info
	if _, err := c.getJSON(ctx, fmt.Sprintf("%s/api/%s/%s/revision/%s", c.Endpoint, base, repo, url.PathEscape(rev)), &info); err != nil {
		return nil, err
	}
	if len(info.SHA) != 40 {
		return nil, fmt.Errorf("hub returned no commit id for %s@%s", repo, rev)
	}
	return &info, nil
}

// File is one entry of a revision's tree. SHA256 is set for LFS/Xet files; small files carried
// in git only have GitOID, the git blob sha1.
type File struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	GitOID string `json:"git_oid,omitempty"`
}

type treeEntry struct {
	Type string `json:"type"`
	OID  string `json:"oid"`
	Size int64  `json:"size"`
	Path string `json:"path"`
	LFS  *struct {
		OID  string `json:"oid"`
		Size int64  `json:"size"`
	} `json:"lfs"`
}

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var hex40 = regexp.MustCompile(`^[0-9a-f]{40}$`)

// Tree lists every file at a pinned commit, following the Hub's pagination.
func (c *Client) Tree(ctx context.Context, repoType, repo, sha string) ([]File, error) {
	base, err := apiBase(repoType)
	if err != nil {
		return nil, err
	}
	if !hex40.MatchString(sha) {
		return nil, fmt.Errorf("tree needs a pinned commit, got %q", sha)
	}
	next := fmt.Sprintf("%s/api/%s/%s/tree/%s?recursive=true", c.Endpoint, base, repo, sha)
	var files []File
	for pages := 0; next != "" && pages < 200; pages++ {
		var entries []treeEntry
		h, err := c.getJSON(ctx, next, &entries)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			if e.Type != "file" {
				continue
			}
			f := File{Path: e.Path, Size: e.Size}
			if e.LFS != nil {
				// Git identifies the pointer here, never the bytes served by resolve.
				f.SHA256 = strings.ToLower(e.LFS.OID)
				if !hex64.MatchString(f.SHA256) {
					f.SHA256, err = c.linkedHash(ctx, c.ResolveURL(repoType, repo, sha, e.Path))
					if err != nil {
						return nil, fmt.Errorf("%s: %w", e.Path, err)
					}
				}
				f.Size = e.LFS.Size
			} else if hex40.MatchString(e.OID) {
				f.GitOID = e.OID
			} else {
				return nil, fmt.Errorf("%s: hub published no usable hash", e.Path)
			}
			files = append(files, f)
		}
		next = nextLink(h.Get("Link"), c.Endpoint)
	}
	return files, nil
}

func (c *Client) linkedHash(ctx context.Context, u string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, u, nil)
	if err != nil {
		return "", err
	}
	c.Auth(req)
	// The Hub publishes the digest on the redirect, before the CDN request.
	client := *c.HTTP
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return "", ErrGated
	}
	hash := strings.ToLower(res.Header.Get("X-Linked-Etag"))
	if len(hash) == 66 && hash[0] == '"' && hash[65] == '"' {
		hash = hash[1:65]
	}
	if (res.StatusCode == 200 || res.StatusCode == 302 || res.StatusCode == 307 || res.StatusCode == 301 || res.StatusCode == 308) && hex64.MatchString(hash) {
		return hash, nil
	}
	return "", fmt.Errorf("hub published no usable LFS hash (%s)", res.Status)
}

// ResolveURL is where a file's bytes are served for a pinned commit.
func (c *Client) ResolveURL(repoType, repo, sha, path string) string {
	prefix := ""
	if repoType == "dataset" {
		prefix = "/datasets"
	}
	segs := strings.Split(path, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return fmt.Sprintf("%s%s/%s/resolve/%s/%s", c.Endpoint, prefix, repo, sha, strings.Join(segs, "/"))
}

// Config fetches config.json at a commit, if the repo has one (used to spot MoE models).
func (c *Client) Config(ctx context.Context, repo, sha string) (map[string]any, error) {
	var m map[string]any
	_, err := c.getJSON(ctx, c.ResolveURL("model", repo, sha, "config.json"), &m)
	return m, err
}

var ErrNotFound = errors.New("not found upstream")
var ErrGated = errors.New("gated or private: accept the terms on Hugging Face with the token's account")

func (c *Client) getJSON(ctx context.Context, u string, out any) (http.Header, error) {
	if !strings.HasPrefix(u, c.Endpoint+"/") {
		return nil, fmt.Errorf("refusing to call %s", u)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	c.Auth(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotFound:
		return nil, ErrNotFound
	case res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden:
		return nil, ErrGated
	case res.StatusCode != http.StatusOK:
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return nil, fmt.Errorf("hub: %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	return res.Header, json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}

// Auth adds the token only for the Hub itself; redirects to a CDN carry their own signature.
func (c *Client) Auth(req *http.Request) {
	if c.Token != "" && strings.HasPrefix(req.URL.String(), c.Endpoint+"/") {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}

var linkNext = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

func nextLink(h, endpoint string) string {
	m := linkNext.FindStringSubmatch(h)
	if m == nil || !strings.HasPrefix(m[1], endpoint+"/") {
		return ""
	}
	return m[1]
}
