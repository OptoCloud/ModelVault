package catalog

import (
	"slices"
	"strings"
	"testing"
)

// The live library on 2026-12-14, which the first grouping split into many groups.
var library = []Lineage{
	{"Qwen/Qwen4-35B-A3B", "Qwen/Qwen4-35B-A3B", "lab", "original", false},
	{"Qwen/Qwen3.8-27B", "Qwen/Qwen3.8-27B", "lab", "original", false},
	{"google/gemma-4-31B-it", "google/gemma-4-31B", "lab", "finetune", false},
	{"allenai/Olmo-3.1-32B-Think", "allenai/Olmo-3-32B-Think-DPO", "lab", "finetune", false},
	{"openai/gpt-oss-120b", "openai/gpt-oss-120b", "lab", "original", false},
	{"openai/gpt-oss-20b", "openai/gpt-oss-20b", "lab", "original", false},
	{"Qwen/Qwen4-35B-A3B-FP8", "Qwen/Qwen4-35B-A3B", "lab", "quantized", false},
	{"unsloth/Qwen4-35B-A3B-GGUF", "Qwen/Qwen4-35B-A3B", "quantizer", "quantized", true},
	{"unsloth/gemma-4-31B-it-qat-GGUF", "google/gemma-4-31B-it-qat-q4_0-unquantized", "quantizer", "quantized", true},
	{"unsloth/gemma-4-12B-it-qat-GGUF", "google/gemma-4-12B-it-qat-q4_0-unquantized", "quantizer", "quantized", true},
	{"bartowski/Qwen3.8-27B-GGUF", "Qwen/Qwen3.8-27B", "quantizer", "quantized", true},
	{"bartowski/allenai_Olmo-3.1-32B-Think-GGUF", "allenai/Olmo-3.1-32B-Think", "quantizer", "quantized", true},
	{"ggml-org/gpt-oss-20b-GGUF", "openai/gpt-oss-20b", "quantizer", "quantized", true},
	{"darrellbest/Qwen4-35B-A3B-Heretic-FP8", "Qwen/Qwen4-35B-A3B-FP8", "community", "derivative", false},
	{"jeanjean38/qwen4-35b-heretic-gguf-t8-q4km", "Qwen/Qwen4-35B-A3B", "community", "derivative", true},
	{"trohrbaugh/Qwen3.8-27B-heretic-ara", "Qwen/Qwen3.8-27B", "community", "derivative", false},
	{"mradermacher/Qwen3.8-27B-heretic-ara-i1-GGUF", "trohrbaugh/Qwen3.8-27B-heretic-ara", "quantizer", "derivative", true},
	{"coder3101/gemma-4-31B-it-heretic", "google/gemma-4-31B-it", "community", "derivative", false},
	{"mradermacher/gemma-4-31B-it-heretic-GGUF", "coder3101/gemma-4-31B-it-heretic", "quantizer", "derivative", true},
	{"llmfan46/gemma-4-E4B-it-ultra-uncensored-heretic-GGUF", "llmfan46/gemma-4-E4B-it-ultra-uncensored-heretic", "community", "derivative", true},
	{"llmfan46/gemma-4-E4B-it-ultra-uncensored-heretic", "google/gemma-4-E4B-it", "community", "derivative", false},
	{"p-e-w/gpt-oss-20b-heretic-ara-v4", "p-e-w/gpt-oss-20b-heretic-ara-v4", "community", "original", false},
	{"mradermacher/gpt-oss-20b-heretic-ara-v3-i1-GGUF", "p-e-w/gpt-oss-20b-heretic-ara-v3", "quantizer", "derivative", true},
	{"bartowski/kldzj_gpt-oss-120b-heretic-v2-GGUF", "kldzj/gpt-oss-120b-heretic-v2", "quantizer", "derivative", true},
}

func TestGroupsLiveLibrary(t *testing.T) {
	g := Groups(library)
	want := map[string]string{ // repo -> group name
		"Qwen/Qwen4-35B-A3B":                                    "Qwen4 35B-A3B",
		"Qwen/Qwen4-35B-A3B-FP8":                                "Qwen4 35B-A3B",
		"unsloth/Qwen4-35B-A3B-GGUF":                            "Qwen4 35B-A3B",
		"darrellbest/Qwen4-35B-A3B-Heretic-FP8":                 "Qwen4 35B-A3B",
		"jeanjean38/qwen4-35b-heretic-gguf-t8-q4km":             "Qwen4 35B-A3B",
		"google/gemma-4-31B-it":                                 "Gemma 4 31B",
		"unsloth/gemma-4-31B-it-qat-GGUF":                       "Gemma 4 31B",
		"coder3101/gemma-4-31B-it-heretic":                      "Gemma 4 31B",
		"mradermacher/gemma-4-31B-it-heretic-GGUF":              "Gemma 4 31B",
		"allenai/Olmo-3.1-32B-Think":                            "Olmo 3.1 32B Think",
		"bartowski/allenai_Olmo-3.1-32B-Think-GGUF":             "Olmo 3.1 32B Think",
		"Qwen/Qwen3.8-27B":                                      "Qwen3.8 27B",
		"bartowski/Qwen3.8-27B-GGUF":                            "Qwen3.8 27B",
		"mradermacher/Qwen3.8-27B-heretic-ara-i1-GGUF":          "Qwen3.8 27B",
		"openai/gpt-oss-20b":                                    "gpt-oss 20B",
		"ggml-org/gpt-oss-20b-GGUF":                             "gpt-oss 20B",
		"p-e-w/gpt-oss-20b-heretic-ara-v4":                      "gpt-oss 20B",
		"mradermacher/gpt-oss-20b-heretic-ara-v3-i1-GGUF":       "gpt-oss 20B",
		"bartowski/kldzj_gpt-oss-120b-heretic-v2-GGUF":          "gpt-oss 120B",
		"unsloth/gemma-4-12B-it-qat-GGUF":                       "Gemma 4 12B",
		"llmfan46/gemma-4-E4B-it-ultra-uncensored-heretic":      "Gemma 4 E4B",
		"llmfan46/gemma-4-E4B-it-ultra-uncensored-heretic-GGUF": "Gemma 4 E4B",
	}
	for repo, name := range want {
		if got := g[strings.ToLower(repo)].Name; got != name {
			t.Errorf("%s: group %q, want %q", repo, got, name)
		}
	}
	order := func(key string) []string {
		var out []string
		for _, l := range library {
			if g[strings.ToLower(l.Repo)].Key == key {
				out = append(out, l.Repo)
			}
		}
		slices.SortFunc(out, func(a, b string) int {
			return strings.Compare(g[strings.ToLower(a)].Order, g[strings.ToLower(b)].Order)
		})
		return out
	}
	// a derivative's GGUF whose own name reduces to the model still sorts under the derivative
	if got, want := order("qwen3.8-27b"), []string{"Qwen/Qwen3.8-27B", "bartowski/Qwen3.8-27B-GGUF",
		"trohrbaugh/Qwen3.8-27B-heretic-ara", "mradermacher/Qwen3.8-27B-heretic-ara-i1-GGUF"}; !slices.Equal(got, want) {
		t.Errorf("qwen3.8 order %v", got)
	}
	// order inside Gemma 4 31B: the original, the runnable quant, then the heretic and its GGUF
	var gemma []string
	for _, l := range library {
		if gr := g[strings.ToLower(l.Repo)]; gr.Key == "gemma-4-31b" {
			gemma = append(gemma, l.Repo)
		}
	}
	slices.SortFunc(gemma, func(a, b string) int {
		return strings.Compare(g[strings.ToLower(a)].Order, g[strings.ToLower(b)].Order)
	})
	if want := []string{"google/gemma-4-31B-it", "unsloth/gemma-4-31B-it-qat-GGUF", "coder3101/gemma-4-31B-it-heretic",
		"mradermacher/gemma-4-31B-it-heretic-GGUF"}; !slices.Equal(gemma, want) {
		t.Errorf("gemma order %v", gemma)
	}
}
