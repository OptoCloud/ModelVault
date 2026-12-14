// Package store keeps the queue and the library in SQLite. The archive itself is plain files;
// each item's MANIFEST.json makes the tree readable without this database.
package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct{ db *sql.DB }

const schema = `
CREATE TABLE IF NOT EXISTS items (
  id              INTEGER PRIMARY KEY,
  source          TEXT NOT NULL,          -- hf | civitai
  repo_type       TEXT NOT NULL,          -- model | dataset (hf); model (civitai)
  repo            TEXT NOT NULL,          -- owner/name (hf); model id (civitai)
  ref             TEXT NOT NULL,          -- what was asked for: main, a tag, a version id
  revision        TEXT NOT NULL,          -- what it resolved to: commit sha or version id
  title           TEXT NOT NULL,
  kind            TEXT NOT NULL,
  dest            TEXT NOT NULL,          -- relative to the archive root
  status          TEXT NOT NULL,          -- queued | running | done | failed | cancelled
  error           TEXT NOT NULL DEFAULT '',
  follow          INTEGER NOT NULL DEFAULT 0,
  latest_revision TEXT NOT NULL DEFAULT '',
  fit             TEXT NOT NULL DEFAULT '{}',
  meta            TEXT NOT NULL DEFAULT '{}',
  requested_by    TEXT NOT NULL DEFAULT '',
  created_at      TEXT NOT NULL,
  updated_at      TEXT NOT NULL,
  finished_at     TEXT NOT NULL DEFAULT '',
  checked_at      TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS files (
  item_id  INTEGER NOT NULL REFERENCES items(id),
  path     TEXT NOT NULL,
  url      TEXT NOT NULL,
  size     INTEGER NOT NULL,
  sha256   TEXT NOT NULL DEFAULT '',  -- published by upstream; empty for git-only files
  git_oid  TEXT NOT NULL DEFAULT '',
  got_sha256 TEXT NOT NULL DEFAULT '', -- what we computed on disk
  status   TEXT NOT NULL DEFAULT 'pending', -- pending | done | failed
  error    TEXT NOT NULL DEFAULT '',
  PRIMARY KEY (item_id, path)
);
CREATE INDEX IF NOT EXISTS items_status ON items(status);
`

func Open(path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=journal_mode(WAL)&_pragma=busy_timeout(10000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec(schema); err != nil {
		return nil, fmt.Errorf("schema: %w", err)
	}
	// A crash or restart mid-download: those items resume from their .part files.
	if _, err := db.Exec(`UPDATE items SET status='queued' WHERE status='running'`); err != nil {
		return nil, err
	}
	return &Store{db: db}, nil
}

func (s *Store) Close() error { return s.db.Close() }

type Item struct {
	ID             int64           `json:"id"`
	Source         string          `json:"source"`
	RepoType       string          `json:"repo_type"`
	Repo           string          `json:"repo"`
	Ref            string          `json:"ref"`
	Revision       string          `json:"revision"`
	Title          string          `json:"title"`
	Kind           string          `json:"kind"`
	Dest           string          `json:"dest"`
	Status         string          `json:"status"`
	Error          string          `json:"error,omitempty"`
	Follow         bool            `json:"follow"`
	LatestRevision string          `json:"latest_revision,omitempty"`
	Fit            json.RawMessage `json:"fit"`
	Meta           json.RawMessage `json:"meta"`
	RequestedBy    string          `json:"requested_by"`
	CreatedAt      string          `json:"created_at"`
	UpdatedAt      string          `json:"updated_at"`
	FinishedAt     string          `json:"finished_at,omitempty"`
	CheckedAt      string          `json:"checked_at,omitempty"`

	// filled for listings
	TotalBytes int64  `json:"total_bytes"`
	DoneBytes  int64  `json:"done_bytes"`
	FileCount  int    `json:"file_count"`
	Files      []File `json:"files,omitempty"`
}

type File struct {
	ItemID    int64  `json:"-"`
	Path      string `json:"path"`
	URL       string `json:"-"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256,omitempty"`
	GitOID    string `json:"git_oid,omitempty"`
	GotSHA256 string `json:"got_sha256,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (s *Store) Create(ctx context.Context, it *Item, files []File) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	res, err := tx.ExecContext(ctx, `INSERT INTO items
	  (source, repo_type, repo, ref, revision, title, kind, dest, status, follow, fit, meta, requested_by, created_at, updated_at)
	  VALUES (?,?,?,?,?,?,?,?, 'queued', ?,?,?,?,?,?)`,
		it.Source, it.RepoType, it.Repo, it.Ref, it.Revision, it.Title, it.Kind, it.Dest,
		it.Follow, string(orEmpty(it.Fit)), string(orEmpty(it.Meta)), it.RequestedBy, t, t)
	if err != nil {
		return 0, err
	}
	id, _ := res.LastInsertId()
	for _, f := range files {
		if _, err := tx.ExecContext(ctx, `INSERT INTO files (item_id, path, url, size, sha256, git_oid) VALUES (?,?,?,?,?,?)`,
			id, f.Path, f.URL, f.Size, f.SHA256, f.GitOID); err != nil {
			return 0, err
		}
	}
	return id, tx.Commit()
}

func orEmpty(b json.RawMessage) json.RawMessage {
	if len(b) == 0 {
		return json.RawMessage("{}")
	}
	return b
}

const itemCols = `i.id, i.source, i.repo_type, i.repo, i.ref, i.revision, i.title, i.kind, i.dest, i.status, i.error,
  i.follow, i.latest_revision, i.fit, i.meta, i.requested_by, i.created_at, i.updated_at, i.finished_at, i.checked_at,
  COALESCE((SELECT SUM(size) FROM files f WHERE f.item_id=i.id),0),
  COALESCE((SELECT SUM(size) FROM files f WHERE f.item_id=i.id AND f.status='done'),0),
  (SELECT COUNT(*) FROM files f WHERE f.item_id=i.id)`

func scanItem(sc interface{ Scan(...any) error }) (*Item, error) {
	var it Item
	var fit, meta string
	err := sc.Scan(&it.ID, &it.Source, &it.RepoType, &it.Repo, &it.Ref, &it.Revision, &it.Title, &it.Kind, &it.Dest,
		&it.Status, &it.Error, &it.Follow, &it.LatestRevision, &fit, &meta, &it.RequestedBy, &it.CreatedAt,
		&it.UpdatedAt, &it.FinishedAt, &it.CheckedAt, &it.TotalBytes, &it.DoneBytes, &it.FileCount)
	it.Fit, it.Meta = json.RawMessage(fit), json.RawMessage(meta)
	return &it, err
}

func (s *Store) List(ctx context.Context) ([]*Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i ORDER BY i.id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

var ErrNoItem = errors.New("no such item")

func (s *Store) Get(ctx context.Context, id int64) (*Item, error) {
	it, err := scanItem(s.db.QueryRowContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoItem
	}
	if err != nil {
		return nil, err
	}
	it.Files, err = s.Files(ctx, id)
	return it, err
}

func (s *Store) Files(ctx context.Context, id int64) ([]File, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT item_id, path, url, size, sha256, git_oid, got_sha256, status, error
	  FROM files WHERE item_id=? ORDER BY path`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []File
	for rows.Next() {
		var f File
		if err := rows.Scan(&f.ItemID, &f.Path, &f.URL, &f.Size, &f.SHA256, &f.GitOID, &f.GotSHA256, &f.Status, &f.Error); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// NextQueued returns the oldest queued item, or nil.
func (s *Store) NextQueued(ctx context.Context) (*Item, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM items WHERE status='queued' ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

func (s *Store) SetStatus(ctx context.Context, id int64, status, msg string) error {
	fin := ""
	if status == "done" || status == "failed" || status == "cancelled" {
		fin = now()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE items SET status=?, error=?, updated_at=?, finished_at=? WHERE id=?`,
		status, msg, now(), fin, id)
	return err
}

// Requeue moves a finished or failed item back to the queue; done files are re-verified, not re-fetched.
func (s *Store) Requeue(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `UPDATE items SET status='queued', error='', updated_at=? WHERE id=? AND status IN ('failed','cancelled','done')`, now(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("item %d is not failed, cancelled or done", id)
	}
	_, err = s.db.ExecContext(ctx, `UPDATE files SET status='pending', error='' WHERE item_id=? AND status='failed'`, id)
	return err
}

func (s *Store) SetFile(ctx context.Context, id int64, path, status, got, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE files SET status=?, got_sha256=?, error=? WHERE item_id=? AND path=?`,
		status, got, msg, id, path)
	return err
}

func (s *Store) SetLatest(ctx context.Context, id int64, latest string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE items SET latest_revision=?, checked_at=? WHERE id=?`, latest, now(), id)
	return err
}

func (s *Store) SetFollow(ctx context.Context, id int64, follow bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE items SET follow=? WHERE id=?`, follow, id)
	return err
}

// Followed returns done items the user follows whose last check is older than the cutoff.
func (s *Store) Followed(ctx context.Context, olderThan time.Time) ([]*Item, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+itemCols+` FROM items i WHERE i.follow=1 AND i.status='done' AND i.checked_at < ?`,
		olderThan.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, it)
	}
	return out, rows.Err()
}

// PendingBytes is what queued and running items still have to fetch, for the space check.
func (s *Store) PendingBytes(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(f.size),0) FROM files f JOIN items i ON i.id=f.item_id
	  WHERE i.status IN ('queued','running') AND f.status != 'done'`).Scan(&n)
	return n, err
}

// Existing returns the id of an item for the same source, repo and revision that is not
// cancelled, so the same pick is not queued twice; 0 if there is none.
func (s *Store) Existing(ctx context.Context, source, repo, revision string) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM items WHERE source=? AND repo=? AND revision=? AND status != 'cancelled'
	  ORDER BY id DESC LIMIT 1`, source, repo, revision).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// ReplaceFiles makes files the item's pick: files already there keep their state, new ones
// start pending, the rest are dropped. Dropping a downloaded file is refused; it is on disk
// and in the manifest. The item goes back to the queue.
func (s *Store) ReplaceFiles(ctx context.Context, id int64, files []File, fit json.RawMessage) (dropped []string, err error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	want := map[string]bool{}
	for _, f := range files {
		want[f.Path] = true
	}
	rows, err := tx.QueryContext(ctx, `SELECT path, status FROM files WHERE item_id=?`, id)
	if err != nil {
		return nil, err
	}
	have := map[string]bool{}
	var keepDone []string
	for rows.Next() {
		var p, st string
		if err := rows.Scan(&p, &st); err != nil {
			rows.Close()
			return nil, err
		}
		have[p] = true
		if !want[p] {
			if st == "done" {
				keepDone = append(keepDone, p)
			}
			dropped = append(dropped, p)
		}
	}
	rows.Close()
	if len(keepDone) > 0 {
		return nil, fmt.Errorf("already downloaded, so they stay: %v", keepDone)
	}
	for _, p := range dropped {
		if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE item_id=? AND path=?`, id, p); err != nil {
			return nil, err
		}
	}
	for _, f := range files {
		if have[f.Path] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO files (item_id, path, url, size, sha256, git_oid) VALUES (?,?,?,?,?,?)`,
			id, f.Path, f.URL, f.Size, f.SHA256, f.GitOID); err != nil {
			return nil, err
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE items SET status='queued', error='', fit=?, updated_at=?, finished_at='' WHERE id=?`,
		string(orEmpty(fit)), now(), id); err != nil {
		return nil, err
	}
	return dropped, tx.Commit()
}

// Delete forgets an item and its file rows. The caller has made sure nothing of it is on disk
// but partial files.
func (s *Store) Delete(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM files WHERE item_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM items WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// PendingBytesExcept is PendingBytes without one item, for re-checking space when it is edited.
func (s *Store) PendingBytesExcept(ctx context.Context, id int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(f.size),0) FROM files f JOIN items i ON i.id=f.item_id
	  WHERE i.status IN ('queued','running') AND f.status != 'done' AND i.id != ?`, id).Scan(&n)
	return n, err
}
