// Package fit estimates whether a set of picked files is realistic to run on the memory budget.
// It is an estimate from file sizes, labelled as one in the UI, not a promise.
package fit

import (
	"path"
	"regexp"
	"strings"
)

const Headroom = 1.15 // KV cache and runtime buffers at modest context

type Verdict string

const (
	Fits    Verdict = "fits"    // weights plus headroom fit the budget
	Offload Verdict = "offload" // a MoE that fits if experts live in system RAM
	TooBig  Verdict = "too-big"
	NA      Verdict = "n/a" // no weights (datasets, docs-only picks)
)

type Result struct {
	WeightBytes   int64   `json:"weight_bytes"`
	EstimateBytes int64   `json:"estimate_bytes"`
	BudgetBytes   int64   `json:"budget_bytes"`
	MoE           bool    `json:"moe"`
	Verdict       Verdict `json:"verdict"`
}

var weightExt = map[string]bool{
	".safetensors": true, ".gguf": true, ".bin": true, ".pt": true, ".pth": true, ".ckpt": true,
	".onnx": true, ".pte": true, ".npz": true, ".h5": true, ".msgpack": true, ".tflite": true,
}

// shard suffixes: model-00001-of-00004.gguf, Q4_K_M-00002-of-00003.gguf
var shardRe = regexp.MustCompile(`-\d{5}-of-\d{5}$`)

// Estimate takes the picked files (path, size). GGUF picks are grouped into variants (one quant,
// possibly sharded) and only the largest variant counts: picking Q4 and Q8 archives both but
// runs one. Everything else that is a weight file is summed (one checkpoint in shards).
// mmproj projector files ride along with every GGUF variant.
func Estimate(files map[string]int64, moe bool, budget int64) Result {
	var other, mmproj int64
	ggufVariants := map[string]int64{}
	for p, size := range files {
		ext := strings.ToLower(path.Ext(p))
		if !weightExt[ext] {
			continue
		}
		base := strings.ToLower(path.Base(p))
		if ext == ".gguf" {
			if strings.Contains(base, "mmproj") {
				mmproj += size
				continue
			}
			key := path.Dir(p) + "/" + shardRe.ReplaceAllString(strings.TrimSuffix(base, ext), "")
			ggufVariants[key] += size
			continue
		}
		// training state and duplicate formats of the same weights are not what runs
		if strings.HasPrefix(base, "optimizer") || strings.HasPrefix(base, "training_args") {
			continue
		}
		other += size
	}
	var maxGGUF int64
	for _, s := range ggufVariants {
		if s > maxGGUF {
			maxGGUF = s
		}
	}
	if maxGGUF > 0 {
		maxGGUF += mmproj
	}
	w := max(other, maxGGUF)
	r := Result{WeightBytes: w, BudgetBytes: budget, MoE: moe}
	if w == 0 {
		r.Verdict = NA
		return r
	}
	r.EstimateBytes = int64(float64(w) * Headroom)
	switch {
	case r.EstimateBytes <= budget:
		r.Verdict = Fits
	case moe && r.EstimateBytes <= 2*budget:
		r.Verdict = Offload
	default:
		r.Verdict = TooBig
	}
	return r
}

var moeName = regexp.MustCompile(`(?i)(^|[-_])a\d+(\.\d+)?b([-_]|$)|(^|[-_])\d+x\d+(\.\d+)?b([-_]|$)|moe`)

// LooksMoE uses what the Hub tells us: config.json expert counts, tags, or the A3B/8x7B naming.
func LooksMoE(repo string, tags []string, cfg map[string]any) bool {
	for _, k := range []string{"num_local_experts", "num_experts", "n_routed_experts", "moe_num_experts", "num_experts_per_tok"} {
		if v, ok := cfg[k]; ok {
			if n, ok := v.(float64); ok && n > 1 {
				return true
			}
		}
	}
	if tc, ok := cfg["text_config"].(map[string]any); ok {
		if LooksMoE("", nil, tc) {
			return true
		}
	}
	for _, t := range tags {
		if strings.EqualFold(t, "moe") || strings.EqualFold(t, "mixture-of-experts") {
			return true
		}
	}
	return moeName.MatchString(path.Base(repo))
}
