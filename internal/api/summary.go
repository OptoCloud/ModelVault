package api

import (
	"path"
	"regexp"
	"slices"
	"strings"
)

// Helper files that ride along with a model but are not a size of it: vision projectors,
// speculative-decoding draft heads, importance matrices, memory modules.
var auxDir = regexp.MustCompile(`(?i)(^|/)(mtp|engram|eagle[^/]*)/`)
var auxName = regexp.MustCompile(`(?i)^(mtp[-_.]|eagle|dflash)|imatrix|mmproj`)

// AuxLabel names the add-on a path belongs to, or "" if it is part of the model itself.
func AuxLabel(p string) string {
	if m := auxDir.FindStringSubmatch(p); m != nil {
		return strings.ToLower(m[2]) + "/"
	}
	base := path.Base(p)
	if !auxName.MatchString(base) {
		return ""
	}
	l := strings.ToLower(base)
	for _, k := range []string{"mmproj", "mtp", "eagle", "dflash", "imatrix"} {
		if strings.Contains(l, k) {
			return k
		}
	}
	return "aux"
}

var quantRe = regexp.MustCompile(`(?i)(?:^|[-_.])((?:I?Q\d+_[A-Z0-9_]+|I?Q\d+|F16|BF16|F32|MXFP4|UD-[A-Z0-9_]+))(?:[-_.]|$)`)

// Summary says in a few words what a pick holds: "UD-Q4_K_XL + mmproj + engram/",
// "safetensors + original/".
func Summary(paths []string) string {
	var parts []string
	add := func(s string) {
		if !slices.Contains(parts, s) {
			parts = append(parts, s)
		}
	}
	var aux []string
	for _, p := range paths {
		if a := AuxLabel(p); a != "" && (isWeight(p) || strings.Contains(path.Base(p), ".gguf")) {
			if !slices.Contains(aux, a) {
				aux = append(aux, a)
			}
			continue
		}
		if !isWeight(p) || AuxLabel(p) != "" {
			continue
		}
		ext := strings.ToLower(path.Ext(p))
		if ext == ".gguf" {
			if m := quantRe.FindStringSubmatch(path.Base(p)); m != nil {
				add(strings.ToUpper(m[1]))
			} else {
				add("gguf")
			}
			continue
		}
		if dir, _, ok := strings.Cut(p, "/"); ok && (dir == "original" || dir == "metal") {
			add(dir + "/")
			continue
		}
		add(strings.TrimPrefix(ext, "."))
	}
	parts = append(parts, aux...)
	if len(parts) == 0 {
		return "configs only"
	}
	return strings.Join(parts, " + ")
}
