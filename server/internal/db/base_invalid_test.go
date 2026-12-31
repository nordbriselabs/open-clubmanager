package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestBaseInvalidMigration checks migration 64: it adds a table and leaves the
// recorded void segments and the bases as they are, both ways.
func TestBaseInvalidMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 63); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sync_scopes (scope, snapshot, hash, loaded_at, accepted) VALUES ('finance', 'snapshots/finance/1/a.snap', 'h', '2026-12-01', 'accepted')`,
		`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, last_hash, causes) VALUES ('d', 'finance', 2, 3, 'h3', '[]')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(when string) {
		t.Helper()
		const want = "snapshots/finance/1/a.snap h 2026-12-01 accepted; d 2-3 h3"
		var got string
		if err := conn.QueryRow(`SELECT s.snapshot || ' ' || s.hash || ' ' || s.loaded_at || ' ' || s.accepted || '; ' || v.device_id || ' ' || v.first_seq || '-' || v.last_seq || ' ' || v.last_hash
			FROM sync_scopes s JOIN sync_void_runs v ON v.scope = s.scope`).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", when, got, err, want)
		}
	}
	if _, err := provider.UpTo(ctx, 64); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration")
	const insert = `INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES ('finance', ?, 'd', ?)`
	for _, base := range []string{"h", "other"} {
		if _, err := conn.Exec(insert, base, 2); err != nil {
			t.Errorf("base %s: %v", base, err)
		}
	}
	if _, err := conn.Exec(insert, "h", 0); err == nil {
		t.Error("seq 0 accepted")
	}
	if _, err := provider.DownTo(ctx, 63); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down")
}
