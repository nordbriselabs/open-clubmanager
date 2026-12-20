package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestCheckpointFloorsMigration checks migration 37: existing sync state is
// untouched, a floor needs its seq above 0 and a hash, one row per scope and
// stream, base, reached time and fork are optional, and a floor with a fork
// is never reached.
func TestCheckpointFloorsMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 36); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-b', 'members.core', 'no_base')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 37); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var pending string
	if err := conn.QueryRow(`SELECT scope || '|' || device_id || '|' || reason FROM sync_rebuild_pending`).Scan(&pending); err != nil ||
		pending != "finance|dev-b|no_base" {
		t.Errorf("pending rebuild after migration: %q, %v", pending, err)
	}

	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES ('members.core', 'dev-b', 3, 'sha256:x')`); err != nil {
		t.Errorf("floor without base and reached time: %v", err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_seq, fork_seen_at) VALUES ('finance', 'dev-b', 2, 'sha256:x', 3, 't')`); err != nil {
		t.Errorf("floor with a fork: %v", err)
	}
	for name, q := range map[string]string{
		"seq 0":        `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES ('finance', 'dev-b', 0, 'sha256:x')`,
		"without hash": `INSERT INTO sync_checkpoint_floors (scope, device_id, seq) VALUES ('finance', 'dev-b', 2)`,
		"second row":   `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES ('members.core', 'dev-b', 4, 'sha256:y')`,
		"reached fork": `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, reached_at, fork_seen_at) VALUES ('inventory', 'dev-b', 2, 'sha256:x', 't', 't')`,
	} {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	if _, err := provider.DownTo(ctx, 36); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'sync_checkpoint_floors'`).Scan(&n); err != nil || n != 0 {
		t.Errorf("table left after down: %d, %v", n, err)
	}
}
