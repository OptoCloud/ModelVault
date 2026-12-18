// Package store keeps the catalog, the blob index and the queue in SQLite, in three layers
// that do not mix: what exists upstream (org, family, model, repo, revision, revision_file,
// component), what bytes are stored (blob, blob_check), and what the user asked for and how
// fetching it went (pick, download, follow). Status lives in one place: the pick and its
// downloads. catalog.json next to the store is the fallback if this database is lost.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/OptoCloud/ModelVault/internal/catalog"
	"github.com/OptoCloud/ModelVault/internal/fit"
)

type Store struct{ db *db }

const schema = `
CREATE TABLE IF NOT EXISTS setting (key TEXT PRIMARY KEY, value TEXT NOT NULL);

-- catalog: who made what
CREATE TABLE IF NOT EXISTS org (
  id    INTEGER PRIMARY KEY,
  name  TEXT NOT NULL UNIQUE COLLATE NOCASE,
  role  TEXT NOT NULL CHECK (role IN ('lab','quantizer','community'))
);
CREATE TABLE IF NOT EXISTS license (
  id    INTEGER PRIMARY KEY,
  key   TEXT NOT NULL UNIQUE              -- apache-2.0, mit, other
);
CREATE TABLE IF NOT EXISTS family (
  id      INTEGER PRIMARY KEY,
  org_id  INTEGER NOT NULL REFERENCES org(id),
  name    TEXT NOT NULL,
  UNIQUE (org_id, name)
);
CREATE TABLE IF NOT EXISTS model (
  id             INTEGER PRIMARY KEY,
  family_id      INTEGER NOT NULL REFERENCES family(id),
  name           TEXT NOT NULL UNIQUE,    -- the original repo's id: Qwen/Qwen4-35B-A3B
  architecture   TEXT,
  params_total   INTEGER,
  params_active  INTEGER,
  is_moe         BOOLEAN NOT NULL DEFAULT FALSE,
  license_id     INTEGER REFERENCES license(id),
  edited         BOOLEAN NOT NULL DEFAULT FALSE  -- corrected by hand: guesses no longer overwrite it
);

-- catalog: where it is published
CREATE TABLE IF NOT EXISTS source (
  id        INTEGER PRIMARY KEY,
  name      TEXT NOT NULL UNIQUE,
  base_url  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS repo (
  id         INTEGER PRIMARY KEY,
  source_id  INTEGER NOT NULL REFERENCES source(id),
  ext_id     TEXT NOT NULL,               -- owner/name on the Hub, the model id on Civitai
  owner_id   INTEGER NOT NULL REFERENCES org(id),
  title      TEXT NOT NULL,
  repo_type  TEXT NOT NULL CHECK (repo_type IN ('model','dataset')),
  gated      BOOLEAN NOT NULL DEFAULT FALSE,
  page_url   TEXT NOT NULL,
  UNIQUE (source_id, ext_id)
);
CREATE TABLE IF NOT EXISTS repo_model (
  repo_id   INTEGER PRIMARY KEY REFERENCES repo(id),
  model_id  INTEGER NOT NULL REFERENCES model(id),
  relation  TEXT NOT NULL CHECK (relation IN ('original','quantized','finetune','merge','adapter','derivative'))
);
CREATE TABLE IF NOT EXISTS tag (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS repo_tag (
  repo_id  INTEGER NOT NULL REFERENCES repo(id),
  tag_id   INTEGER NOT NULL REFERENCES tag(id),
  PRIMARY KEY (repo_id, tag_id)
);
CREATE TABLE IF NOT EXISTS revision (
  id       INTEGER PRIMARY KEY,
  repo_id  INTEGER NOT NULL REFERENCES repo(id),
  ref      TEXT NOT NULL,                 -- commit sha, or Civitai version id
  label    TEXT NOT NULL DEFAULT '',      -- Civitai version name
  seen_at  TEXT NOT NULL,
  UNIQUE (repo_id, ref)
);
CREATE TABLE IF NOT EXISTS file_format (id INTEGER PRIMARY KEY, name TEXT NOT NULL UNIQUE);
CREATE TABLE IF NOT EXISTS revision_file (
  revision_id  INTEGER NOT NULL REFERENCES revision(id),
  path         TEXT NOT NULL,
  size         INTEGER NOT NULL,
  sha256       TEXT NOT NULL DEFAULT '',  -- published upstream; empty for git-only files
  git_oid      TEXT NOT NULL DEFAULT '',
  url          TEXT NOT NULL,
  format_id    INTEGER NOT NULL REFERENCES file_format(id),
  PRIMARY KEY (revision_id, path)
);
CREATE TABLE IF NOT EXISTS quantization (
  id     INTEGER PRIMARY KEY,
  label  TEXT NOT NULL UNIQUE,
  bits   REAL NOT NULL
);
CREATE TABLE IF NOT EXISTS aux_kind (
  id           INTEGER PRIMARY KEY,
  name         TEXT NOT NULL UNIQUE,
  description  TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS component (
  id               INTEGER PRIMARY KEY,
  revision_id      INTEGER NOT NULL REFERENCES revision(id),
  key              TEXT NOT NULL,
  role             TEXT NOT NULL CHECK (role IN ('weights','aux','config','docs')),
  aux_kind_id      INTEGER REFERENCES aux_kind(id),
  quantization_id  INTEGER REFERENCES quantization(id),
  is_copy          BOOLEAN NOT NULL DEFAULT FALSE,
  UNIQUE (revision_id, key),
  CHECK ((role = 'aux') = (aux_kind_id IS NOT NULL))
);
CREATE TABLE IF NOT EXISTS component_file (
  component_id  INTEGER NOT NULL REFERENCES component(id) ON DELETE CASCADE,
  revision_id   INTEGER NOT NULL,
  path          TEXT NOT NULL,
  shard_index   INTEGER NOT NULL,
  PRIMARY KEY (component_id, path),
  FOREIGN KEY (revision_id, path) REFERENCES revision_file(revision_id, path)
);

-- storage: the bytes, named by their SHA-256 under store/
CREATE TABLE IF NOT EXISTS blob (
  sha256     TEXT PRIMARY KEY,
  size       INTEGER NOT NULL,
  stored_at  TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS blob_check (
  sha256      TEXT NOT NULL REFERENCES blob(sha256),
  checked_at  TEXT NOT NULL,
  ok          BOOLEAN NOT NULL,
  PRIMARY KEY (sha256, checked_at)
);

-- activity: what the user asked for, and how fetching it went
CREATE TABLE IF NOT EXISTS pick (
  id            INTEGER PRIMARY KEY,
  revision_id   INTEGER NOT NULL REFERENCES revision(id),
  folder        TEXT NOT NULL,            -- llm, image ...: the top of its library/ path
  dest          TEXT NOT NULL,            -- its library/ directory, relative
  status        TEXT NOT NULL CHECK (status IN ('queued','running','done','failed','cancelled')),
  error         TEXT NOT NULL DEFAULT '',
  archive_only  BOOLEAN NOT NULL DEFAULT FALSE,
  requested_by  TEXT NOT NULL,
  created_at    TEXT NOT NULL,
  updated_at    TEXT NOT NULL,
  finished_at   TEXT NOT NULL DEFAULT ''
);
CREATE UNIQUE INDEX IF NOT EXISTS pick_one_per_revision ON pick(revision_id) WHERE status != 'cancelled';
CREATE INDEX IF NOT EXISTS pick_status ON pick(status);
CREATE TABLE IF NOT EXISTS download (
  pick_id      INTEGER NOT NULL REFERENCES pick(id),
  revision_id  INTEGER NOT NULL,
  path         TEXT NOT NULL,
  status       TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','done','failed')),
  error        TEXT NOT NULL DEFAULT '',
  sha256       TEXT REFERENCES blob(sha256),
  PRIMARY KEY (pick_id, path),
  FOREIGN KEY (revision_id, path) REFERENCES revision_file(revision_id, path)
);
CREATE INDEX IF NOT EXISTS download_blob ON download(sha256);
CREATE TABLE IF NOT EXISTS torrent_plan (
 pick_id INTEGER PRIMARY KEY REFERENCES pick(id) ON DELETE CASCADE,
 descriptor TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS delivery (
 pick_id INTEGER NOT NULL,
 path TEXT NOT NULL,
 transport TEXT NOT NULL,
 PRIMARY KEY(pick_id,path),
 FOREIGN KEY(pick_id,path) REFERENCES download(pick_id,path) ON DELETE CASCADE
);
CREATE TABLE IF NOT EXISTS blob_origin (
  revision_id INTEGER NOT NULL,
  path TEXT NOT NULL,
  sha256 TEXT NOT NULL REFERENCES blob(sha256),
  transport TEXT NOT NULL,
  PRIMARY KEY(revision_id,path,sha256),
  FOREIGN KEY(revision_id,path) REFERENCES revision_file(revision_id,path)
);
CREATE INDEX IF NOT EXISTS origin_hash ON blob_origin(sha256);
CREATE TABLE IF NOT EXISTS queue_rule (
  pick_id INTEGER PRIMARY KEY REFERENCES pick(id) ON DELETE CASCADE,
  priority INTEGER NOT NULL DEFAULT 0,
  position INTEGER NOT NULL,
  paused BOOLEAN NOT NULL DEFAULT FALSE
);
CREATE TABLE IF NOT EXISTS revision_notes (
  revision_id INTEGER PRIMARY KEY REFERENCES revision(id),
  description TEXT NOT NULL,
  license TEXT NOT NULL,
  architecture TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS quarantine (
  actual TEXT NOT NULL,
  expected TEXT NOT NULL,
  revision_id INTEGER NOT NULL,
  path TEXT NOT NULL,
  witness TEXT NOT NULL,
  transport TEXT NOT NULL,
  failed_at TEXT NOT NULL,
  PRIMARY KEY(actual,expected,revision_id,path),
  FOREIGN KEY(revision_id,path) REFERENCES revision_file(revision_id,path)
);
CREATE TABLE IF NOT EXISTS follow (
  repo_id     INTEGER PRIMARY KEY REFERENCES repo(id),
  ref         TEXT NOT NULL,              -- the branch or tag watched
  checked_at  TEXT NOT NULL DEFAULT '',
  latest_ref  TEXT NOT NULL DEFAULT ''
);
CREATE TABLE IF NOT EXISTS hardware_target (
  id          INTEGER PRIMARY KEY,
  name        TEXT NOT NULL UNIQUE,
  vram_bytes  INTEGER NOT NULL,
  ram_bytes   INTEGER NOT NULL
);
`

// ErrLegacy: the database still has ModelVault 0.3's tables and the archive its old layout.
var ErrLegacy = errors.New("this database and archive are from ModelVault 0.3 or older: stop the service and run `modelvault migrate`")

// Open opens the database for the service: a file path is SQLite, a postgres:// URL is
// PostgreSQL. A 0.3 database is refused until it is migrated.
func Open(dsn string) (*Store, error) {
	s, legacy, err := OpenAny(dsn)
	if err != nil {
		return nil, err
	}
	if legacy {
		s.Close()
		return nil, ErrLegacy
	}
	// A crash or restart mid-download: those picks resume from their .part files.
	if _, err := s.db.Exec(`UPDATE pick SET status='queued' WHERE status='running'`); err != nil {
		return nil, err
	}
	return s, nil
}

// OpenAny opens any version and reports whether 0.3's tables are still there to migrate
// (0.3 only ever wrote SQLite).
func OpenAny(dsn string) (*Store, bool, error) {
	s, err := openBare(dsn)
	if err != nil {
		return nil, false, err
	}
	if err := s.seed(); err != nil {
		s.Close()
		return nil, false, err
	}
	if s.db.pg {
		return s, false, nil
	}
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='items'`).Scan(&n); err != nil {
		s.Close()
		return nil, false, err
	}
	return s, n > 0, nil
}

// openBare opens a database and makes sure the schema is there, without seeding it.
func openBare(dsn string) (*Store, error) {
	d, err := openDB(dsn)
	if err != nil {
		return nil, err
	}
	if err := d.Ping(); err != nil {
		d.Close()
		return nil, err
	}
	if _, err := d.DB.Exec(ddl(d.pg, schema)); err != nil {
		d.Close()
		return nil, fmt.Errorf("schema: %w", err)
	}
	return &Store{db: d}, nil
}

// Postgres says which database this store is in.
func (s *Store) Postgres() bool { return s.db.pg }

func (s *Store) Close() error { return s.db.Close() }

func (s *Store) seed() error {
	// Recover origins known to installations predating independent blob records.
	if _, err := s.db.Exec(`INSERT INTO blob_origin(revision_id,path,sha256,transport)
 SELECT d.revision_id,d.path,d.sha256,COALESCE(x.transport,'') FROM download d
 LEFT JOIN delivery x ON x.pick_id=d.pick_id AND x.path=d.path
 WHERE d.sha256 IS NOT NULL ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	if _, err := s.db.Exec(`INSERT INTO source (name, base_url) VALUES ('hf', 'https://huggingface.co'), ('civitai', 'https://civitai.com') ON CONFLICT DO NOTHING`); err != nil {
		return err
	}
	for k, d := range catalog.AuxKinds {
		if _, err := s.db.Exec(`INSERT INTO aux_kind (name, description) VALUES (?, ?)
		  ON CONFLICT(name) DO UPDATE SET description=excluded.description`, k, d); err != nil {
			return err
		}
	}
	// First start: the machines the user said they have (2026-12-14). Edited in the UI after.
	var n int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM setting WHERE key='targets_seeded'`).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		const g = int64(1 << 30)
		if _, err := s.db.Exec(`INSERT INTO hardware_target (name, vram_bytes, ram_bytes) VALUES (?,?,?), (?,?,?) ON CONFLICT DO NOTHING`,
			"RTX 4090", 24*g, 64*g, "RTX 3060", 12*g, 64*g); err != nil {
			return err
		}
		if _, err := s.db.Exec(`INSERT INTO setting (key, value) VALUES ('targets_seeded', '1')`); err != nil {
			return err
		}
	}
	return nil
}

func now() string { return time.Now().UTC().Format(time.RFC3339) }

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// id returns the row id of a lookup row, inserting it first if needed.
func id(ctx context.Context, x execer, table, col string, value any) (int64, error) {
	var n int64
	err := x.QueryRowContext(ctx, `INSERT INTO `+table+` (`+col+`) VALUES (?)
	  ON CONFLICT(`+col+`) DO UPDATE SET `+col+`=excluded.`+col+` RETURNING id`, value).Scan(&n)
	return n, err
}

func orgID(ctx context.Context, x execer, name string) (int64, error) {
	var n int64
	err := x.QueryRowContext(ctx, `INSERT INTO org (name, role) VALUES (?, ?)
	  ON CONFLICT(name) DO UPDATE SET name=org.name RETURNING id`, name, catalog.Role(name)).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------- catalog

type RevFile struct {
	Path   string `json:"path"`
	Size   int64  `json:"size"`
	SHA256 string `json:"sha256,omitempty"`
	GitOID string `json:"git_oid,omitempty"`
	URL    string `json:"url"`
}

// RevisionInput is one pinned revision as upstream describes it, with the catalog's guesses.
type RevisionInput struct {
	Description string
	Source      string
	ExtID       string
	Owner       string
	Title       string
	RepoType    string
	Gated       bool
	Page        string
	Tags        []string
	Ref         string
	Label       string
	Guess       catalog.Guess
	RepoQuant   string
	Files       []RevFile
}

// SaveRevision records a revision and everything around it, and returns its id. Files of a
// revision never change; components are re-derived each time, so better rules apply on the
// next look.
func (s *Store) SaveRevision(ctx context.Context, in RevisionInput) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()

	var sourceID int64
	if err := tx.QueryRowContext(ctx, `SELECT id FROM source WHERE name=?`, in.Source).Scan(&sourceID); err != nil {
		return 0, fmt.Errorf("source %q: %w", in.Source, err)
	}
	ownerID, err := orgID(ctx, tx, in.Owner)
	if err != nil {
		return 0, err
	}
	var repoID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO repo (source_id, ext_id, owner_id, title, repo_type, gated, page_url)
	  VALUES (?,?,?,?,?,?,?)
	  ON CONFLICT(source_id, ext_id) DO UPDATE SET title=excluded.title, gated=excluded.gated, page_url=excluded.page_url
	  RETURNING id`, sourceID, in.ExtID, ownerID, in.Title, in.RepoType, in.Gated, in.Page).Scan(&repoID); err != nil {
		return 0, err
	}
	for _, t := range in.Tags {
		tid, err := id(ctx, tx, "tag", "name", t)
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO repo_tag (repo_id, tag_id) VALUES (?,?) ON CONFLICT DO NOTHING`, repoID, tid); err != nil {
			return 0, err
		}
	}
	if in.RepoType == "model" && in.Guess.ModelName != "" {
		if err := saveModel(ctx, tx, repoID, in.Guess); err != nil {
			return 0, err
		}
	}

	var revID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO revision (repo_id, ref, label, seen_at) VALUES (?,?,?,?)
	  ON CONFLICT(repo_id, ref) DO UPDATE SET label=excluded.label RETURNING id`,
		repoID, in.Ref, in.Label, now()).Scan(&revID); err != nil {
		return 0, err
	}
	if in.Description != "" || in.Guess.License != "" || in.Guess.Architecture != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO revision_notes(revision_id,description,license,architecture) VALUES (?,?,?,?)
 ON CONFLICT(revision_id) DO UPDATE SET description=COALESCE(NULLIF(excluded.description,''),revision_notes.description),
 license=COALESCE(NULLIF(excluded.license,''),revision_notes.license),architecture=COALESCE(NULLIF(excluded.architecture,''),revision_notes.architecture)`, revID, in.Description, in.Guess.License, in.Guess.Architecture); err != nil {
			return 0, err
		}
	}
	cfiles := make([]catalog.File, 0, len(in.Files))
	for _, f := range in.Files {
		fid, err := id(ctx, tx, "file_format", "name", catalog.Format(f.Path))
		if err != nil {
			return 0, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO revision_file (revision_id, path, size, sha256, git_oid, url, format_id)
		  VALUES (?,?,?,?,?,?,?) ON CONFLICT(revision_id, path) DO UPDATE SET url=excluded.url,
          sha256=CASE WHEN revision_file.sha256='' THEN excluded.sha256 ELSE revision_file.sha256 END,
          git_oid=CASE WHEN excluded.sha256<>'' THEN '' ELSE revision_file.git_oid END`,
			revID, f.Path, f.Size, strings.ToLower(f.SHA256), f.GitOID, f.URL, fid); err != nil {
			return 0, err
		}
		cfiles = append(cfiles, catalog.File{Path: f.Path, Size: f.Size})
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM component WHERE revision_id=?`, revID); err != nil {
		return 0, err
	}
	for _, c := range catalog.Classify(cfiles, in.RepoQuant) {
		var auxID, quantID any
		if c.AuxKind != "" {
			n, err := id(ctx, tx, "aux_kind", "name", c.AuxKind)
			if err != nil {
				return 0, err
			}
			auxID = n
		}
		if c.Quant != "" {
			var n int64
			if err := tx.QueryRowContext(ctx, `INSERT INTO quantization (label, bits) VALUES (?,?)
			  ON CONFLICT(label) DO UPDATE SET bits=excluded.bits RETURNING id`, c.Quant, catalog.Bits(c.Quant)).Scan(&n); err != nil {
				return 0, err
			}
			quantID = n
		}
		var cid int64
		if err := tx.QueryRowContext(ctx, `INSERT INTO component (revision_id, key, role, aux_kind_id, quantization_id, is_copy)
		  VALUES (?,?,?,?,?,?) RETURNING id`, revID, c.Key, c.Role, auxID, quantID, c.IsCopy).Scan(&cid); err != nil {
			return 0, err
		}
		for i, p := range c.Paths {
			if _, err := tx.ExecContext(ctx, `INSERT INTO component_file (component_id, revision_id, path, shard_index) VALUES (?,?,?,?)`,
				cid, revID, p, i+1); err != nil {
				return 0, err
			}
		}
	}
	return revID, tx.Commit()
}

func saveModel(ctx context.Context, tx *tx, repoID int64, g catalog.Guess) error {
	var modelID int64
	var edited bool
	err := tx.QueryRowContext(ctx, `SELECT id, edited FROM model WHERE name=?`, g.ModelName).Scan(&modelID, &edited)
	if errors.Is(err, sql.ErrNoRows) {
		famID, err := familyID(ctx, tx, g.ModelOrg, g.Family)
		if err != nil {
			return err
		}
		if err := tx.QueryRowContext(ctx, `INSERT INTO model (family_id, name) VALUES (?,?) RETURNING id`, famID, g.ModelName).Scan(&modelID); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if !edited {
		var licID any
		if g.License != "" {
			n, err := id(ctx, tx, "license", "key", g.License)
			if err != nil {
				return err
			}
			licID = n
		}
		// what one repo says fills gaps; it does not overwrite what another repo said
		if _, err := tx.ExecContext(ctx, `UPDATE model SET
		    architecture  = COALESCE(architecture, NULLIF(?, '')),
		    params_total  = COALESCE(params_total, NULLIF(?, CAST(0 AS BIGINT))),
		    params_active = COALESCE(params_active, NULLIF(?, CAST(0 AS BIGINT))),
		    is_moe        = (is_moe OR ?),
		    license_id    = COALESCE(license_id, ?)
		  WHERE id=?`, g.Architecture, g.ParamsTotal, g.ParamsActive, g.MoE, licID, modelID); err != nil {
			return err
		}
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO repo_model (repo_id, model_id, relation) VALUES (?,?,?)
	  ON CONFLICT(repo_id) DO NOTHING`, repoID, modelID, relation(g.Relation))
	return err
}

func relation(r string) string {
	switch r {
	case "original", "quantized", "finetune", "merge", "adapter", "derivative":
		return r
	}
	return "derivative"
}

func familyID(ctx context.Context, x execer, org, family string) (int64, error) {
	oid, err := orgID(ctx, x, org)
	if err != nil {
		return 0, err
	}
	var n int64
	err = x.QueryRowContext(ctx, `INSERT INTO family (org_id, name) VALUES (?,?)
	  ON CONFLICT(org_id, name) DO UPDATE SET name=family.name RETURNING id`, oid, family).Scan(&n)
	return n, err
}

// SetModel is a hand correction: which model a repo is of, its family and how it relates.
// The model is marked edited so later guesses leave it alone.
func (s *Store) SetModel(ctx context.Context, repoID int64, modelName, family, relationTo string, paramsTotal, paramsActive int64, moe bool) error {
	org, _, ok := strings.Cut(modelName, "/")
	if !ok || org == "" || strings.TrimSpace(family) == "" {
		return fmt.Errorf("model must be owner/name, and the family must be named")
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	famID, err := familyID(ctx, tx, org, family)
	if err != nil {
		return err
	}
	var modelID int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO model (family_id, name) VALUES (?,?)
	  ON CONFLICT(name) DO UPDATE SET family_id=excluded.family_id RETURNING id`, famID, modelName).Scan(&modelID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE model SET params_total=NULLIF(?, CAST(0 AS BIGINT)), params_active=NULLIF(?, CAST(0 AS BIGINT)), is_moe=?, edited=TRUE WHERE id=?`,
		paramsTotal, paramsActive, moe, modelID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO repo_model (repo_id, model_id, relation) VALUES (?,?,?)
	  ON CONFLICT(repo_id) DO UPDATE SET model_id=excluded.model_id, relation=excluded.relation`,
		repoID, modelID, relation(relationTo)); err != nil {
		return err
	}
	return tx.Commit()
}

// ---------------------------------------------------------------- picks

type Model struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Family       string `json:"family"`
	Org          string `json:"org"`
	Relation     string `json:"relation"`
	Architecture string `json:"architecture,omitempty"`
	License      string `json:"license,omitempty"`
	ParamsTotal  int64  `json:"params_total,omitempty"`
	ParamsActive int64  `json:"params_active,omitempty"`
	MoE          bool   `json:"moe"`
	Edited       bool   `json:"edited"`
}

// Pick is one thing the user asked for, with what the catalog knows about it.
type Pick struct {
	Description string `json:"description,omitempty"`
	Priority    int    `json:"priority"`
	Position    int64  `json:"position"`
	Paused      bool   `json:"paused"`
	Torrent     bool   `json:"torrent,omitempty"`
	ID          int64  `json:"id"`
	RevisionID  int64  `json:"revision_id"`
	RepoID      int64  `json:"repo_id"`
	Source      string `json:"source"`
	RepoType    string `json:"repo_type"`
	Repo        string `json:"repo"`
	Owner       string `json:"owner"`
	OwnerRole   string `json:"owner_role"`
	Title       string `json:"title"`
	Revision    string `json:"revision"`
	Label       string `json:"label,omitempty"`
	Folder      string `json:"kind"`
	Dest        string `json:"dest"`
	Status      string `json:"status"`
	Error       string `json:"error,omitempty"`
	ArchiveOnly bool   `json:"archive_only"`
	RequestedBy string `json:"requested_by"`
	CreatedAt   string `json:"created_at"`
	UpdatedAt   string `json:"updated_at"`
	FinishedAt  string `json:"finished_at,omitempty"`
	Page        string `json:"page"`
	Gated       bool   `json:"gated"`

	Follow    bool   `json:"follow"`
	FollowRef string `json:"follow_ref,omitempty"`
	LatestRef string `json:"latest_revision,omitempty"`
	CheckedAt string `json:"checked_at,omitempty"`

	Model *Model `json:"model,omitempty"`

	TotalBytes int64 `json:"total_bytes"`
	DoneBytes  int64 `json:"done_bytes"`
	FileCount  int   `json:"file_count"`
	DoneFiles  int   `json:"done_files"`
	RepoFiles  int   `json:"repo_files"`

	Files []PickFile `json:"files,omitempty"`
}

type PickFile struct {
	Corrupt   bool   `json:"corrupt,omitempty"`
	Transport string `json:"transport,omitempty"`
	Path      string `json:"path"`
	URL       string `json:"-"`
	Size      int64  `json:"size"`
	SHA256    string `json:"sha256,omitempty"` // published upstream
	GitOID    string `json:"git_oid,omitempty"`
	Blob      string `json:"blob,omitempty"` // the stored bytes' SHA-256, once done
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
}

const pickCols = `p.id, p.revision_id, rp.id, src.name, rp.repo_type, rp.ext_id, o.name, o.role, rp.title, r.ref, r.label,
  p.folder, p.dest, p.status, p.error, p.archive_only, p.requested_by, p.created_at, p.updated_at, p.finished_at,
  rp.page_url, rp.gated, COALESCE(q.priority,0),COALESCE(q.position,p.id),COALESCE(q.paused,FALSE), EXISTS(SELECT 1 FROM torrent_plan tp WHERE tp.pick_id=p.id),
  f.repo_id IS NOT NULL, COALESCE(f.ref,''), COALESCE(f.latest_ref,''), COALESCE(f.checked_at,''),
  CAST(COALESCE((SELECT SUM(rf.size) FROM download d JOIN revision_file rf ON rf.revision_id=d.revision_id AND rf.path=d.path WHERE d.pick_id=p.id),0) AS BIGINT),
  CAST(COALESCE((SELECT SUM(rf.size) FROM download d JOIN revision_file rf ON rf.revision_id=d.revision_id AND rf.path=d.path WHERE d.pick_id=p.id AND d.status='done'),0) AS BIGINT),
  (SELECT COUNT(*) FROM download d WHERE d.pick_id=p.id),
  (SELECT COUNT(*) FROM download d WHERE d.pick_id=p.id AND d.status='done'),
  (SELECT COUNT(*) FROM revision_file x WHERE x.revision_id=p.revision_id),
  m.id, COALESCE(m.name,''), COALESCE(fam.name,''), COALESCE(mo.name,''), COALESCE(rm.relation,''),
  COALESCE(m.architecture,''), COALESCE(lic.key,''), COALESCE(m.params_total,0), COALESCE(m.params_active,0),
  COALESCE(m.is_moe,FALSE), COALESCE(m.edited,FALSE)`

const pickFrom = ` FROM pick p
 LEFT JOIN queue_rule q ON q.pick_id=p.id
  JOIN revision r ON r.id=p.revision_id
  JOIN repo rp ON rp.id=r.repo_id
  JOIN source src ON src.id=rp.source_id
  JOIN org o ON o.id=rp.owner_id
  LEFT JOIN follow f ON f.repo_id=rp.id
  LEFT JOIN repo_model rm ON rm.repo_id=rp.id
  LEFT JOIN model m ON m.id=rm.model_id
  LEFT JOIN family fam ON fam.id=m.family_id
  LEFT JOIN org mo ON mo.id=fam.org_id
  LEFT JOIN license lic ON lic.id=m.license_id`

func scanPick(sc interface{ Scan(...any) error }) (*Pick, error) {
	var p Pick
	var m Model
	var mid sql.NullInt64
	err := sc.Scan(&p.ID, &p.RevisionID, &p.RepoID, &p.Source, &p.RepoType, &p.Repo, &p.Owner, &p.OwnerRole, &p.Title,
		&p.Revision, &p.Label, &p.Folder, &p.Dest, &p.Status, &p.Error, &p.ArchiveOnly, &p.RequestedBy, &p.CreatedAt,
		&p.UpdatedAt, &p.FinishedAt, &p.Page, &p.Gated, &p.Priority, &p.Position, &p.Paused, &p.Torrent, &p.Follow, &p.FollowRef, &p.LatestRef, &p.CheckedAt,
		&p.TotalBytes, &p.DoneBytes, &p.FileCount, &p.DoneFiles, &p.RepoFiles,
		&mid, &m.Name, &m.Family, &m.Org, &m.Relation, &m.Architecture, &m.License, &m.ParamsTotal, &m.ParamsActive,
		&m.MoE, &m.Edited)
	if err != nil {
		return nil, err
	}
	if mid.Valid {
		m.ID = mid.Int64
		p.Model = &m
	}
	return &p, nil
}

func (s *Store) ListPicks(ctx context.Context) ([]*Pick, error) {
	return s.listPicks(ctx, " ORDER BY p.id DESC")
}
func (s *Store) MirrorPicks(ctx context.Context, kind, repo, rev string) ([]*Pick, error) {
	if rev == "main" {
		rev = ""
	}
	return s.listPicks(ctx, ` WHERE p.status='done' AND src.name='hf' AND rp.repo_type=? AND rp.ext_id=? AND (r.ref=? OR CAST(? AS TEXT)='') ORDER BY p.id DESC LIMIT 1`, kind, repo, rev, rev)
}
func (s *Store) RunningPicks(ctx context.Context) ([]*Pick, error) {
	return s.listPicks(ctx, " WHERE p.status='running'")
}
func (s *Store) listPicks(ctx context.Context, suffix string, args ...any) ([]*Pick, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT `+pickCols+pickFrom+suffix, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Pick
	for rows.Next() {
		p, err := scanPick(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

var ErrNoPick = errors.New("no such item")

func (s *Store) GetPick(ctx context.Context, id int64) (*Pick, error) {
	p, err := scanPick(s.db.QueryRowContext(ctx, `SELECT `+pickCols+pickFrom+` WHERE p.id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoPick
	}
	if err != nil {
		return nil, err
	}
	if err = s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT description FROM revision_notes WHERE revision_id=?),'')`, p.RevisionID).Scan(&p.Description); err != nil {
		return nil, err
	}
	p.Files, err = s.PickFiles(ctx, id)
	return p, err
}

func (s *Store) PickFiles(ctx context.Context, id int64) ([]PickFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT d.path, rf.url, rf.size, rf.sha256, rf.git_oid, COALESCE(d.sha256,''), d.status, d.error, COALESCE((SELECT transport FROM delivery x WHERE x.pick_id=d.pick_id AND x.path=d.path),''),
 NOT COALESCE((SELECT c.ok FROM blob_check c WHERE c.sha256=d.sha256 ORDER BY c.checked_at DESC LIMIT 1),TRUE)
	  FROM download d JOIN revision_file rf ON rf.revision_id=d.revision_id AND rf.path=d.path
	  WHERE d.pick_id=?`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []PickFile
	for rows.Next() {
		var f PickFile
		if err := rows.Scan(&f.Path, &f.URL, &f.Size, &f.SHA256, &f.GitOID, &f.Blob, &f.Status, &f.Error, &f.Transport, &f.Corrupt); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	// byte order, as SQLite gave it: Postgres would sort by the cluster's collation
	slices.SortFunc(out, func(a, b PickFile) int { return strings.Compare(a.Path, b.Path) })
	return out, rows.Err()
}

// RevisionFiles is every file upstream lists for a revision.
func (s *Store) RevisionFiles(ctx context.Context, revID int64) ([]RevFile, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT path, size, sha256, git_oid, url FROM revision_file WHERE revision_id=?`, revID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RevFile
	for rows.Next() {
		var f RevFile
		if err := rows.Scan(&f.Path, &f.Size, &f.SHA256, &f.GitOID, &f.URL); err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	slices.SortFunc(out, func(a, b RevFile) int { return strings.Compare(a.Path, b.Path) })
	return out, rows.Err()
}

// ExistingPick is the pick of a revision that is not cancelled, or 0.
func (s *Store) ExistingPick(ctx context.Context, revID int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT id FROM pick WHERE revision_id=? AND status != 'cancelled'`, revID).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return n, err
}

func (s *Store) CreatePick(ctx context.Context, revID int64, folder, dest, by string, archiveOnly bool, paths []string) (int64, error) {
	return s.CreateWithPlan(ctx, revID, folder, dest, by, archiveOnly, paths, "")
}
func (s *Store) CreateWithPlan(ctx context.Context, revID int64, folder, dest, by string, archiveOnly bool, paths []string, plan string) (int64, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	t := now()
	var pid int64
	if err := tx.QueryRowContext(ctx, `INSERT INTO pick (revision_id, folder, dest, status, archive_only, requested_by, created_at, updated_at)
	  VALUES (?,?,?,'queued',?,?,?,?) RETURNING id`, revID, folder, dest, archiveOnly, by, t, t).Scan(&pid); err != nil {
		if isUnique(err) {
			return 0, fmt.Errorf("this revision is already in the list")
		}
		return 0, err
	}
	for _, p := range paths {
		if _, err := tx.ExecContext(ctx, `INSERT INTO download (pick_id, revision_id, path) VALUES (?,?,?)`, pid, revID, p); err != nil {
			return 0, fmt.Errorf("%s: %w", p, err)
		}
	}
	if plan != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO torrent_plan(pick_id,descriptor) VALUES (?,?)`, pid, plan); err != nil {
			return 0, err
		}
	}
	return pid, tx.Commit()
}

func (s *Store) TorrentPlan(ctx context.Context, id int64) (string, error) {
	var plan string
	err := s.db.QueryRowContext(ctx, `SELECT descriptor FROM torrent_plan WHERE pick_id=?`, id).Scan(&plan)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return plan, err
}

// NextQueued respects manual order within a priority and source.
func (s *Store) NextQueued(ctx context.Context, source string) (*Pick, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT p.id `+pickFrom+` WHERE p.status='queued' AND src.name=? AND NOT COALESCE(q.paused,FALSE) ORDER BY COALESCE(q.priority,0) DESC,COALESCE(q.position,p.id),p.id LIMIT 1`, source).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return s.GetPick(ctx, n)
}

// Transition only if the queued item was not cancelled or claimed in the meantime.
func (s *Store) FromQueue(ctx context.Context, id int64, status string) (bool, error) {
	query := `UPDATE pick SET status=?,updated_at=?,error='' WHERE id=? AND status='queued'`
	if status == "running" {
		query += ` AND NOT EXISTS(SELECT 1 FROM queue_rule q WHERE q.pick_id=pick.id AND q.paused)`
	}
	res, err := s.db.ExecContext(ctx, query, status, now(), id)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func (s *Store) SetStatus(ctx context.Context, id int64, status, msg string) error {
	fin := ""
	if status == "done" || status == "failed" || status == "cancelled" {
		fin = now()
	}
	_, err := s.db.ExecContext(ctx, `UPDATE pick SET status=?, error=?, updated_at=?, finished_at=? WHERE id=?`,
		status, msg, now(), fin, id)
	return err
}

// Requeue moves a finished, failed or cancelled pick back to the queue; failed files retry.
func (s *Store) Requeue(ctx context.Context, id int64, direct bool) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `UPDATE pick SET status='queued', error='', updated_at=? WHERE id=? AND status IN ('failed','cancelled','done')`, now(), id)
	if err != nil {
		if isUnique(err) {
			return fmt.Errorf("another item of this revision is active; edit that one")
		}
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("item %d is not failed, cancelled or done", id)
	}
	if _, err = tx.ExecContext(ctx, `UPDATE queue_rule SET paused=FALSE WHERE pick_id=?`, id); err != nil {
		return err
	}
	if direct {
		if _, err = tx.ExecContext(ctx, `DELETE FROM torrent_plan WHERE pick_id=?`, id); err != nil {
			return err
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE download SET status='pending', error='' WHERE pick_id=? AND status='failed'`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// FileDone records that a file's bytes are in the store under their hash.
func (s *Store) FileDone(ctx context.Context, id int64, path, sha string, size int64) error {
	return s.Delivered(ctx, id, path, sha, size, "")
}
func (s *Store) Delivered(ctx context.Context, id int64, path, sha string, size int64, transport string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO blob (sha256, size, stored_at) VALUES (?,?,?) ON CONFLICT DO NOTHING`, sha, size, now()); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE download SET status='done', error='', sha256=? WHERE pick_id=? AND path=?`, sha, id, path); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO blob_origin(revision_id,path,sha256,transport)
 SELECT revision_id,path,sha256,? FROM download WHERE pick_id=? AND path=? ON CONFLICT DO NOTHING`, transport, id, path); err != nil {
		return err
	}
	if transport != "" {
		if _, err := tx.ExecContext(ctx, `INSERT INTO delivery(pick_id,path,transport) VALUES (?,?,?) ON CONFLICT(pick_id,path) DO UPDATE SET transport=excluded.transport`, id, path, transport); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *Store) FileFailed(ctx context.Context, id int64, path, msg string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE download SET status='failed', error=? WHERE pick_id=? AND path=?`, msg, id, path)
	return err
}

// HasBlob reports whether bytes with this hash are already stored.
func (s *Store) HasBlob(ctx context.Context, sha string) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM blob WHERE sha256=?`, strings.ToLower(sha)).Scan(&n)
	return n > 0, err
}

func (s *Store) FailedCheck(ctx context.Context, sha string) (bool, error) {
	var failed bool
	err := s.db.QueryRowContext(ctx, `SELECT NOT COALESCE((SELECT ok FROM blob_check WHERE sha256=? ORDER BY checked_at DESC LIMIT 1),TRUE)`, sha).Scan(&failed)
	return failed, err
}

func (s *Store) AddCheck(ctx context.Context, sha string, ok bool) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO blob_check (sha256, checked_at, ok) VALUES (?,?,?)
	  ON CONFLICT(sha256, checked_at) DO UPDATE SET ok=excluded.ok`, sha, now(), ok)
	return err
}

// ReplacePickFiles makes paths the pick: files already in it keep their state, new ones start
// pending, the rest are dropped and returned (a dropped done file loses its library link, its
// blob stays). The pick goes back to the queue.
func (s *Store) ReplacePickFiles(ctx context.Context, id int64, paths []string) ([]PickFile, error) {
	cur, err := s.PickFiles(ctx, id)
	if err != nil {
		return nil, err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var revID int64
	if err := tx.QueryRowContext(ctx, `SELECT revision_id FROM pick WHERE id=?`, id).Scan(&revID); err != nil {
		return nil, err
	}
	want := map[string]bool{}
	for _, p := range paths {
		want[p] = true
	}
	have := map[string]bool{}
	var dropped []PickFile
	for _, f := range cur {
		have[f.Path] = true
		if !want[f.Path] {
			dropped = append(dropped, f)
			if _, err := tx.ExecContext(ctx, `DELETE FROM download WHERE pick_id=? AND path=?`, id, f.Path); err != nil {
				return nil, err
			}
		}
	}
	for _, p := range paths {
		if have[p] {
			continue
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO download (pick_id, revision_id, path) VALUES (?,?,?)`, id, revID, p); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	if _, err := tx.ExecContext(ctx, `UPDATE pick SET status='queued', error='', updated_at=?, finished_at='' WHERE id=?`, now(), id); err != nil {
		return nil, err
	}
	return dropped, tx.Commit()
}

func (s *Store) SetArchiveOnly(ctx context.Context, id int64, on bool) error {
	_, err := s.db.ExecContext(ctx, `UPDATE pick SET archive_only=? WHERE id=?`, on, id)
	return err
}

// DeletePick forgets a pick and its downloads. Blobs stay; the caller handles links.
func (s *Store) DeletePick(ctx context.Context, id int64) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM download WHERE pick_id=?`, id); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM pick WHERE id=?`, id); err != nil {
		return err
	}
	return tx.Commit()
}

// PendingBytes is what active picks other than skip still have to fetch, for the space check.
// Files whose bytes are already stored cost nothing.
func (s *Store) PendingBytes(ctx context.Context, skip int64) (int64, error) {
	var n int64
	err := s.db.QueryRowContext(ctx, `SELECT CAST(COALESCE(SUM(rf.size),0) AS BIGINT) FROM download d
	  JOIN pick p ON p.id=d.pick_id
	  JOIN revision_file rf ON rf.revision_id=d.revision_id AND rf.path=d.path
	  WHERE p.status IN ('queued','running') AND d.status != 'done' AND p.id != ?
	    AND (rf.sha256 = '' OR rf.sha256 NOT IN (SELECT sha256 FROM blob))`, skip).Scan(&n)
	return n, err
}

// PartialUsers counts unfinished downloads, other than in pick skip, that fetch these bytes.
func (s *Store) PartialUsers(ctx context.Context, sha string, skip int64) (int, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM download d JOIN revision_file rf ON rf.revision_id=d.revision_id AND rf.path=d.path
	  WHERE rf.sha256=? AND d.status != 'done' AND d.pick_id != ?`, sha, skip).Scan(&n)
	return n, err
}

// ---------------------------------------------------------------- follow

func (s *Store) SetFollow(ctx context.Context, repoID int64, on bool, ref string) error {
	if !on {
		_, err := s.db.ExecContext(ctx, `DELETE FROM follow WHERE repo_id=?`, repoID)
		return err
	}
	_, err := s.db.ExecContext(ctx, `INSERT INTO follow (repo_id, ref) VALUES (?,?) ON CONFLICT(repo_id) DO NOTHING`, repoID, ref)
	return err
}

type Due struct {
	RepoID   int64
	Source   string
	RepoType string
	Repo     string
	Ref      string
}

// DueFollows are followed repos whose last check is older than the cutoff.
func (s *Store) DueFollows(ctx context.Context, olderThan time.Time) ([]Due, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT f.repo_id, src.name, rp.repo_type, rp.ext_id, f.ref FROM follow f
	  JOIN repo rp ON rp.id=f.repo_id JOIN source src ON src.id=rp.source_id
	  WHERE f.checked_at < ?`, olderThan.UTC().Format(time.RFC3339))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Due
	for rows.Next() {
		var d Due
		if err := rows.Scan(&d.RepoID, &d.Source, &d.RepoType, &d.Repo, &d.Ref); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s *Store) SetLatest(ctx context.Context, repoID int64, latest string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE follow SET latest_ref=?, checked_at=? WHERE repo_id=?`, latest, now(), repoID)
	return err
}

// ---------------------------------------------------------------- hardware targets

func (s *Store) Targets(ctx context.Context) ([]fit.Target, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, vram_bytes, ram_bytes FROM hardware_target ORDER BY vram_bytes DESC, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []fit.Target
	for rows.Next() {
		var t fit.Target
		if err := rows.Scan(&t.ID, &t.Name, &t.VRAM, &t.RAM); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func (s *Store) SaveTarget(ctx context.Context, t fit.Target) (int64, error) {
	if strings.TrimSpace(t.Name) == "" || t.VRAM < 0 || t.RAM < 0 {
		return 0, fmt.Errorf("a target needs a name and sizes")
	}
	if t.ID == 0 {
		var n int64
		err := s.db.QueryRowContext(ctx, `INSERT INTO hardware_target (name, vram_bytes, ram_bytes) VALUES (?,?,?) RETURNING id`,
			t.Name, t.VRAM, t.RAM).Scan(&n)
		return n, err
	}
	_, err := s.db.ExecContext(ctx, `UPDATE hardware_target SET name=?, vram_bytes=?, ram_bytes=? WHERE id=?`, t.Name, t.VRAM, t.RAM, t.ID)
	return t.ID, err
}

func (s *Store) DeleteTarget(ctx context.Context, id int64) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM hardware_target WHERE id=?`, id)
	return err
}

// ---------------------------------------------------------------- settings

// Setting returns a stored setting, "" when unset.
func (s *Store) Setting(ctx context.Context, key string) (string, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM setting WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO setting (key, value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}
