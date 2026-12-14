package store

import (
	"context"
	"path/filepath"
	"testing"
)

func TestEditAndDuplicates(t *testing.T) {
	ctx := context.Background()
	s, err := Open(filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	it := &Item{Source: "hf", RepoType: "model", Repo: "o/n", Ref: "main", Revision: "abc", Title: "o/n", Kind: "llm", Dest: "llm/hf/o/n@abc"}
	id, err := s.Create(ctx, it, []File{{Path: "a.gguf", Size: 10}, {Path: "b.gguf", Size: 20}})
	if err != nil {
		t.Fatal(err)
	}
	if dup, _ := s.Existing(ctx, "hf", "o/n", "abc"); dup != id {
		t.Fatalf("Existing = %d, want %d", dup, id)
	}
	if err := s.SetFile(ctx, id, "a.gguf", "done", "x", ""); err != nil {
		t.Fatal(err)
	}
	// dropping a downloaded file is refused
	if _, err := s.ReplaceFiles(ctx, id, []File{{Path: "b.gguf", Size: 20}}, nil); err == nil {
		t.Fatal("dropping a done file should fail")
	}
	dropped, err := s.ReplaceFiles(ctx, id, []File{{Path: "a.gguf", Size: 10}, {Path: "c.gguf", Size: 5}}, nil)
	if err != nil || len(dropped) != 1 || dropped[0] != "b.gguf" {
		t.Fatalf("ReplaceFiles dropped %v, %v", dropped, err)
	}
	got, _ := s.Get(ctx, id)
	if got.Status != "queued" || got.FileCount != 2 || got.DoneBytes != 10 {
		t.Fatalf("after edit: %+v", got)
	}
	// a cancelled item does not block a new one, and can be removed
	_ = s.SetStatus(ctx, id, "cancelled", "")
	if dup, _ := s.Existing(ctx, "hf", "o/n", "abc"); dup != 0 {
		t.Fatalf("cancelled item still counted as existing")
	}
	if err := s.Delete(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get(ctx, id); err != ErrNoItem {
		t.Fatalf("Get after Delete: %v", err)
	}
}
