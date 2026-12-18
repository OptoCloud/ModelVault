package store

import (
	"context"
	"errors"
	"slices"
)

type Origin struct {
	CatalogFile
	Source       string `json:"source"`
	Repo         string `json:"repo"`
	Revision     string `json:"revision"`
	Page         string `json:"page"`
	Title        string `json:"title"`
	Model        string `json:"model"`
	Family       string `json:"family"`
	Description  string `json:"description,omitempty"`
	License      string `json:"license,omitempty"`
	Architecture string `json:"architecture,omitempty"`
}

func (s *Store) Origins(ctx context.Context) ([]Origin, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT src.name,rp.ext_id,r.ref,rp.page_url,rp.title,COALESCE(m.name,''),COALESCE(fam.name,''),
 COALESCE(n.description,''),COALESCE(NULLIF(n.license,''),l.key,''),COALESCE(NULLIF(n.architecture,''),m.architecture,''),
 a.path,b.size,a.sha256,a.transport,f.sha256,f.git_oid,f.url FROM blob_origin a
 JOIN blob b ON b.sha256=a.sha256 JOIN revision_file f ON f.revision_id=a.revision_id AND f.path=a.path
 JOIN revision r ON r.id=a.revision_id JOIN repo rp ON rp.id=r.repo_id JOIN source src ON src.id=rp.source_id
 LEFT JOIN revision_notes n ON n.revision_id=r.id LEFT JOIN repo_model rm ON rm.repo_id=rp.id
 LEFT JOIN model m ON m.id=rm.model_id LEFT JOIN family fam ON fam.id=m.family_id LEFT JOIN license l ON l.id=m.license_id
 ORDER BY rp.ext_id,r.ref,a.path,a.sha256`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Origin{}
	for rows.Next() {
		var o Origin
		if err := rows.Scan(&o.Source, &o.Repo, &o.Revision, &o.Page, &o.Title, &o.Model, &o.Family, &o.Description, &o.License, &o.Architecture, &o.Path, &o.Size, &o.SHA256, &o.Transport, &o.UpstreamSHA256, &o.UpstreamGitOID, &o.URL); err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

type Blob struct {
	SHA256  string `json:"sha256"`
	Size    int64  `json:"size"`
	OK      *bool  `json:"ok"`
	Checked string `json:"checked"`
}

func (s *Store) Blobs(ctx context.Context) ([]Blob, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT b.sha256,b.size,c.ok,COALESCE(c.checked_at,'') FROM blob b LEFT JOIN blob_check c ON c.sha256=b.sha256
 AND c.checked_at=(SELECT MAX(x.checked_at) FROM blob_check x WHERE x.sha256=b.sha256) ORDER BY b.sha256`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Blob{}
	for rows.Next() {
		var b Blob
		if err := rows.Scan(&b.SHA256, &b.Size, &b.OK, &b.Checked); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

type Evidence struct {
	Actual    string `json:"actual"`
	Expected  string `json:"expected"`
	Witness   string `json:"witness"`
	Transport string `json:"transport"`
	Path      string `json:"path"`
	Repo      string `json:"repo"`
	Revision  string `json:"revision"`
	Failed    string `json:"failed"`
	Retry     int64  `json:"retry"`
}

func (s *Store) Quarantine(ctx context.Context, rev int64, e Evidence) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO quarantine(actual,expected,revision_id,path,witness,transport,failed_at) VALUES (?,?,?,?,?,?,?)
 ON CONFLICT(actual,expected,revision_id,path) DO UPDATE SET witness=excluded.witness,transport=excluded.transport,failed_at=excluded.failed_at`, e.Actual, e.Expected, rev, e.Path, e.Witness, e.Transport, now())
	return err
}
func (s *Store) Evidence(ctx context.Context) ([]Evidence, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT q.actual,q.expected,q.witness,q.transport,q.path,rp.ext_id,r.ref,q.failed_at,
 COALESCE((SELECT MAX(p.id) FROM pick p JOIN download d ON d.pick_id=p.id WHERE d.revision_id=q.revision_id AND d.path=q.path AND p.status='failed' AND d.status='failed'),0)
 FROM quarantine q JOIN revision r ON r.id=q.revision_id JOIN repo rp ON rp.id=r.repo_id ORDER BY q.failed_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Evidence{}
	for rows.Next() {
		var e Evidence
		if err := rows.Scan(&e.Actual, &e.Expected, &e.Witness, &e.Transport, &e.Path, &e.Repo, &e.Revision, &e.Failed, &e.Retry); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Store) QueueAction(ctx context.Context, id int64, action string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO queue_rule(pick_id,position) SELECT id,id FROM pick WHERE id=? AND (status='queued' OR (status='running' AND ?='pause'))
 ON CONFLICT(pick_id) DO UPDATE SET position=queue_rule.position`, id, action)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return errors.New("item no longer queued")
	}
	switch action {
	case "pause", "resume":
		_, err = tx.ExecContext(ctx, `UPDATE queue_rule SET paused=? WHERE pick_id=?`, action == "pause", id)
	case "high", "normal", "low":
		_, err = tx.ExecContext(ctx, `UPDATE queue_rule SET priority=? WHERE pick_id=?`, map[string]int{"high": 1, "normal": 0, "low": -1}[action], id)
	case "up", "down":
		rows, e := tx.QueryContext(ctx, `SELECT p.id,COALESCE(q.position,p.id) `+pickFrom+` WHERE p.status='queued' AND NOT COALESCE(q.paused,FALSE)
 AND src.id=(SELECT rp.source_id FROM pick p JOIN revision r ON r.id=p.revision_id JOIN repo rp ON rp.id=r.repo_id WHERE p.id=?)
 AND COALESCE(q.priority,0)=(SELECT priority FROM queue_rule WHERE pick_id=?) ORDER BY COALESCE(q.position,p.id),p.id`, id, id)
		if e != nil {
			return e
		}
		var ids, positions []int64
		for rows.Next() {
			var k, pos int64
			if e = rows.Scan(&k, &pos); e != nil {
				rows.Close()
				return e
			}
			ids = append(ids, k)
			positions = append(positions, pos)
		}
		rows.Close()
		if e = rows.Err(); e != nil {
			return e
		}
		i := slices.Index(ids, id)
		j := i + map[string]int{"up": -1, "down": 1}[action]
		if i < 0 || j < 0 || j >= len(ids) {
			return errors.New("already at the edge of this priority group")
		}
		for _, k := range []int{i, j} {
			if _, e = tx.ExecContext(ctx, `INSERT INTO queue_rule(pick_id,position) VALUES(?,?) ON CONFLICT(pick_id) DO UPDATE SET position=excluded.position`, ids[k], positions[i+j-k]); e != nil {
				return e
			}
		}
	default:
		return errors.New("unknown queue action")
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}
