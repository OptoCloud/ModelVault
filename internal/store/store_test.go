package store

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/storetest"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(storetest.DSN(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

var (
	shaA = strings.Repeat("a", 64)
	shaB = strings.Repeat("b", 64)
	shaC = strings.Repeat("c", 64)
)

func rev(t *testing.T, s *Store, repo, ref string, g catalog.Guess) int64 {
	t.Helper()
	id, err := s.SaveRevision(context.Background(), RevisionInput{
		Source: "hf", ExtID: repo, Owner: strings.Split(repo, "/")[0], Title: repo, RepoType: "model", Ref: ref, Guess: g,
		RepoQuant: catalog.RepoQuant(repo),
		Files: []RevFile{
			{Path: "m-Q4_K_M.gguf", Size: 10, SHA256: shaA, URL: "u/a"},
			{Path: "m-Q8_0.gguf", Size: 20, SHA256: shaB, URL: "u/b"},
			{Path: "mmproj-F16.gguf", Size: 5, SHA256: shaC, URL: "u/c"},
			{Path: "README.md", Size: 1, GitOID: strings.Repeat("d", 40), URL: "u/d"},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPickLifecycle(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	g := catalog.GuessModel("unsloth/Foo-30B-A3B-GGUF", []string{"foo/Foo-30B-A3B"}, "quantized", nil)
	revID := rev(t, s, "unsloth/Foo-30B-A3B-GGUF", strings.Repeat("1", 40), g)
	if again := rev(t, s, "unsloth/Foo-30B-A3B-GGUF", strings.Repeat("1", 40), g); again != revID {
		t.Fatalf("saving a revision twice made two: %d %d", revID, again)
	}
	id, err := s.CreatePick(ctx, revID, "llm", "llm/x", "me", false, []string{"m-Q4_K_M.gguf", "mmproj-F16.gguf"})
	if err != nil {
		t.Fatal(err)
	}
	if dup, _ := s.ExistingPick(ctx, revID); dup != id {
		t.Fatalf("ExistingPick = %d, want %d", dup, id)
	}
	if _, err := s.CreatePick(ctx, revID, "llm", "llm/x", "me", false, []string{"m-Q8_0.gguf"}); err == nil {
		t.Fatal("a second active pick of one revision was allowed")
	}
	p, err := s.GetPick(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if p.Model == nil || p.Model.Name != "foo/Foo-30B-A3B" || p.Model.Relation != "quantized" || p.Model.ParamsActive == 0 {
		t.Fatalf("model: %+v", p.Model)
	}
	if p.TotalBytes != 15 || p.FileCount != 2 || p.RepoFiles != 4 {
		t.Fatalf("pick: %+v", p)
	}
	if n, _ := s.PendingBytes(ctx, 0); n != 15 {
		t.Fatalf("pending %d", n)
	}
	if err := s.FileDone(ctx, id, "m-Q4_K_M.gguf", shaA, 10); err != nil {
		t.Fatal(err)
	}
	if have, _ := s.HasBlob(ctx, shaA); !have {
		t.Fatal("blob row missing")
	}
	if n, _ := s.PendingBytes(ctx, 0); n != 5 {
		t.Fatalf("pending after one file %d", n)
	}
	// dropping a finished file is allowed; the caller unlinks it, the blob row stays
	dropped, err := s.ReplacePickFiles(ctx, id, []string{"mmproj-F16.gguf", "m-Q8_0.gguf"})
	if err != nil || len(dropped) != 1 || dropped[0].Blob != shaA {
		t.Fatalf("dropped %+v, %v", dropped, err)
	}
	if have, _ := s.HasBlob(ctx, shaA); !have {
		t.Fatal("blob forgotten with the pick's file")
	}
	// a cancelled pick does not block a new one, and can be removed
	_ = s.SetStatus(ctx, id, "cancelled", "")
	id2, err := s.CreatePick(ctx, revID, "llm", "llm/x", "me", false, []string{"m-Q8_0.gguf"})
	if err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PartialUsers(ctx, shaB, id2); n != 1 {
		t.Fatalf("partial users of B besides pick 2: %d", n)
	}
	if err := s.DeletePick(ctx, id); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.PartialUsers(ctx, shaB, id2); n != 0 {
		t.Fatalf("after delete: %d", n)
	}
}

func TestHandEditsSurviveRefresh(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	revID := rev(t, s, "o/Bar-7B", strings.Repeat("2", 40), catalog.GuessModel("o/Bar-7B", nil, "", nil))
	id, _ := s.CreatePick(ctx, revID, "llm", "llm/y", "me", false, []string{"README.md"})
	p, _ := s.GetPick(ctx, id)
	if err := s.SetModel(ctx, p.RepoID, "o/Bar-7B-real", "Bar", "finetune", 7e9, 0, false); err != nil {
		t.Fatal(err)
	}
	rev(t, s, "o/Bar-7B", strings.Repeat("3", 40), catalog.GuessModel("o/Bar-7B", nil, "", nil))
	p, _ = s.GetPick(ctx, id)
	if p.Model.Name != "o/Bar-7B-real" || !p.Model.Edited || p.Model.Relation != "finetune" {
		t.Fatalf("hand edit lost: %+v", p.Model)
	}
}

func TestTargets(t *testing.T) {
	ctx := context.Background()
	path := storetest.DSN(t)
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	ts, err := s.Targets(ctx)
	if err != nil || len(ts) != 2 {
		t.Fatalf("seeded targets: %v %v", ts, err)
	}
	if err := s.DeleteTarget(ctx, ts[1].ID); err != nil {
		t.Fatal(err)
	}
	s.Close()
	// reopening does not seed again
	s, err = Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if ts, _ := s.Targets(ctx); len(ts) != 1 {
		t.Fatalf("after delete and reopen: %v", ts)
	}
}

func TestExport(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	revID := rev(t, s, "o/Baz-3B", strings.Repeat("4", 40), catalog.GuessModel("o/Baz-3B", nil, "", nil))
	id, _ := s.CreatePick(ctx, revID, "llm", "llm/z", "me", false, []string{"m-Q4_K_M.gguf"})
	_ = s.FileDone(ctx, id, "m-Q4_K_M.gguf", shaA, 10)
	b, err := s.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil || !strings.Contains(string(b), shaA) || !strings.Contains(string(b), `"library": "library/llm/z"`) {
		t.Fatalf("catalog.json: %s", b)
	}
}

func TestTorrentPlanAndDirectRetry(t *testing.T) {
	s := open(t)
	ctx := t.Context()
	r := rev(t, s, "org/test", strings.Repeat("a", 40), catalog.Guess{})
	id, err := s.CreateWithPlan(ctx, r, "llm", "llm/a", "user", true, []string{"m-Q8_0.gguf"}, "openface")
	if err != nil {
		t.Fatal(err)
	}
	if p, err := s.NextQueued(ctx, "hf"); err != nil || p == nil || !p.Torrent {
		t.Fatalf("%+v %v", p, err)
	}
	if ok, err := s.FromQueue(ctx, id, "cancelled"); !ok || err != nil {
		t.Fatal(err)
	}
	if ok, err := s.FromQueue(ctx, id, "running"); ok || err != nil {
		t.Fatal("claimed cancelled pick", err)
	}
	if err = s.Requeue(ctx, id, true); err != nil {
		t.Fatal(err)
	}
	if plan, err := s.TorrentPlan(ctx, id); err != nil || plan != "" {
		t.Fatal(plan, err)
	}
}

func TestQueuePolicyAndOrigins(t *testing.T) {
	ctx := t.Context()
	s := open(t)
	add := func(name string) int64 {
		r := rev(t, s, "a/"+name, strings.Repeat(name, 40), catalog.Guess{})
		id, err := s.CreatePick(ctx, r, "llm", name, "test", false, []string{"m-Q4_K_M.gguf", "README.md"})
		if err != nil {
			t.Fatal(err)
		}
		return id
	}
	a, b := add("a"), add("b")
	next := func(id int64) {
		t.Helper()
		p, err := s.NextQueued(ctx, "hf")
		if err != nil || p == nil || p.ID != id {
			t.Fatalf("want %d, got %+v, %v", id, p, err)
		}
	}
	change := func(id int64, action string) {
		t.Helper()
		if err := s.QueueAction(ctx, id, action); err != nil {
			t.Fatal(err)
		}
	}
	next(a)
	change(b, "up")
	next(b)
	change(a, "high")
	next(a)
	change(a, "pause")
	next(b)
	if ok, err := s.FromQueue(ctx, a, "running"); err != nil || ok {
		t.Fatal("claimed paused item", err)
	}
	change(a, "resume")
	next(a)
	change(a, "low")
	next(b)
	if err := s.Delivered(ctx, a, "m-Q4_K_M.gguf", shaA, 10, "torrent"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ReplacePickFiles(ctx, a, []string{"README.md"}); err != nil {
		t.Fatal(err)
	}
	if err := s.DeletePick(ctx, a); err != nil {
		t.Fatal(err)
	}
	raw, err := s.Export(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var c Catalog
	if err = json.Unmarshal(raw, &c); err != nil || len(c.Origins) != 1 || c.Origins[0].SHA256 != shaA || c.Origins[0].Repo != "a/a" || c.Origins[0].Transport != "torrent" || len(c.Picks) != 0 {
		t.Fatalf("%s: %v", raw, err)
	}
	p, err := s.GetPick(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Quarantine(ctx, p.RevisionID, Evidence{Path: "m-Q4_K_M.gguf", Actual: shaB, Expected: shaA, Witness: "key", Transport: "torrent"}); err != nil {
		t.Fatal(err)
	}
	if err = s.FileFailed(ctx, b, "m-Q4_K_M.gguf", "bad"); err != nil {
		t.Fatal(err)
	}
	if err = s.SetStatus(ctx, b, "failed", "bad"); err != nil {
		t.Fatal(err)
	}
	es, err := s.Evidence(ctx)
	if err != nil || len(es) != 1 || es[0].Retry != b || es[0].Witness != "key" {
		t.Fatal(es, err)
	}
	if err = s.Requeue(ctx, b, true); err != nil {
		t.Fatal(err)
	}
	if es, err = s.Evidence(ctx); err != nil || es[0].Retry != 0 {
		t.Fatal(es, err)
	}
}
