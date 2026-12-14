package catalog

import (
	"regexp"
	"slices"
	"strings"
)

// Lineage is what grouping needs to know about one repo in the library.
type Lineage struct {
	Repo      string // owner/name
	Parent    string // the model it derives from (the catalog's model name); "" or Repo for an original
	OwnerRole string // lab | quantizer | community
	Relation  string // original | quantized | finetune | merge | adapter | derivative
	GGUF      bool   // its picked weights are GGUF
}

// Group places a repo among one model's repos: originals first, then quants that run them,
// then derivatives (heretic, abliterated, ...) each followed by its own quants.
type Group struct {
	Key   string `json:"key"`  // gemma-4-31b
	Name  string `json:"name"` // Gemma 4 31B
	Tier  int    `json:"tier"` // 0 original, 1 quant of an original, 2 derivative or its quant
	Order string `json:"order"`
}

var (
	variantToken = regexp.MustCompile(`(?i)^(it|instruct|chat|base|qat|unquantized|fp8|fp16|bf16|fp4|nvfp4|mxfp4|int4|int8|gguf|awq|gptq|mlx|exl2|exl3|i1|hf)$`)
	derivedToken = regexp.MustCompile(`(?i)^(heretic|abliterated|uncensored|abliterate|ara|distill|merge|rp|roleplay|ultra)$`)
	quantToken   = regexp.MustCompile(`(?i)^(i?q\d+(_[a-z0-9]+)*|q\d+k[ms]?|t\d+|v\d+)$`)
	sizeLike     = regexp.MustCompile(`(?i)^(\d+(\.\d+)?|e\d+)[bmk]$|^a\d+(\.\d+)?b$`)
)

// ModelKey reduces a repo or model name to the model it is a form of: the instruct, QAT,
// FP8, unquantized and GGUF forms of one lab model and size share a key, and a derivative's
// name is cut where its marker starts (gpt-oss-20b-heretic-ara-v4 is gpt-oss-20b).
// Returns the key and the kept tokens in their original case, for display.
func ModelKey(name string) (string, []string) {
	if _, n, ok := strings.Cut(name, "/"); ok {
		name = n
	}
	// bartowski names a quant repo owner_name: allenai_Olmo-3.1-32B-Think-GGUF
	if pre, rest, ok := strings.Cut(name, "_"); ok && !strings.Contains(pre, "-") && rest != "" {
		name = rest
	}
	var kept []string
	for _, t := range strings.Split(name, "-") {
		if derivedToken.MatchString(t) {
			break
		}
		if t == "" || variantToken.MatchString(t) || quantToken.MatchString(t) {
			continue
		}
		kept = append(kept, t)
	}
	return strings.ToLower(strings.Join(kept, "-")), kept
}

// DisplayName turns kept tokens into "Gemma 4 31B", "Qwen4 35B-A3B", "Olmo 3.1 32B Think".
func DisplayName(kept []string) string {
	var out []string
	for i, t := range kept {
		switch {
		case sizeLike.MatchString(t):
			t = strings.ToUpper(t[:len(t)-1]) + "B"
			if strings.HasPrefix(t, "A") && i > 0 && len(out) > 0 && sizeLike.MatchString(kept[i-1]) {
				out[len(out)-1] += "-" + t // 35B-A3B
				continue
			}
		case i > 0 && !startsDigit(t) && !startsDigit(kept[i-1]) && !sizeLike.MatchString(kept[i-1]):
			out[len(out)-1] += "-" + t // gpt-oss stays one word
			continue
		}
		out = append(out, t)
	}
	if len(out) > 0 && out[0] != "" && strings.ToLower(out[0]) == out[0] && !strings.Contains(out[0], "-") {
		out[0] = strings.ToUpper(out[0][:1]) + out[0][1:]
	}
	return strings.Join(out, " ")
}

func startsDigit(s string) bool { return s != "" && s[0] >= '0' && s[0] <= '9' }

func isDerived(l Lineage) bool {
	if l.Relation == "derivative" || l.Relation == "merge" {
		return true
	}
	_, n, _ := strings.Cut(l.Repo, "/")
	for _, t := range strings.Split(n, "-") {
		if derivedToken.MatchString(t) {
			return true
		}
	}
	return false
}

// baseLike is a repo that is a form of the model itself: a lab's or an original's own
// weights, not a quantizer's copy and not a derivative.
func baseLike(l Lineage) bool {
	if isDerived(l) || l.GGUF || l.Relation == "quantized" && l.OwnerRole != "lab" {
		return false
	}
	return l.OwnerRole == "lab" || l.Relation == "original" || l.Parent == "" || strings.EqualFold(l.Parent, l.Repo)
}

// Groups places every repo. A repo joins the first model key along its lineage (itself,
// its parent, its grandparent, ...) that some base-like repo in the library has, so the
// header is always a model you hold; a lineage that reaches none is grouped under its own
// top model's key.
func Groups(items []Lineage) map[string]Group {
	by := map[string]Lineage{}
	for _, l := range items {
		by[strings.ToLower(l.Repo)] = l
	}
	names := map[string][]string{} // key -> display tokens of a base-like repo
	for _, l := range items {
		if baseLike(l) {
			k, kept := ModelKey(l.Repo)
			if _, ok := names[k]; !ok {
				names[k] = kept
			}
		}
	}
	out := map[string]Group{}
	for _, l := range items {
		// the chain upward, through repos in the library and one step past them
		chain := []string{l.Repo}
		for cur := l; len(chain) < 8; {
			p := cur.Parent
			if p == "" || strings.EqualFold(p, cur.Repo) || slices.ContainsFunc(chain, func(c string) bool { return strings.EqualFold(c, p) }) {
				break
			}
			chain = append(chain, p)
			next, ok := by[strings.ToLower(p)]
			if !ok {
				break
			}
			cur = next
		}
		key, kept, at := "", []string(nil), -1
		for i, c := range chain {
			if k, _ := ModelKey(c); names[k] != nil {
				key, kept, at = k, names[k], i
				break
			}
		}
		if at < 0 {
			at = len(chain) - 1
			key, kept = ModelKey(chain[at])
		}
		// a derivative on the way up makes this a derivative (or a quant of one); its
		// topmost derivative ancestor is what its own quants sort under
		root, depth := "", 0
		for i := len(chain) - 1; i >= 0; i-- {
			if d, ok := by[strings.ToLower(chain[i])]; ok && isDerived(d) || !ok && derivedName.MatchString(chain[i]) {
				if root == "" {
					root, depth = strings.ToLower(chain[i]), i
				}
			}
		}
		tier := 1
		switch {
		case root != "":
			tier = 2
		case baseLike(l):
			tier = 0
		}
		order := []string{string(rune('0' + tier)), root}
		if root != "" {
			order = append(order, string(rune('0'+min(depth, 9)))) // the derivative before its quants
		}
		order = append(order, strings.ToLower(l.Repo))
		out[strings.ToLower(l.Repo)] = Group{Key: key, Name: DisplayName(kept), Tier: tier, Order: strings.Join(order, "|")}
	}
	return out
}
