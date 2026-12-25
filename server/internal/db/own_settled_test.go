package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestOwnSettledMigration checks migration 53: every own stream is due to be
// settled, and nothing else about any stream changes, up and down.
func TestOwnSettledMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 52); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash, status, failures, detail, own_checked, snapshot_owed) VALUES
		('own', 'finance', 7, 'h7', 'ok', 0, '', 1, 1), ('own', 'members.core', 2, 'h2', 'ok', 0, '', 0, 0), ('dev-b', 'finance', 3, 'h3', 'quarantined', 3, 'x', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	state := func() (out string) {
		t.Helper()
		if err := conn.QueryRow(`SELECT group_concat(device_id || ':' || seq || ':' || hash || ':' || status || ':' || failures || ':' || detail || ':' || own_checked || ':' || snapshot_owed)
			FROM (SELECT * FROM sync_streams ORDER BY hash)`).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	const want = "own:2:h2:ok:0::0:0,dev-b:3:h3:quarantined:3:x:0:0,own:7:h7:ok:0::0:1"
	if _, err := provider.UpTo(ctx, 53); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	if got := state(); got != want {
		t.Errorf("after the migration: %s", got)
	}
	var settled int
	if err := conn.QueryRow(`SELECT SUM(settled_seq) FROM sync_streams`).Scan(&settled); err != nil || settled != 0 {
		t.Errorf("settled_seq adds up to %d, %v", settled, err)
	}
	if _, err := provider.DownTo(ctx, 52); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if got := state(); got != want {
		t.Errorf("after down: %s", got)
	}
}
