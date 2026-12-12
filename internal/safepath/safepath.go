// Package safepath turns upstream names (repo ids, file paths, slugs) into paths that cannot
// leave the archive root. Every name that reaches the filesystem goes through here.
package safepath

import (
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._@+=-]+`)

// Segment makes one path component from arbitrary text.
func Segment(s string) string {
	s = unsafeChars.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-.")
	if len(s) > 120 {
		s = s[:120]
	}
	if s == "" {
		s = "_"
	}
	return s
}

// Rel validates a slash-separated relative path from upstream (a file inside a repo) and
// returns it in OS form. Absolute paths, "..", and empty components are refused.
func Rel(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || strings.Contains(p, `\`) {
		return "", fmt.Errorf("bad path %q", p)
	}
	clean := path.Clean(p)
	if clean != p || path.IsAbs(clean) || clean == "." || strings.HasPrefix(clean, "../") || clean == ".." {
		return "", fmt.Errorf("bad path %q", p)
	}
	for _, seg := range strings.Split(clean, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".partial") {
			return "", fmt.Errorf("bad path %q", p)
		}
	}
	local := filepath.FromSlash(clean)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("bad path %q", p)
	}
	return local, nil
}

// Under joins root and a validated relative path and checks the result is still inside root.
func Under(root, rel string) (string, error) {
	full := filepath.Join(root, rel)
	r, err := filepath.Rel(root, full)
	if err != nil || !filepath.IsLocal(r) {
		return "", fmt.Errorf("%q escapes %q", rel, root)
	}
	return full, nil
}
