package store

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// Tables in an order where every row's references are copied before it.
var tables = []string{
	"setting", "org", "license", "family", "model", "source", "repo", "repo_model", "tag", "repo_tag",
	"revision", "file_format", "revision_file", "quantization", "aux_kind", "component", "component_file",
	"blob", "blob_check", "pick", "download", "torrent_plan", "delivery", "blob_origin", "queue_rule", "revision_notes", "quarantine", "follow", "hardware_target",
}

// Columns that are flags: 0/1 in SQLite, boolean in Postgres.
var flags = map[string]bool{
	"model.is_moe": true, "model.edited": true, "repo.gated": true, "component.is_copy": true,
	"blob_check.ok": true, "pick.archive_only": true, "queue_rule.paused": true,
}

// Tables whose id is an identity column in Postgres: its counter is moved past the copied ids.
var identity = []string{
	"org", "license", "family", "model", "source", "repo", "tag", "revision", "file_format",
	"quantization", "aux_kind", "component", "pick", "hardware_target",
}

// TableCount is one table after a copy: rows in each database and whether their contents match.
type TableCount struct {
	Table string `json:"table"`
	From  int    `json:"from"`
	To    int    `json:"to"`
	Same  bool   `json:"same"`
}

// Copy moves every row from one database to another, ids included, in one transaction on the
// target, then compares the two table by table. The target must be empty: a copy never merges.
// The source is only read.
func Copy(ctx context.Context, fromDSN, toDSN string) ([]TableCount, error) {
	from, legacy, err := OpenAny(fromDSN)
	if err != nil {
		return nil, fmt.Errorf("from: %w", err)
	}
	defer from.Close()
	if legacy {
		return nil, fmt.Errorf("from: %w", ErrLegacy)
	}
	to, err := openBare(toDSN)
	if err != nil {
		return nil, fmt.Errorf("to: %w", err)
	}
	defer to.Close()
	for _, t := range tables {
		var n int
		if err := to.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM `+t).Scan(&n); err != nil {
			return nil, fmt.Errorf("to: %s: %w", t, err)
		}
		if n > 0 {
			return nil, fmt.Errorf("to: table %s already has %d rows; a copy goes into an empty database only", t, n)
		}
	}

	ttx, err := to.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer ttx.Rollback()
	for _, t := range tables {
		cols, rows, err := readTable(ctx, from, t)
		if err != nil {
			return nil, fmt.Errorf("from: %s: %w", t, err)
		}
		marks := strings.TrimSuffix(strings.Repeat("?,", len(cols)), ",")
		q := `INSERT INTO ` + t + ` (` + strings.Join(cols, ", ") + `) VALUES (` + marks + `)`
		for _, r := range rows {
			for i, c := range cols {
				if flags[t+"."+c] {
					r[i] = asBool(r[i])
				}
			}
			if _, err := ttx.ExecContext(ctx, q, r...); err != nil {
				return nil, fmt.Errorf("to: %s: %w", t, err)
			}
		}
	}
	if to.db.pg {
		for _, t := range identity {
			if _, err := ttx.ExecContext(ctx, `SELECT setval(pg_get_serial_sequence('`+t+`', 'id'), COALESCE((SELECT MAX(id) FROM `+t+`), 0) + 1, false)`); err != nil {
				return nil, fmt.Errorf("to: %s id counter: %w", t, err)
			}
		}
	}
	if err := ttx.Commit(); err != nil {
		return nil, err
	}
	return Compare(ctx, from, to)
}

// Compare reports, table by table, whether two databases hold the same rows.
func Compare(ctx context.Context, a, b *Store) ([]TableCount, error) {
	var out []TableCount
	for _, t := range tables {
		na, ha, err := digest(ctx, a, t)
		if err != nil {
			return nil, err
		}
		nb, hb, err := digest(ctx, b, t)
		if err != nil {
			return nil, err
		}
		out = append(out, TableCount{Table: t, From: na, To: nb, Same: na == nb && ha == hb})
	}
	return out, nil
}

func readTable(ctx context.Context, s *Store, t string) ([]string, [][]any, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT * FROM `+t)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, nil, err
	}
	var out [][]any
	for rows.Next() {
		r := make([]any, len(cols))
		p := make([]any, len(cols))
		for i := range r {
			p[i] = &r[i]
		}
		if err := rows.Scan(p...); err != nil {
			return nil, nil, err
		}
		out = append(out, r)
	}
	return cols, out, rows.Err()
}

// digest is a table's row count and a hash of its rows, each value written the same way
// whichever database it came from, rows sorted so storage order does not matter.
func digest(ctx context.Context, s *Store, t string) (int, string, error) {
	cols, rows, err := readTable(ctx, s, t)
	if err != nil {
		return 0, "", fmt.Errorf("%s: %w", t, err)
	}
	// SELECT * column order is the schema's in both; sort by name anyway, to be sure
	order := make([]int, len(cols))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(x, y int) int { return strings.Compare(cols[x], cols[y]) })
	lines := make([]string, 0, len(rows))
	for _, r := range rows {
		var b strings.Builder
		for _, i := range order {
			v := r[i]
			if flags[t+"."+cols[i]] {
				v = asBool(v)
			}
			b.WriteString(norm(v))
			b.WriteByte(0)
		}
		lines = append(lines, b.String())
	}
	slices.Sort(lines)
	h := sha256.New()
	for _, l := range lines {
		h.Write([]byte(l))
		h.Write([]byte{1})
	}
	return len(rows), hex.EncodeToString(h.Sum(nil)), nil
}

func asBool(v any) any {
	switch x := v.(type) {
	case int64:
		return x != 0
	case bool:
		return x
	}
	return v
}

func norm(v any) string {
	switch x := v.(type) {
	case nil:
		return "\x02null"
	case bool:
		if x {
			return "1"
		}
		return "0"
	case int64:
		return strconv.FormatInt(x, 10)
	case int32:
		return strconv.FormatInt(int64(x), 10)
	case float64:
		return strconv.FormatFloat(x, 'g', -1, 64)
	case float32:
		return strconv.FormatFloat(float64(x), 'g', -1, 32)
	case []byte:
		return string(x)
	case string:
		return x
	}
	return fmt.Sprint(v)
}
