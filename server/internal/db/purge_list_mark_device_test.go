package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestPurgeListMarkDeviceMigration checks migration 30: existing entries
// keep all their values, and an entry of a purge op gets its author as the
// device of the purge's clock.
func TestPurgeListMarkDeviceMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 29); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, row_known, members, suspicious, recorded_at)
		VALUES ('op', 'members', '{"id":"m1"}', 'members.core', 'dev-w', '0194a1b2c3d4-0003', 1, '[{"id":"m1","known":true}]', 1, '2025-03-01T08:15:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	const cols = `source || '|' || tbl || '|' || pk || '|' || scope || '|' || author || '|' || hlc || '|' ||
		row_known || '|' || members || '|' || suspicious || '|' || recorded_at`
	var before string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_purge_list`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 30); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var after, device string
	if err := conn.QueryRow(`SELECT `+cols+`, purge_device FROM sync_purge_list`).Scan(&after, &device); err != nil {
		t.Fatal(err)
	}
	if after != before {
		t.Errorf("entry changed by the migration:\nbefore %q\nafter  %q", before, after)
	}
	if device != "dev-w" {
		t.Errorf("purge device of an op entry: %q, want the author", device)
	}

	if _, err := provider.DownTo(ctx, 29); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	var back string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_purge_list`).Scan(&back); err != nil || back != before {
		t.Errorf("entry after migrating down: %q, %v", back, err)
	}
}
