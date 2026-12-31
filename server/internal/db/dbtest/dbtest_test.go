package dbtest

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// schema lists the objects of the database and the applied migrations.
func schema(t *testing.T, conn *sql.DB) []string {
	t.Helper()
	rows, err := conn.Query(`SELECT type || ' ' || name || ' ' || COALESCE(sql, '') FROM sqlite_master
		UNION ALL SELECT 'migration ' || version_id || ' ' || is_applied FROM goose_db_version ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Every database has the schema db.Open creates, and shares no data with
// another one.
func TestOpen(t *testing.T) {
	ctx, dir := context.Background(), t.TempDir()
	open := func(name string, open func(context.Context, string) (*sql.DB, error)) *sql.DB {
		t.Helper()
		conn, err := open(ctx, filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		return conn
	}
	want, a := schema(t, open("real.db", db.Open)), open("a.db", Open)
	if got := schema(t, a); len(want) == 0 || !slices.Equal(got, want) {
		t.Errorf("schema of the copy = %q, want %q", got, want)
	}
	if _, err := a.Exec(`CREATE TABLE only_in_a (id INTEGER)`); err != nil {
		t.Fatal(err)
	}
	if got := schema(t, open("b.db", Open)); !slices.Equal(got, want) {
		t.Errorf("schema after a change to another copy = %q, want %q", got, want)
	}
	if _, err := Open(ctx, filepath.Join(dir, "a.db")); !errors.Is(err, fs.ErrExist) {
		t.Errorf("open over an existing file: %v, want ErrExist", err)
	}
}
