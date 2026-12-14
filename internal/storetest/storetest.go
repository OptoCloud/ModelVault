// Package storetest gives each test a database of its own: a SQLite file in the test's temp
// directory, or, with MODELVAULT_TEST_PG set to a Postgres URL that may create databases, a
// fresh Postgres database that is dropped when the test ends. `make test-pg` sets it.
package storetest

import (
	"context"
	"database/sql"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
)

var n atomic.Int64

// Postgres says whether tests run against Postgres.
func Postgres() string { return env() }

// DSN is a new, empty database for t.
func DSN(t testing.TB) string {
	t.Helper()
	admin := env()
	if admin == "" {
		return filepath.Join(t.TempDir(), "t.db")
	}
	return NewPG(t, admin)
}

// NewPG creates an empty Postgres database through admin and returns its URL.
func NewPG(t testing.TB, admin string) string {
	t.Helper()
	name := fmt.Sprintf("mvtest_%d_%d", time.Now().UnixNano()%1e9, n.Add(1))
	a, err := sql.Open("pgx", admin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Exec(`CREATE DATABASE ` + name); err != nil {
		a.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		a.ExecContext(ctx, `DROP DATABASE IF EXISTS `+name+` WITH (FORCE)`)
		a.Close()
	})
	u, err := url.Parse(admin)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

func env() string { return strings.TrimSpace(os.Getenv("MODELVAULT_TEST_PG")) }
