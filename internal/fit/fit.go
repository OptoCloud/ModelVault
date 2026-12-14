// Package fit judges whether picked weights run on the user's machines: in VRAM, with MoE
// experts in system RAM, spilling to the CPU, or not at all.
package fit

import (
	"path"
	"regexp"
	"strings"

	"github.com/OptoCloud/ModelVault/internal/catalog"
)

const (
	Headroom   = 1.15    // KV cache and runtime buffers at modest context
	OSReserve  = 8 << 30 // system RAM the OS and the runtime keep for themselves
	moeDefault = 0.15    // share of an MoE that is active per token, when the name does not say
)

type Verdict string

const (
	Fits    Verdict = "fits"           // all in VRAM
	Experts Verdict = "expert-offload" // MoE: shared layers in VRAM, experts in RAM; still quick
	CPU     Verdict = "cpu-offload"    // dense model spilling into RAM: runs, slowly
	WontRun Verdict = "wont-run"
	NA      Verdict = "n/a"
)

type Target struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
	VRAM int64  `json:"vram_bytes"`
	RAM  int64  `json:"ram_bytes"`
}

type Badge struct {
	Target  string  `json:"target"`
	Verdict Verdict `json:"verdict"`
	// Margin is memory to spare (negative: short) against the limit that decided the verdict:
	// VRAM when it fits, VRAM plus usable RAM otherwise. Near zero, the verdict is a coin toss.
	Margin int64 `json:"margin_bytes"`
}

type Result struct {
	WeightBytes   int64   `json:"weight_bytes"`
	EstimateBytes int64   `json:"estimate_bytes"`
	MoE           bool    `json:"moe"`
	Badges        []Badge `json:"badges"`
}

// Runs reports whether any target can run it at all.
func (r Result) Runs() bool {
	for _, b := range r.Badges {
		if b.Verdict != WontRun && b.Verdict != NA {
			return true
		}
	}
	return false
}

// Judge places weights of one model on one machine. active is the share of an MoE's weights
// used per token (0 when unknown).
func Judge(weights int64, moe bool, active float64, t Target) Verdict {
	if weights == 0 {
		return NA
	}
	need := int64(float64(weights) * Headroom)
	if need <= t.VRAM {
		return Fits
	}
	if need > t.VRAM+t.RAM-OSReserve {
		return WontRun
	}
	if moe {
		if active <= 0 || active >= 1 {
			active = moeDefault
		}
		if int64(float64(need)*active*2) <= t.VRAM { // active experts plus the shared layers
			return Experts
		}
	}
	return CPU
}

// Margin is the room left (or missing) for weights under the limit that decided v.
func Margin(weights int64, v Verdict, t Target) int64 {
	need := int64(float64(weights) * Headroom)
	switch v {
	case Fits:
		return t.VRAM - need
	case NA:
		return 0
	}
	return t.VRAM + t.RAM - OSReserve - need
}

// Weights is what has to be loaded to run a pick: the largest GGUF quant in it (picking Q4 and
// Q8 archives both but runs one), the main non-GGUF weights, and a vision adapter. Extra copies
// (original/, onnx/) and other add-ons are archive only.
func Weights(files []catalog.File) int64 {
	var gguf, other, mmproj int64
	for _, c := range catalog.Classify(files, "") {
		switch {
		case c.Role == "aux" && c.AuxKind == "mmproj":
			mmproj = max(mmproj, c.Bytes)
		case c.Role != "weights" || c.IsCopy:
		case c.Format == "gguf":
			gguf = max(gguf, c.Bytes)
		default:
			other += c.Bytes
		}
	}
	w := max(gguf, other)
	if w > 0 {
		w += mmproj
	}
	return w
}

func Estimate(files []catalog.File, moe bool, active float64, targets []Target) Result {
	w := Weights(files)
	r := Result{WeightBytes: w, EstimateBytes: int64(float64(w) * Headroom), MoE: moe}
	for _, t := range targets {
		v := Judge(w, moe, active, t)
		r.Badges = append(r.Badges, Badge{Target: t.Name, Verdict: v, Margin: Margin(w, v, t)})
	}
	return r
}

var moeName = regexp.MustCompile(`(?i)(^|[-_])a\d+(\.\d+)?b([-_]|$)|(^|[-_])\d+x\d+(\.\d+)?b([-_]|$)|moe|gpt-oss`)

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
