package api

import "testing"

func TestSummary(t *testing.T) {
	cases := map[string][]string{
		"UD-Q4_K_XL + mmproj + engram/": {"README.md", "Qwen4-35B-A3B-UD-Q4_K_XL.gguf", "mmproj-F16.gguf", "engram/engram.safetensors"},
		"safetensors + original/":       {"config.json", "model-00001-of-00002.safetensors", "model-00002-of-00002.safetensors", "original/model.safetensors"},
		"Q4_K_M + mtp":                  {"x-Q4_K_M-00001-of-00002.gguf", "x-Q4_K_M-00002-of-00002.gguf", "mtp-x-Q8_0.gguf"},
		"configs only":                  {"config.json", "README.md"},
	}
	for want, paths := range cases {
		if got := Summary(paths); got != want {
			t.Errorf("Summary(%v) = %q, want %q", paths, got, want)
		}
	}
}

func TestAuxLabel(t *testing.T) {
	for p, want := range map[string]string{
		"mmproj-model-f16.gguf":            "mmproj",
		"MTP/draft.safetensors":            "mtp/",
		"Qwen-Q4_K_M.gguf":                 "",
		"imatrix.dat":                      "imatrix",
		"Qwen3.8-27B-imatrix.gguf":         "imatrix",
		"MTP/dflash-x-Q8_0.gguf":           "mtp/",
		"engram/x-engram-Q8_0.gguf_file":   "engram/",
		"eagle3/model.safetensors":         "eagle3/",
		"model-00001-of-00002.safetensors": "",
	} {
		if got := AuxLabel(p); got != want {
			t.Errorf("AuxLabel(%q) = %q, want %q", p, got, want)
		}
	}
}
