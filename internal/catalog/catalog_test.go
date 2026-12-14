package catalog

import "testing"

func TestAuxKind(t *testing.T) {
	for p, want := range map[string]string{
		"mmproj-F16.gguf":                      "mmproj",
		"Qwen4-35B-A3B-UD-Q4_K_XL.gguf":        "",
		"MTP/mtp-Q8_0.gguf":                    "mtp",
		"MTP/dflash-Q8_0.gguf":                 "dflash",
		"engram/engram-BF16.gguf":              "engram",
		"imatrix_unsloth.gguf_file":            "imatrix",
		"eagle3/model.safetensors":             "eagle",
		"model-00001-of-00014.safetensors":     "",
		"gemma-4-31B-it-qat-Q4_0.gguf":         "",
		"UD-Q4_K_XL/model-00001-of-00002.gguf": "",
	} {
		if got := AuxKind(p); got != want {
			t.Errorf("AuxKind(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestQuant(t *testing.T) {
	for p, want := range map[string]string{
		"Qwen4-35B-A3B-UD-Q4_K_XL.gguf":          "UD-Q4_K_XL",
		"x-Q4_K_M-00001-of-00002.gguf":           "Q4_K_M",
		"gpt-oss-20b-mxfp4.gguf":                 "MXFP4",
		"Olmo-3.1-32B-Think-IQ3_XXS.gguf":        "IQ3_XXS",
		"mmproj-BF16.gguf":                       "BF16",
		"model-00001-of-00014.safetensors":       "",
		"gpt-oss-120b-MXFP4-00001-of-00002.gguf": "MXFP4",
	} {
		if got := Quant(p); got != want {
			t.Errorf("Quant(%q) = %q, want %q", p, got, want)
		}
	}
}

func TestClassify(t *testing.T) {
	cs := Classify([]File{
		{"x-Q4_K_M-00001-of-00002.gguf", 10}, {"x-Q4_K_M-00002-of-00002.gguf", 10},
		{"x-Q8_0.gguf", 30}, {"mmproj-F16.gguf", 5}, {"mmproj-BF16.gguf", 5},
		{"README.md", 1}, {"config.json", 1},
	}, "")
	byKey := map[string]Component{}
	for _, c := range cs {
		byKey[c.Key] = c
	}
	if c := byKey["gguf:./x-q4_k_m"]; c.Bytes != 20 || len(c.Paths) != 2 || c.Quant != "Q4_K_M" {
		t.Errorf("shards not one component: %+v", cs)
	}
	if c := byKey["aux:mmproj:F16"]; c.Role != "aux" || c.Bytes != 5 {
		t.Errorf("mmproj F16: %+v", c)
	}
	if _, ok := byKey["aux:mmproj:BF16"]; !ok {
		t.Error("each add-on precision is its own component")
	}
	if len(cs) != 6 {
		t.Errorf("%d components: %+v", len(cs), cs)
	}

	// safetensors with an original/ copy and a .bin copy
	cs = Classify([]File{
		{"model-00001-of-00002.safetensors", 5}, {"model-00002-of-00002.safetensors", 5},
		{"original/consolidated.pth", 10}, {"pytorch_model.bin", 10},
	}, "FP8")
	byKey = map[string]Component{}
	for _, c := range cs {
		byKey[c.Key] = c
	}
	if c := byKey["weights:safetensors"]; c.Quant != "FP8" || c.IsCopy || c.Bytes != 10 {
		t.Errorf("main weights: %+v", c)
	}
	if !byKey["copy:original"].IsCopy || !byKey["copy:bin"].IsCopy {
		t.Errorf("copies: %+v", cs)
	}
}

func TestSummary(t *testing.T) {
	if got := Summary([]File{{"m-UD-Q4_K_XL.gguf", 1}, {"mmproj-F16.gguf", 1}, {"engram/e-BF16.gguf", 1}, {"README.md", 1}}, ""); got != "UD-Q4_K_XL + mmproj + engram" {
		t.Errorf("got %q", got)
	}
	if got := Summary([]File{{"config.json", 1}}, ""); got != "configs only" {
		t.Errorf("got %q", got)
	}
	if got := Summary([]File{{"model-00001-of-00002.safetensors", 1}}, "FP8"); got != "FP8" {
		t.Errorf("got %q", got)
	}
}

func TestGuessModel(t *testing.T) {
	g := GuessModel("unsloth/Qwen4-35B-A3B-GGUF", []string{"Qwen/Qwen4-35B-A3B"}, "", []string{"gguf", "license:apache-2.0"})
	if g.ModelName != "Qwen/Qwen4-35B-A3B" || g.Family != "Qwen4" || g.Relation != "quantized" ||
		g.ParamsActive != 3e9 || !g.MoE || g.License != "apache-2.0" || g.ModelOrg != "Qwen" {
		t.Errorf("unsloth GGUF: %+v", g)
	}
	g = GuessModel("google/gemma-4-31B-it", nil, "", nil)
	if g.ModelName != "google/gemma-4-31B-it" || g.Family != "gemma-4" || g.Relation != "original" || g.MoE {
		t.Errorf("gemma: %+v", g)
	}
	g = GuessModel("someone/Qwen4-35B-A3B-abliterated", []string{"Qwen/Qwen4-35B-A3B"}, "finetune", nil)
	if g.Relation != "derivative" {
		t.Errorf("abliterated: %+v", g)
	}
	g = GuessModel("Qwen/Qwen4-35B-A3B-FP8", []string{"Qwen/Qwen4-35B-A3B"}, "", nil)
	if g.Relation != "quantized" {
		t.Errorf("FP8: %+v", g)
	}
	if f := Family("gpt-oss-120b"); f != "gpt-oss" {
		t.Errorf("Family(gpt-oss-120b) = %q", f)
	}
}

func TestTidy(t *testing.T) {
	// gpt-oss queued before 0.3: main safetensors plus original/ and metal/ copies
	d := Tidy([]File{{"model-00001-of-00002.safetensors", 9}, {"original/model.safetensors", 9}, {"metal/model.bin", 9}, {"config.json", 1}})
	if len(d) != 2 || d["original/model.safetensors"] == "" || d["metal/model.bin"] == "" {
		t.Errorf("copies: %v", d)
	}
	// only a copy picked: it is the weights, keep it
	if d := Tidy([]File{{"original/consolidated.pth", 9}, {"params.json", 1}}); len(d) != 0 {
		t.Errorf("sole copy dropped: %v", d)
	}
	// bartowski: layouts for every quant, Q4_K_M picked
	d = Tidy([]File{{"Qwen3.8-27B-Q4_K_M.gguf", 9}, {"mmproj-Qwen3.8-27B-f16.gguf", 1},
		{"layouts/Qwen3.8-27B-Q4_K_M.tensor-types.txt", 1}, {"layouts/Qwen3.8-27B-IQ2_XXS.layout.json", 1},
		{"layouts/Qwen3.8-27B.layout-inventory.json", 1}, {"README.md", 1}})
	if len(d) != 1 || d["layouts/Qwen3.8-27B-IQ2_XXS.layout.json"] == "" {
		t.Errorf("sidecars: %v", d)
	}
}
