// Package catalog works out what the files of a repo are: which model and family, which
// quantization, which files are add-ons rather than sizes, which are extra copies. These are
// guesses from names, model cards and Hub metadata; the user can correct the model side.
package catalog

import (
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Uploaders whose files are the model itself, and well-known converters of models.
var (
	Labs = []string{"Qwen", "meta-llama", "google", "mistralai", "microsoft", "openai", "deepseek-ai", "allenai",
		"nvidia", "moonshotai", "zai-org", "ibm-granite", "HuggingFaceTB", "black-forest-labs", "stabilityai",
		"Lightricks", "tencent", "baidu", "MiniMaxAI", "CohereLabs", "apple", "sentence-transformers", "BAAI",
		"openbmb", "ByteDance-Seed", "Wan-AI", "xai-org", "LiquidAI", "inclusionAI", "stepfun-ai"}
	Quantizers = []string{"unsloth", "bartowski", "ggml-org", "lmstudio-community", "mradermacher"}
)

func Role(owner string) string {
	switch {
	case slices.ContainsFunc(Labs, func(l string) bool { return strings.EqualFold(l, owner) }):
		return "lab"
	case slices.ContainsFunc(Quantizers, func(q string) bool { return strings.EqualFold(q, owner) }):
		return "quantizer"
	}
	return "community"
}

// AuxKinds are files that ride along with a model but are not a size of it.
var AuxKinds = map[string]string{
	"mmproj":  "Vision adapter: lets the model see images",
	"mtp":     "Draft head for faster generation (multi-token prediction)",
	"dflash":  "Draft head for faster generation (DFlash)",
	"eagle":   "Draft head for faster generation (EAGLE)",
	"imatrix": "Importance matrix, only for making your own quants",
	"engram":  "Engram table at another precision; a GGUF quant already carries its own",
}

var (
	auxDir  = regexp.MustCompile(`(?i)(^|/)(mtp|engram|eagle[^/]*)/`)
	auxName = regexp.MustCompile(`(?i)^(mtp[-_.]|eagle|dflash)|imatrix|mmproj`)
)

// AuxKind names the add-on a path belongs to, or "" if it is part of the model itself.
// A draft head's own name wins over its folder: MTP/dflash-x.gguf is a DFlash head.
func AuxKind(p string) string {
	base := strings.ToLower(path.Base(p))
	for _, k := range []string{"mmproj", "dflash", "eagle", "imatrix"} {
		if strings.Contains(base, k) && auxName.MatchString(path.Base(p)) {
			return k
		}
	}
	if strings.HasPrefix(base, "mtp") {
		return "mtp"
	}
	if m := auxDir.FindStringSubmatch(p); m != nil {
		d := strings.ToLower(m[2])
		if strings.HasPrefix(d, "eagle") {
			return "eagle"
		}
		return d
	}
	return ""
}

var quantRe = regexp.MustCompile(`(?i)(?:^|[-_.])((?:I?Q\d+_[A-Z0-9_]+|I?Q\d+|F16|BF16|F32|MXFP4|NVFP4|FP8|UD-[A-Z0-9_]+))(?:[-_.]|$)`)

// Quant reads the quantization from a file name: x-Q4_K_M-00001-of-00002.gguf is Q4_K_M.
func Quant(p string) string {
	if m := quantRe.FindStringSubmatch(path.Base(p)); m != nil {
		return strings.ToUpper(m[1])
	}
	return ""
}

// RepoQuant reads a whole-repo format from its name: Qwen4-35B-A3B-FP8 is FP8.
func RepoQuant(name string) string {
	for _, q := range []string{"NVFP4", "MXFP4", "FP8", "AWQ", "GPTQ", "INT8", "INT4", "BNB-4BIT", "EXL2", "EXL3"} {
		if strings.Contains(strings.ToUpper(name), q) {
			return q
		}
	}
	return ""
}

// Bits per weight: Q4_K_M 4, IQ3_XXS 3, BF16 16, MXFP4 4, FP8 8.
func Bits(label string) float64 {
	u := strings.ToUpper(label)
	switch {
	case strings.Contains(u, "F32"):
		return 32
	case strings.Contains(u, "F16"):
		return 16
	case strings.Contains(u, "FP8"), strings.Contains(u, "INT8"):
		return 8
	case strings.Contains(u, "FP4"), strings.Contains(u, "INT4"), u == "AWQ", u == "GPTQ", u == "BNB-4BIT":
		return 4
	}
	if m := regexp.MustCompile(`Q(\d+)`).FindStringSubmatch(u); m != nil {
		n, _ := strconv.Atoi(m[1])
		return float64(n)
	}
	return 0
}

var weightExt = map[string]bool{
	".safetensors": true, ".gguf": true, ".bin": true, ".pt": true, ".pth": true, ".ckpt": true,
	".onnx": true, ".pte": true, ".npz": true, ".h5": true, ".msgpack": true, ".tflite": true,
}

func IsWeight(p string) bool { return weightExt[strings.ToLower(path.Ext(p))] }

// Format is the file's format as the catalog names it.
func Format(p string) string {
	base := strings.ToLower(path.Base(p))
	switch {
	case strings.HasSuffix(base, ".gguf"), strings.Contains(base, ".gguf_"):
		return "gguf"
	case base == "readme.md" || base == "license" || strings.HasSuffix(base, ".md") || strings.HasPrefix(base, "license"):
		return "docs"
	}
	if e := strings.TrimPrefix(path.Ext(base), "."); e != "" {
		return e
	}
	return "other"
}

type File struct {
	Path string
	Size int64
}

// Component is a loadable unit of a revision: one GGUF quant (in shards), one add-on at one
// precision, the main weights, an extra copy of them, or the small files around them.
type Component struct {
	Key     string   `json:"key"`
	Role    string   `json:"role"` // weights | aux | config | docs
	AuxKind string   `json:"aux_kind,omitempty"`
	Quant   string   `json:"quant,omitempty"`
	Format  string   `json:"format,omitempty"`
	IsCopy  bool     `json:"is_copy,omitempty"` // original/, metal/, onnx/: the same weights again
	Paths   []string `json:"paths"`
	Bytes   int64    `json:"bytes"`
}

var (
	shardRe = regexp.MustCompile(`-\d{5}-of-\d{5}$`)
	copyDir = regexp.MustCompile(`(?i)^(original|metal)/`)
	runtime = regexp.MustCompile(`(?i)(^|/)(onnx|openvino|coreml|flax|tf|tensorflow|tflite|mlx|executorch)(/|$)`)
)

// Classify groups a revision's files into components. repoQuant is the format of the whole
// repo when its name says one (FP8), for weights that do not carry it in their file names.
func Classify(files []File, repoQuant string) []Component {
	byKey := map[string]*Component{}
	var order []string
	add := func(key string, c Component, f File) {
		cur, ok := byKey[key]
		if !ok {
			c.Key = key
			cur = &c
			byKey[key] = cur
			order = append(order, key)
		}
		cur.Paths = append(cur.Paths, f.Path)
		cur.Bytes += f.Size
	}
	for _, f := range files {
		format := Format(f.Path)
		if k := AuxKind(f.Path); k != "" && (IsWeight(f.Path) || format == "gguf" || f.Size >= 50<<20) {
			q := Quant(f.Path)
			key := "aux:" + k + ":" + q
			if q == "" {
				key = "aux:" + k + ":" + path.Base(f.Path)
			}
			add(key, Component{Role: "aux", AuxKind: k, Quant: q, Format: format}, f)
			continue
		}
		if format == "gguf" {
			base := strings.TrimSuffix(strings.ToLower(path.Base(f.Path)), ".gguf")
			key := "gguf:" + path.Dir(f.Path) + "/" + shardRe.ReplaceAllString(base, "")
			add(key, Component{Role: "weights", Quant: Quant(f.Path), Format: "gguf"}, f)
			continue
		}
		if IsWeight(f.Path) {
			ext := strings.TrimPrefix(strings.ToLower(path.Ext(f.Path)), ".")
			switch {
			case copyDir.MatchString(f.Path):
				dir, _, _ := strings.Cut(f.Path, "/")
				add("copy:"+strings.ToLower(dir), Component{Role: "weights", IsCopy: true, Format: ext, Quant: repoQuant}, f)
			case runtime.MatchString(f.Path) || (ext != "safetensors" && slices.ContainsFunc(files, func(o File) bool { return strings.HasSuffix(o.Path, ".safetensors") })):
				add("copy:"+ext, Component{Role: "weights", IsCopy: true, Format: ext}, f)
			default:
				q := Quant(f.Path)
				if q == "" {
					q = repoQuant
				}
				add("weights:"+ext, Component{Role: "weights", Quant: q, Format: ext}, f)
			}
			continue
		}
		if format == "docs" {
			add("docs", Component{Role: "docs"}, f)
			continue
		}
		add("config", Component{Role: "config"}, f)
	}
	out := make([]Component, 0, len(order))
	for _, k := range order {
		c := *byKey[k]
		slices.Sort(c.Paths)
		out = append(out, c)
	}
	return out
}

// Summary says in a few words what a pick holds: "UD-Q4_K_XL + mmproj + engram".
func Summary(files []File, repoQuant string) string {
	var parts, aux []string
	for _, c := range Classify(files, repoQuant) {
		switch {
		case c.Role == "aux":
			if !slices.Contains(aux, c.AuxKind) {
				aux = append(aux, c.AuxKind)
			}
		case c.Role == "weights" && c.IsCopy:
			parts = append(parts, strings.TrimPrefix(c.Key, "copy:")+" copy")
		case c.Role == "weights":
			label := c.Quant
			if label == "" {
				label = c.Format
			}
			if !slices.Contains(parts, label) {
				parts = append(parts, label)
			}
		}
	}
	parts = append(parts, aux...)
	if len(parts) == 0 {
		return "configs only"
	}
	return strings.Join(parts, " + ")
}

// Guess is what the catalog believes about the model behind a repo.
type Guess struct {
	ModelOrg     string // owner of the original model's repo
	ModelName    string // "Qwen/Qwen4-35B-A3B": the original repo's id
	Family       string // "Qwen4"
	Relation     string // original | quantized | finetune | merge | derivative
	ParamsTotal  int64
	ParamsActive int64
	Architecture string
	MoE          bool
	License      string
}

var (
	sizeToken   = regexp.MustCompile(`^(?i)(\d+(\.\d+)?|e\d+)[bmk]$|^\d+x\d+(\.\d+)?[bB]$`)
	activeToken = regexp.MustCompile(`(?i)(?:^|[-_])a(\d+(?:\.\d+)?)b(?:[-_]|$)`)
	derivedName = regexp.MustCompile(`(?i)uncensored|abliterat|heretic|distill|fusion|merge|-rp\b|roleplay`)
)

// Family drops the size and what follows it: Qwen4-35B-A3B is Qwen4, gemma-4-31B-it is gemma-4.
func Family(name string) string {
	toks := strings.Split(name, "-")
	for i, t := range toks {
		if i > 0 && sizeToken.MatchString(t) {
			return strings.Join(toks[:i], "-")
		}
	}
	return name
}

// ActiveParams reads the active size of a mixture of experts from its name: A3B is 3e9.
func ActiveParams(name string) int64 {
	if m := activeToken.FindStringSubmatch(name); m != nil {
		f, _ := strconv.ParseFloat(m[1], 64)
		return int64(f * 1e9)
	}
	return 0
}

// GuessModel works from the repo id, the card's base_model and the Hub's tags.
func GuessModel(repo string, baseModels []string, baseRelation string, tags []string) Guess {
	g := Guess{ModelName: repo, Relation: "original"}
	if len(baseModels) > 0 && strings.Contains(baseModels[0], "/") && !strings.EqualFold(baseModels[0], repo) {
		g.ModelName = baseModels[0]
		switch {
		case baseRelation != "":
			g.Relation = strings.ToLower(baseRelation)
		case slices.Contains(tags, "gguf") || RepoQuant(repo) != "" || strings.Contains(strings.ToUpper(repo), "GGUF"):
			g.Relation = "quantized"
		case derivedName.MatchString(repo):
			g.Relation = "derivative"
		default:
			g.Relation = "finetune"
		}
		if derivedName.MatchString(repo) {
			g.Relation = "derivative"
		}
	}
	g.ModelOrg, _, _ = strings.Cut(g.ModelName, "/")
	_, short, _ := strings.Cut(g.ModelName, "/")
	g.Family = Family(short)
	g.ParamsActive = ActiveParams(short)
	g.MoE = g.ParamsActive > 0
	for _, t := range tags {
		if l, ok := strings.CutPrefix(t, "license:"); ok {
			g.License = l
		}
	}
	return g
}

// Tidy finds picked files that the pick rules since 0.3 leave out: extra copies of the
// weights (original/, metal/, .bin next to safetensors) when the main weights are picked too,
// and small files describing GGUF quants other than the ones picked (bartowski's layouts/).
// It returns the paths to drop with a reason for each.
func Tidy(picked []File) map[string]string {
	drop := map[string]string{}
	comps := Classify(picked, "")
	mainWeights := false
	quants := map[string]bool{}
	for _, c := range comps {
		if c.Role == "weights" && !c.IsCopy {
			mainWeights = true
			if c.Format == "gguf" && c.Quant != "" {
				quants[c.Quant] = true
			}
		}
		if c.Role == "aux" && c.Quant != "" {
			quants[c.Quant] = true
		}
	}
	for _, c := range comps {
		switch {
		case c.IsCopy && mainWeights:
			for _, p := range c.Paths {
				drop[p] = "extra copy of the weights (" + strings.TrimPrefix(c.Key, "copy:") + ")"
			}
		case (c.Role == "config" || c.Role == "docs") && len(quants) > 0:
			for _, p := range c.Paths {
				if q := Quant(p); q != "" && !quants[q] {
					drop[p] = "describes the " + q + " quant, which is not picked"
				}
			}
		}
	}
	return drop
}
