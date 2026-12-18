package api

import (
	"testing"

	"github.com/OptoCloud/ModelVault/internal/store"
)

func TestShareReview(t *testing.T) {
	p := &store.Pick{Source: "hf", Status: "done", Model: &store.Model{License: "mit"}}
	q := shareRequest{Trace: "outside"}
	check := func(block, want bool) {
		t.Helper()
		if err := q.check(p, block); (err == nil) != want {
			t.Fatalf("%+v, %s: %v", q, p.Model.License, err)
		}
	}
	check(false, true)
	p.Model.License = "other"
	check(false, false)
	q.License = "llama"
	check(false, false)
	q.Confirm = true
	check(false, true)
	q.Trace = "covered"
	check(true, false)
	check(false, true)
	q.Confirm = false
	check(false, false)
	q.Trace = ""
	check(false, false)
	p.Gated = true
	q.Trace = "outside"
	q.Confirm = true
	check(false, false)
}
