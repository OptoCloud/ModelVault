package safepath

import "testing"

func TestRel(t *testing.T) {
	ok := []string{"model.safetensors", "Q4_K_M/m-00001-of-00002.gguf", "a/b/c.json"}
	bad := []string{"", "/etc/passwd", "../x", "a/../../x", "a//b", "./a", "a/./b", `a\b`, ".partial/x", "a/.partial/b", "a/..", "x\x00y"}
	for _, p := range ok {
		if _, err := Rel(p); err != nil {
			t.Errorf("%q refused: %v", p, err)
		}
	}
	for _, p := range bad {
		if _, err := Rel(p); err == nil {
			t.Errorf("%q accepted", p)
		}
	}
}

func TestSegment(t *testing.T) {
	cases := map[string]string{"..": "_", "a/b": "a-b", "Flux Dev v1.0": "Flux-Dev-v1.0", "": "_", ".hidden": "hidden"}
	for in, want := range cases {
		if got := Segment(in); got != want {
			t.Errorf("Segment(%q) = %q, want %q", in, got, want)
		}
	}
}
