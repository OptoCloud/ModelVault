package fit

import "testing"

const gib = int64(1 << 30)

func TestGGUFCountsLargestVariantOnly(t *testing.T) {
	files := map[string]int64{
		"m-Q4_K_M.gguf":                20 * gib,
		"Q8_0/m-Q8_0-00001-of-00002.gguf": 20 * gib,
		"Q8_0/m-Q8_0-00002-of-00002.gguf": 15 * gib,
		"mmproj-F16.gguf":              1 * gib,
		"README.md":                    1000,
	}
	r := Estimate(files, false, 96*gib)
	if r.WeightBytes != 36*gib {
		t.Fatalf("weights = %d GiB, want 36 (Q8 shards + mmproj)", r.WeightBytes/gib)
	}
	if r.Verdict != Fits {
		t.Fatalf("verdict %s", r.Verdict)
	}
}

func TestSafetensorsSummed(t *testing.T) {
	files := map[string]int64{}
	for _, p := range []string{"model-00001-of-00003.safetensors", "model-00002-of-00003.safetensors", "model-00003-of-00003.safetensors"} {
		files[p] = 40 * gib
	}
	if r := Estimate(files, false, 96*gib); r.Verdict != TooBig {
		t.Fatalf("120 GiB dense should be too big, got %s", r.Verdict)
	}
	if r := Estimate(files, true, 96*gib); r.Verdict != Offload {
		t.Fatalf("120 GiB MoE should be offload, got %s", r.Verdict)
	}
}

func TestNoWeights(t *testing.T) {
	if r := Estimate(map[string]int64{"data/train.parquet": 5 * gib}, false, gib); r.Verdict != NA {
		t.Fatalf("got %s", r.Verdict)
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
