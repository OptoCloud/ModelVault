package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/storetest"
)

// A database with a bit of everything: catalog, picks in several states, blobs, checks,
// a follow, an edited model, a changed target and a setting.
func filled(t *testing.T, dsn string) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	r1 := rev(t, s, "Qwen/Qwen9-7B", strings.Repeat("1", 40), catalog.GuessModel("Qwen/Qwen9-7B", nil, "", nil))
	r2 := rev(t, s, "unsloth/Qwen9-7B-GGUF", strings.Repeat("2", 40), catalog.GuessModel("unsloth/Qwen9-7B-GGUF", []string{"Qwen/Qwen9-7B"}, "quantized", nil))
	a, err := s.CreateWithPlan(ctx, r1, "llm", "llm/a", "me", true, []string{"m-Q8_0.gguf"}, "openface")
	if err != nil {
		t.Fatal(err)
	}
	b, err := s.CreatePick(ctx, r2, "llm", "llm/b", "me", false, []string{"m-Q4_K_M.gguf", "README.md"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Delivered(ctx, a, "m-Q8_0.gguf", shaB, 20, "torrent"); err != nil {
		t.Fatal(err)
	}
	_ = s.SetStatus(ctx, a, "done", "")
	_ = s.FileFailed(ctx, b, "README.md", "boom")
	_ = s.AddCheck(ctx, shaB, true)
	p, _ := s.GetPick(ctx, b)
	_ = s.SetFollow(ctx, p.RepoID, true, "main")
	_ = s.SetModel(ctx, p.RepoID, "Qwen/Qwen9-7B", "qwen9", "quantized", 7e9, 0, false)
	_ = s.SetSetting(ctx, "tidy_dismissed", `["2:drop"]`)
	ts, _ := s.Targets(ctx)
	ts[0].VRAM = 48 << 30
	_, _ = s.SaveTarget(ctx, ts[0])
}

// copied copies from into to and fails the test unless every table matches.
func copied(t *testing.T, from, to string) {
	t.Helper()
	counts, err := Copy(context.Background(), from, to)
	if err != nil {
		t.Fatal(err)
	}
	rows := 0
	for _, c := range counts {
		if !c.Same {
			t.Errorf("%s differs: %d -> %d", c.Table, c.From, c.To)
		}
		rows += c.To
	}
	if rows < 30 {
		t.Fatalf("only %d rows copied", rows)
	}
}

// usable checks a copy works as a database: flags read back, ids continue past the copied
// ones, and a second copy into it is refused.
func usable(t *testing.T, from, to string) {
	t.Helper()
	ctx := context.Background()
	s, err := Open(to)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	picks, err := s.ListPicks(ctx)
	if err != nil || len(picks) != 2 {
		t.Fatalf("picks after copy: %v %v", picks, err)
	}
	if !picks[1].ArchiveOnly || picks[0].ArchiveOnly || !picks[0].Follow || !picks[0].Model.Edited {
		t.Fatalf("flags after copy: %+v / %+v", picks[0], picks[1].ArchiveOnly)
	}
	r := rev(t, s, "o/New-1B", strings.Repeat("9", 40), catalog.GuessModel("o/New-1B", nil, "", nil))
	if id, err := s.CreatePick(ctx, r, "llm", "llm/n", "me", false, []string{"m-Q4_K_M.gguf"}); err != nil || id != 3 {
		t.Fatalf("new pick after copy: id %d, %v", id, err)
	}
	if _, err := Copy(ctx, from, to); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("copy into a used database: %v", err)
	}
}

func TestCopySQLiteToSQLite(t *testing.T) {
	from := filepath.Join(t.TempDir(), "from.db")
	filled(t, from)
	to := filepath.Join(t.TempDir(), "to.db")
	copied(t, from, to)
	usable(t, from, to)
}

// SQLite -> Postgres -> SQLite: the live move, and the way back.
func TestCopyThroughPostgres(t *testing.T) {
	admin := storetest.Postgres()
	if admin == "" {
		t.Skip("MODELVAULT_TEST_PG not set")
	}
	from := filepath.Join(t.TempDir(), "from.db")
	filled(t, from)
	pg := storetest.NewPG(t, admin)
	copied(t, from, pg)
	copied(t, pg, filepath.Join(t.TempDir(), "back.db"))
	usable(t, from, pg)
}
