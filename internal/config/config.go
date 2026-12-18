// Package config reads ModelVault's settings from the environment. There is no config file:
// the host's deploy tooling owns the values, and secrets arrive as files.
package config

import (
	"fmt"
	"net/netip"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Torrents, BlockTrace bool
	Witnesses            []string
	Mirror               bool
	Addr                 string
	Root                 string // archive root; every item lives below it
	DB                   string
	HFToken              string
	CivitaiToken         string
	HFEndpoint           string
	CivitaiAPI           string
	PoolBytes            int64   // usable size of the pool under Root; 0 = use the filesystem's own size
	MaxFill              float64 // refuse a download that would take the pool past this fraction
	TrustedProxies       []netip.Prefix
	UserHeader           string
	NoAuth               bool // development only: every request is user "dev"
}

func Load() (*Config, error) {
	c := &Config{
		Torrents:   os.Getenv("MODELVAULT_TORRENTS") == "1",
		BlockTrace: os.Getenv("MODELVAULT_BLOCK_TRACE") == "1",
		Witnesses:  strings.Fields(strings.ToLower(os.Getenv("MODELVAULT_WITNESSES"))),
		Mirror:     os.Getenv("MODELVAULT_MIRROR") == "1",
		Addr:       env("MODELVAULT_ADDR", ":8080"),
		Root:       env("MODELVAULT_ROOT", "/srv/ai"),
		DB:         env("MODELVAULT_DB", "/var/lib/modelvault/modelvault.db"),
		HFEndpoint: strings.TrimRight(env("MODELVAULT_HF_ENDPOINT", "https://huggingface.co"), "/"),
		CivitaiAPI: strings.TrimRight(env("MODELVAULT_CIVITAI_ENDPOINT", "https://civitai.com"), "/"),
		UserHeader: env("MODELVAULT_USER_HEADER", "X-authentik-username"),
		NoAuth:     env("MODELVAULT_INSECURE_NO_AUTH", "") == "1",
	}
	var err error
	if c.HFToken, err = secret("MODELVAULT_HF_TOKEN_FILE"); err != nil {
		return nil, err
	}
	if c.CivitaiToken, err = secret("MODELVAULT_CIVITAI_TOKEN_FILE"); err != nil {
		return nil, err
	}
	if c.PoolBytes, err = strconv.ParseInt(env("MODELVAULT_POOL_BYTES", "0"), 10, 64); err != nil {
		return nil, fmt.Errorf("MODELVAULT_POOL_BYTES: %w", err)
	}
	if c.MaxFill, err = strconv.ParseFloat(env("MODELVAULT_MAX_FILL", "0.70"), 64); err != nil || c.MaxFill <= 0 || c.MaxFill > 1 {
		return nil, fmt.Errorf("MODELVAULT_MAX_FILL must be a fraction in (0, 1]")
	}
	for _, s := range strings.Fields(strings.ReplaceAll(env("MODELVAULT_TRUSTED_PROXIES", ""), ",", " ")) {
		p, err := netip.ParsePrefix(s)
		if err != nil {
			a, aerr := netip.ParseAddr(s)
			if aerr != nil {
				return nil, fmt.Errorf("MODELVAULT_TRUSTED_PROXIES: %q: %w", s, err)
			}
			p = netip.PrefixFrom(a, a.BitLen())
		}
		c.TrustedProxies = append(c.TrustedProxies, p)
	}
	if !c.NoAuth && len(c.TrustedProxies) == 0 {
		return nil, fmt.Errorf("MODELVAULT_TRUSTED_PROXIES is empty: no request could ever authenticate")
	}
	return c, nil
}

func env(k, def string) string {
	if v, ok := os.LookupEnv(k); ok && v != "" {
		return v
	}
	return def
}

// secret reads a token from the file an env var names; an unset var means no token.
func secret(k string) (string, error) {
	p := os.Getenv(k)
	if p == "" {
		return "", nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", fmt.Errorf("%s: %w", k, err)
	}
	return strings.TrimSpace(string(b)), nil
}
