package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestOwnSnapshotsMigration checks migration 47: a base from before it stays
// as it is and counts as not known, both ways.
func TestOwnSnapshotsMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 46); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_scopes (scope, snapshot, hash, loaded_at) VALUES ('finance', 'snapshots/finance/1/a.snap', 'h', '2026-12-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 47); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var got string
	if err := conn.QueryRow(`SELECT snapshot || hash || loaded_at || (accepted IS NULL) || (frontiers IS NULL) FROM sync_scopes`).Scan(&got); err != nil ||
		got != "snapshots/finance/1/a.snaph2026-12-0111" {
		t.Errorf("after the migration: %q, %v", got, err)
	}
	if _, err := conn.Exec(`UPDATE sync_scopes SET accepted = 'other'`); err == nil {
		t.Error("accepted an unknown value")
	}
	if _, err := conn.Exec(`UPDATE sync_scopes SET accepted = 'own', frontiers = '{}'`); err != nil {
		t.Error(err)
	}
	if _, err := provider.DownTo(ctx, 46); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT snapshot || hash || loaded_at FROM sync_scopes`).Scan(&got); err != nil || got != "snapshots/finance/1/a.snaph2026-12-01" {
		t.Errorf("after down: %q, %v", got, err)
	}
}
