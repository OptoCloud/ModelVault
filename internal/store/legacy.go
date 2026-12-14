package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
)

// LegacyItem and LegacyFile are ModelVault 0.3's items and files rows, read once by migrate.
type LegacyItem struct {
	ID             int64
	Source         string
	RepoType       string
	Repo           string
	Ref            string
	Revision       string
	Title          string
	Kind           string
	Dest           string
	Status         string
	Error          string
	Follow         bool
	LatestRevision string
	Meta           json.RawMessage
	RequestedBy    string
	CreatedAt      string
	UpdatedAt      string
	FinishedAt     string
	CheckedAt      string
	Files          []LegacyFile
}

type LegacyFile struct {
	Path      string
	URL       string
	Size      int64
	SHA256    string
	GitOID    string
	GotSHA256 string
	Status    string
	Error     string
}

func (s *Store) LegacyItems(ctx context.Context) ([]LegacyItem, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, source, repo_type, repo, ref, revision, title, kind, dest, status, error,
	  follow, latest_revision, meta, requested_by, created_at, updated_at, finished_at, checked_at FROM items ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var out []LegacyItem
	for rows.Next() {
		var it LegacyItem
		var meta string
		if err := rows.Scan(&it.ID, &it.Source, &it.RepoType, &it.Repo, &it.Ref, &it.Revision, &it.Title, &it.Kind, &it.Dest,
			&it.Status, &it.Error, &it.Follow, &it.LatestRevision, &meta, &it.RequestedBy, &it.CreatedAt, &it.UpdatedAt,
			&it.FinishedAt, &it.CheckedAt); err != nil {
			rows.Close()
			return nil, err
		}
		it.Meta = json.RawMessage(meta)
		out = append(out, it)
	}
	rows.Close()
	for i := range out {
		frows, err := s.db.QueryContext(ctx, `SELECT path, url, size, sha256, git_oid, got_sha256, status, error FROM files WHERE item_id=? ORDER BY path`, out[i].ID)
		if err != nil {
			return nil, err
		}
		for frows.Next() {
			var f LegacyFile
			if err := frows.Scan(&f.Path, &f.URL, &f.Size, &f.SHA256, &f.GitOID, &f.GotSHA256, &f.Status, &f.Error); err != nil {
				frows.Close()
				return nil, err
			}
			out[i].Files = append(out[i].Files, f)
		}
		frows.Close()
	}
	return out, nil
}

// ImportPick carries a 0.3 item over as a pick, keeping its times, state and finished files.
// done maps a path to the SHA-256 of bytes now in store/.
func (s *Store) ImportPick(ctx context.Context, revID int64, it LegacyItem, dest string, done map[string]string, sizes map[string]int64) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	// Imported by an earlier, interrupted run: leave it.
	var have int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM pick WHERE revision_id=? AND dest=? AND created_at=?`, revID, dest, it.CreatedAt).Scan(&have)
	if err == nil {
		return have, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, err
	}
	status := it.Status
	if status == "running" {
		status = "queued"
	}
	var pid int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO pick (revision_id, folder, dest, status, error, requested_by, created_at, updated_at, finished_at)
	  VALUES (?,?,?,?,?,?,?,?,?) RETURNING id`, revID, it.Kind, dest, status, it.Error, it.RequestedBy, it.CreatedAt, it.UpdatedAt,
		it.FinishedAt).Scan(&pid); err != nil {
		return 0, err
	}
	for _, f := range it.Files {
		st, sha := f.Status, any(nil)
		if b, ok := done[f.Path]; ok {
			if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO blob (sha256, size, stored_at) VALUES (?,?,?)`, b, sizes[f.Path], now()); err != nil {
				return 0, err
			}
			st, sha = "done", b
		} else if st == "done" {
			st = "pending" // its bytes were not found on disk: fetch again
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download (pick_id, revision_id, path, status, error, sha256) VALUES (?,?,?,?,?,?)`,
			pid, revID, f.Path, st, f.Error, sha); err != nil {
			return 0, err
		}
	}
	return pid, tx.Commit()
}

// RetireLegacy renames 0.3's tables out of the way; they stay for reference.
func (s *Store) RetireLegacy(ctx context.Context) error {
	for _, q := range []string{`ALTER TABLE items RENAME TO legacy_items`, `ALTER TABLE files RENAME TO legacy_files`} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}
