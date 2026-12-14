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
