package migrate

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/OptoCloud/ModelVault/internal/fetch"
	"github.com/OptoCloud/ModelVault/internal/store"
	_ "modernc.org/sqlite"
)

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

func write(t *testing.T, p string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
}

// legacy builds a 0.3 database and archive: one finished item, one half-fetched item, and a
// cancelled duplicate of it sharing its directory.
func legacy(t *testing.T) (db, root string) {
	dir := t.TempDir()
	db, root = filepath.Join(dir, "mv.db"), filepath.Join(dir, "ai")
	schema, err := os.ReadFile("testdata/v03.sql")
	if err != nil {
		t.Fatal(err)
	}
	c, err := sql.Open("sqlite", db)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.Exec(string(schema)); err != nil {
		t.Fatal(err)
	}
	ins := func(q string, args ...any) {
		t.Helper()
		if _, err := c.Exec(q, args...); err != nil {
			t.Fatal(err)
		}
	}
	weights, cfg, shard1, shard2 := []byte("weights"), []byte("{}"), []byte("shard one"), []byte("shard two, half")
	d1 := "llm/hf/o/done@aaaaaaaaaaaa"
	ins(`INSERT INTO items (id,source,repo_type,repo,ref,revision,title,kind,dest,status,follow,latest_revision,meta,created_at,updated_at)
	  VALUES (1,'hf','model','o/Done-7B','main',?, 'o/Done-7B','llm',?,'done',1,'',?, '2026-12-01T00:00:00Z','2026-12-01T00:00:00Z')`,
		strings.Repeat("a", 40), d1, `{"moe":false,"tags":["license:mit"],"card":{"base_model":"o/Done-7B"}}`)
	ins(`INSERT INTO files (item_id,path,url,size,sha256,git_oid,got_sha256,status) VALUES (1,'w.gguf','u',?,?,'',?,'done')`,
		len(weights), sum(weights), sum(weights))
	ins(`INSERT INTO files (item_id,path,url,size,sha256,git_oid,got_sha256,status) VALUES (1,'sub/config.json','u',?,'','g',?,'done')`,
		len(cfg), sum(cfg))
	write(t, filepath.Join(root, d1, "w.gguf"), weights)
	write(t, filepath.Join(root, d1, "sub/config.json"), cfg)
	write(t, filepath.Join(root, d1, "MANIFEST.json"), []byte("{}"))

	d2 := "llm/hf/o/half@bbbbbbbbbbbb"
	for _, id := range []int{2, 3} {
		status := map[int]string{2: "running", 3: "cancelled"}[id]
		ins(`INSERT INTO items (id,source,repo_type,repo,ref,revision,title,kind,dest,status,meta,created_at,updated_at)
		  VALUES (?,'hf','model','o/Half-GGUF','main',?,'o/Half-GGUF','llm',?,?,'{}',?,?)`,
			id, strings.Repeat("b", 40), d2, status, "2026-12-0"+string(rune('0'+id))+"T00:00:00Z", "2026-12-02T00:00:00Z")
		ins(`INSERT INTO files (item_id,path,url,size,sha256,got_sha256,status) VALUES (?,'m-00001-of-00002.gguf','u1',?,?,?,'done')`,
			id, len(shard1), sum(shard1), sum(shard1))
		ins(`INSERT INTO files (item_id,path,url,size,sha256,status) VALUES (?,'m-00002-of-00002.gguf','u2',100,?,'pending')`,
			id, strings.Repeat("e", 64))
	}
	write(t, filepath.Join(root, d2, "m-00001-of-00002.gguf"), shard1)
	write(t, filepath.Join(root, d2, ".partial", "m-00002-of-00002.gguf.part"), shard2)
	// someone's own file in the archive is left alone
	write(t, filepath.Join(root, "llm", "notes.txt"), []byte("mine"))
	return db, root
}

func run(t *testing.T, db, root string) Report {
	t.Helper()
	st, isLegacy, err := store.OpenAny(db)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if !isLegacy {
		return Report{}
	}
	w := fetch.NewWorker(&fetch.Worker{Store: st, Root: root, Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
	rep, err := Run(context.Background(), st, w, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return rep
}

func TestMigrate(t *testing.T) {
	db, root := legacy(t)
	rep := run(t, db, root)
	if rep.Items != 3 || rep.Moved != 3 || rep.Partials != 1 || rep.Missing != 0 {
		t.Fatalf("report %+v", rep)
	}
	blob := func(b []byte) string { return filepath.Join(root, "store", sum(b)[:2], sum(b)) }
	for _, b := range [][]byte{[]byte("weights"), []byte("{}"), []byte("shard one")} {
		if _, err := os.Stat(blob(b)); err != nil {
			t.Fatalf("not in store: %q", b)
		}
	}
	lst, err := os.Stat(filepath.Join(root, "library/llm/hf/o/done@aaaaaaaaaaaa/sub/config.json"))
	bst, _ := os.Stat(blob([]byte("{}")))
	if err != nil || !os.SameFile(lst, bst) {
		t.Fatalf("library link: %v", err)
	}
	if b, err := os.ReadFile(filepath.Join(root, ".partial", strings.Repeat("e", 64)+".part")); err != nil || string(b) != "shard two, half" {
		t.Fatalf("partial not carried over: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "llm/hf")); !os.IsNotExist(err) {
		t.Fatalf("old tree left: %v", err)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "llm/notes.txt")); string(b) != "mine" {
		t.Fatal("a file the app did not make was touched")
	}
	if _, err := os.Stat(filepath.Join(root, "catalog.json")); err != nil {
		t.Fatal(err)
	}

	st, err := store.Open(db) // the service opens it now
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	picks, err := st.ListPicks(context.Background())
	if err != nil || len(picks) != 3 {
		t.Fatalf("picks %d %v", len(picks), err)
	}
	by := map[string]*store.Pick{}
	for _, p := range picks {
		by[p.Status+" "+p.Repo] = p
	}
	done := by["done o/Done-7B"]
	if done == nil || done.DoneFiles != 2 || !done.Follow || done.Model == nil || done.Model.License != "mit" {
		t.Fatalf("done pick: %+v", done)
	}
	if q := by["queued o/Half-GGUF"]; q == nil || q.DoneFiles != 1 || q.FileCount != 2 {
		t.Fatalf("running pick should be queued with one file done: %+v", by)
	}
	if by["cancelled o/Half-GGUF"] == nil {
		t.Fatal("cancelled duplicate lost")
	}

	// running it again changes nothing
	if rep := run(t, db, root); rep.Items != 0 {
		t.Fatalf("second run: %+v", rep)
	}
}
