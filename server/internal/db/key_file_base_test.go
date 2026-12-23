package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestKeyFileBaseMigration checks migration 49: key files from before it stay
// as they are and have no base, both ways.
func TestKeyFileBaseMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations, _ := fs.Sub(embedMigrations, "migrations")
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 48); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_key_files (scope, epoch, recipient, wrapped) VALUES
		('finance', 3, 'dev-a', x'0102'), ('finance', 3, 'root', x'0304'), ('members.core', 2, 'root', x'05')`); err != nil {
		t.Fatal(err)
	}
	const rows = `SELECT group_concat(line, ';') FROM (SELECT scope || epoch || recipient || hex(wrapped) AS line FROM sync_key_files ORDER BY scope, epoch, recipient)`
	const want = "finance3dev-a0102;finance3root0304;members.core2root05"
	check := func(when string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(rows).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v", when, got, err)
		}
	}
	if _, err := provider.UpTo(ctx, 49); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration")
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_key_files WHERE base IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d rows with a base, %v", n, err)
	}
	if _, err := conn.Exec(`UPDATE sync_key_files SET base = 'sha256:base' WHERE epoch = 3`); err != nil {
		t.Error(err)
	}
	if _, err := provider.DownTo(ctx, 48); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down")
}
