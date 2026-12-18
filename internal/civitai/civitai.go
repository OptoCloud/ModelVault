// Package civitai talks to Civitai's public REST API (v1): search models, list a model's
// versions and their files with the SHA-256 Civitai publishes.
package civitai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

type Client struct {
	Endpoint string
	Token    string
	HTTP     *http.Client
}

type Model struct {
	Description string    `json:"description,omitempty"`
	ID          int64     `json:"id"`
	Name        string    `json:"name"`
	Type        string    `json:"type"`
	NSFW        bool      `json:"nsfw"`
	Tags        []string  `json:"tags,omitempty"`
	Creator     *Creator  `json:"creator,omitempty"`
	Stats       *Stats    `json:"stats,omitempty"`
	Versions    []Version `json:"modelVersions"`
	Mode        string    `json:"mode,omitempty"` // "Archived" / "TakenDown": files gone
}

type Creator struct {
	Username string `json:"username"`
}

type Stats struct {
	DownloadCount int64 `json:"downloadCount"`
}

type Version struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	BaseModel   string `json:"baseModel"`
	PublishedAt string `json:"publishedAt"`
	Files       []File `json:"files"`
}

type File struct {
	ID          int64   `json:"id"`
	Name        string  `json:"name"`
	SizeKB      float64 `json:"sizeKB"`
	Type        string  `json:"type"`
	Primary     bool    `json:"primary"`
	DownloadURL string  `json:"downloadUrl"`
	Hashes      struct {
		SHA256 string `json:"SHA256"`
	} `json:"hashes"`
	Metadata struct {
		Format string `json:"format"`
		Size   string `json:"size"`
		FP     string `json:"fp"`
	} `json:"metadata"`
}

func (c *Client) Search(ctx context.Context, q string, limit int) ([]Model, error) {
	v := url.Values{}
	v.Set("query", q)
	v.Set("limit", fmt.Sprint(limit))
	v.Set("nsfw", "true") // what is archived is the user's call, not the filter's
	var out struct {
		Items []Model `json:"items"`
	}
	err := c.getJSON(ctx, c.Endpoint+"/api/v1/models?"+v.Encode(), &out)
	return out.Items, err
}

func (c *Client) Model(ctx context.Context, id int64) (*Model, error) {
	var m Model
	if err := c.getJSON(ctx, fmt.Sprintf("%s/api/v1/models/%d", c.Endpoint, id), &m); err != nil {
		return nil, err
	}
	return &m, nil
}

var ErrNotFound = errors.New("not found on Civitai")

func (c *Client) getJSON(ctx context.Context, u string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	c.Auth(req)
	res, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusNotFound {
		return ErrNotFound
	}
	if res.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(res.Body, 512))
		return fmt.Errorf("civitai: %s: %s", res.Status, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(io.LimitReader(res.Body, 64<<20)).Decode(out)
}

// Auth adds the API key for civitai.com only; the download redirects to a signed storage URL.
func (c *Client) Auth(req *http.Request) {
	if c.Token != "" && strings.HasPrefix(req.URL.String(), c.Endpoint+"/") {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
}

// Kind maps a Civitai model type to an archive kind. Everything Civitai hosts is image or
// video generation adjacent.
func Kind(string) string { return "image" }
