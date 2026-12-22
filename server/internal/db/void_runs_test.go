package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestVoidRunsMigration checks migration 46: every quarantine is due to be
// checked once more with its failures, position and hash kept, and other
// streams stay as they are.
func TestVoidRunsMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 45); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_streams (device_id, scope, seq, hash, status, failures, detail, own_checked) VALUES
		('dev-a', 'finance', 7, 'ha', 'ok', 0, '', 1), ('dev-b', 'finance', 3, 'hb', 'quarantined', 3, 'no rw', 0), ('dev-c', 'finance', 0, NULL, 'waiting', 1, 'retrying', 0),
		('dev-d', 'finance', 1, 'hd', 'quarantined', 0, 'fork', 0), ('dev-e', 'finance', 2, 'he', 'quarantined', 0, 'fork', 0)`); err != nil {
		t.Fatal(err)
	}
	// A fork the stream's own device proved stays a reason to stop; a floor
	// without one does not.
	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, fork_seen_at, base_fork_seq, base_fork_author) VALUES
		('finance', 'dev-b', 4, 'h', NULL, NULL, NULL), ('finance', 'dev-d', 2, 'h', '2026-12-01', NULL, NULL), ('finance', 'dev-e', 4, 'h', NULL, 3, 'dev-a')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 46); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const state = `SELECT group_concat(device_id || ':' || seq || ':' || COALESCE(hash, '') || ':' || status || ':' || failures || ':' || detail || ':' || own_checked) FROM (SELECT * FROM sync_streams ORDER BY device_id)`
	const want = "dev-a:7:ha:ok:0::1,dev-b:3:hb:waiting:3:no rw:0,dev-c:0::waiting:1:retrying:0,dev-d:1:hd:quarantined:0:fork:0,dev-e:2:he:quarantined:0:fork:0"
	var got string
	if err := conn.QueryRow(state).Scan(&got); err != nil || got != want {
		t.Errorf("after the migration: %q, %v", got, err)
	}
	for _, q := range []string{
		`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, last_hash, causes) VALUES ('d', 'finance', 0, 1, 'h', '[]')`,
		`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, last_hash, causes) VALUES ('d', 'finance', 3, 2, 'h', '[]')`,
	} {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	if _, err := provider.DownTo(ctx, 45); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(state).Scan(&got); err != nil || got != want {
		t.Errorf("after down: %q, %v", got, err)
	}
}
