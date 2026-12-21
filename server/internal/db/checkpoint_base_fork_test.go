package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestCheckpointBaseForkMigration checks migration 38: existing floors are
// untouched, a base fork needs a seq above 0 and the snapshot author, a floor
// with a base fork is never reached, and the down migration keeps the floors.
func TestCheckpointBaseForkMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 37); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_seq, reached_at) VALUES ('members.core', 'dev-b', 3, 'sha256:x', 3, 't')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 38); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var floor string
	if err := conn.QueryRow(`SELECT seq || '|' || hash || '|' || reached_at || '|' || (base_fork_seq IS NULL) FROM sync_checkpoint_floors`).Scan(&floor); err != nil ||
		floor != "3|sha256:x|t|1" {
		t.Errorf("floor after migration: %q, %v", floor, err)
	}

	if _, err := conn.Exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_seq, base_fork_seq, base_fork_author) VALUES ('finance', 'dev-b', 4, 'sha256:x', 3, 4, 'dev-x')`); err != nil {
		t.Errorf("floor with a base fork: %v", err)
	}
	for name, q := range map[string]string{
		"seq 0":          `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_fork_seq, base_fork_author) VALUES ('inventory', 'dev-b', 4, 'sha256:x', 0, 'dev-x')`,
		"without author": `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, base_fork_seq) VALUES ('inventory', 'dev-b', 4, 'sha256:x', 4)`,
		"reached":        `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, reached_at, base_fork_seq, base_fork_author) VALUES ('inventory', 'dev-b', 4, 'sha256:x', 't', 4, 'dev-x')`,
		"marked reached": `UPDATE sync_checkpoint_floors SET reached_at = 't' WHERE scope = 'finance'`,
	} {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	if _, err := provider.DownTo(ctx, 37); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_checkpoint_floors`).Scan(&n); err != nil || n != 2 {
		t.Errorf("%d floors after down, %v", n, err)
	}
	if _, err := conn.Exec(`SELECT base_fork_seq FROM sync_checkpoint_floors`); err == nil {
		t.Error("base_fork_seq left after down")
	}
}
