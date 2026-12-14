package fit

import (
	"testing"

	"github.com/OptoCloud/ModelVault/internal/catalog"
)

const gib = int64(1 << 30)

var (
	rtx4090 = Target{Name: "4090", VRAM: 24 * gib, RAM: 64 * gib}
	rtx3060 = Target{Name: "3060", VRAM: 12 * gib, RAM: 64 * gib}
)

func TestWeightsLargestGGUFPlusVision(t *testing.T) {
	files := []catalog.File{
		{Path: "m-Q4_K_M.gguf", Size: 20 * gib},
		{Path: "Q8_0/m-Q8_0-00001-of-00002.gguf", Size: 20 * gib},
		{Path: "Q8_0/m-Q8_0-00002-of-00002.gguf", Size: 15 * gib},
		{Path: "mmproj-F16.gguf", Size: 1 * gib},
		{Path: "MTP/mtp-m-Q8_0.gguf", Size: 2 * gib},
		{Path: "README.md", Size: 1000},
	}
	if w := Weights(files); w != 36*gib {
		t.Fatalf("weights = %d GiB, want 36 (Q8 shards + mmproj)", w/gib)
	}
}

func TestCopiesDoNotCount(t *testing.T) {
	files := []catalog.File{
		{Path: "model-00001-of-00002.safetensors", Size: 30 * gib},
		{Path: "model-00002-of-00002.safetensors", Size: 30 * gib},
		{Path: "original/model.safetensors", Size: 60 * gib},
		{Path: "metal/model.bin", Size: 60 * gib},
	}
	if w := Weights(files); w != 60*gib {
		t.Fatalf("weights = %d GiB, want 60", w/gib)
	}
}

func TestJudge(t *testing.T) {
	cases := []struct {
		name    string
		weights int64
		moe     bool
		active  float64
		target  Target
		want    Verdict
	}{
		{"Qwen3.8-27B Q4_K_M on 4090", 16 * gib, false, 0, rtx4090, Fits},
		{"same on 3060 spills", 16 * gib, false, 0, rtx3060, CPU},
		{"Qwen4-35B-A3B UD-Q4_K_XL on 4090", 34 * gib, true, 3.0 / 35, rtx4090, Experts},
		{"dense 70B Q4 on 4090", 40 * gib, false, 0, rtx4090, CPU},
		{"BF16 105 GiB MoE", 105 * gib, true, 3.0 / 35, rtx4090, WontRun},
		{"nothing", 0, false, 0, rtx4090, NA},
	}
	for _, c := range cases {
		if got := Judge(c.weights, c.moe, c.active, c.target); got != c.want {
			t.Errorf("%s: %s, want %s", c.name, got, c.want)
		}
	}
}

func TestLooksMoE(t *testing.T) {
	cases := []struct {
		repo string
		cfg  map[string]any
		want bool
	}{
		{"Qwen/Qwen3-30B-A3B", nil, true},
		{"mistralai/Mixtral-8x7B-v0.1", nil, true},
		{"google/gemma-3-12b-it", nil, false},
		{"x/y", map[string]any{"num_local_experts": 8.0}, true},
		{"x/y", map[string]any{"text_config": map[string]any{"num_experts": 128.0}}, true},
		{"meta-llama/Llama-3.1-8B", map[string]any{"num_experts": 1.0}, false},
	}
	for _, c := range cases {
		if got := LooksMoE(c.repo, nil, c.cfg); got != c.want {
			t.Errorf("%s %v: got %v", c.repo, c.cfg, got)
		}
	}
}

func TestMarginNearTheEdge(t *testing.T) {
	// 3060 with 64 GiB: 12 + 64 - 8 = 68 GiB usable. Olmo's 60 GiB needs 69, Gemma's 58.3 needs 67.
	t3060 := Target{Name: "3060", VRAM: 12 << 30, RAM: 64 << 30}
	olmo, gemma := int64(60<<30), int64(583*(1<<30)/10)
	if v := Judge(olmo, false, 0, t3060); v != WontRun || Margin(olmo, v, t3060) >= 0 {
		t.Fatalf("olmo: %s %d", v, Margin(olmo, v, t3060))
	}
	if v := Judge(gemma, false, 0, t3060); v != CPU || Margin(gemma, v, t3060) <= 0 || Margin(gemma, v, t3060) > 2<<30 {
		t.Fatalf("gemma: %s %d", v, Margin(gemma, v, t3060))
	}
}
