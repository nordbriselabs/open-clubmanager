package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestScopeOversizeMigration checks migration 73: a scope from before it stays as it is,
// both ways, and is not known to be too large.
func TestScopeOversizeMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 72); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_scopes (scope, snapshot, hash, loaded_at, accepted, assumed, unread, base_due, rests_acl, filled_acl, fill_gap)
		VALUES ('finance', 'a.snap', 'h', '2026-12-01', 'own', '{}', 1, 1, 3, 'acl', 1)`); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(`SELECT scope || snapshot || hash || loaded_at || accepted || assumed || unread || base_due || rests_acl || filled_acl || fill_gap
			FROM sync_scopes`).Scan(&got); err != nil || got != "financea.snaph2026-12-01own{}113acl1" {
			t.Errorf("%s: %q, %v", when, got, err)
		}
	}
	if _, err := provider.UpTo(ctx, 73); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration")
	var unknown bool
	if err := conn.QueryRow(`SELECT oversize_at IS NULL AND oversize_segments = 0 AND oversize_purges = 0 FROM sync_scopes`).Scan(&unknown); err != nil || !unknown {
		t.Errorf("too large after the migration: %v", err)
	}
	if _, err := conn.Exec(`UPDATE sync_scopes SET oversize_segments = -1`); err == nil {
		t.Error("accepted a negative number")
	}
	if _, err := provider.DownTo(ctx, 72); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down")
}
