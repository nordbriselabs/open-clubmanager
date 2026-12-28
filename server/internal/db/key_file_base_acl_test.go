package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestKeyFileBaseACLMigration checks migration 59: attempts from before it stay
// as they are and name no ACL version, both ways.
func TestKeyFileBaseACLMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 58); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_key_files (scope, epoch, recipient, wrapped, base) VALUES
		('finance', 3, 'dev-a', x'0102', 'sha256:base'), ('finance', 3, 'root', x'0304', 'sha256:base'), ('members.core', 2, 'root', x'05', NULL)`); err != nil {
		t.Fatal(err)
	}
	const rows = `SELECT group_concat(line, ';') FROM (SELECT scope || epoch || recipient || hex(wrapped) || COALESCE(base, '-') AS line FROM sync_key_files ORDER BY scope, epoch, recipient)`
	const want = "finance3dev-a0102sha256:base;finance3root0304sha256:base;members.core2root05-"
	check := func(when string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(rows).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v", when, got, err)
		}
	}
	if _, err := provider.UpTo(ctx, 59); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration")
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_key_files WHERE base_acl_version IS NOT NULL OR base_acl_hash IS NOT NULL`).Scan(&n); err != nil || n != 0 {
		t.Errorf("%d rows with a version, %v", n, err)
	}
	if _, err := conn.Exec(`UPDATE sync_key_files SET base_acl_version = 4, base_acl_hash = 'sha256:acl' WHERE epoch = 3`); err != nil {
		t.Error(err)
	}
	if _, err := provider.DownTo(ctx, 58); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down")
}
