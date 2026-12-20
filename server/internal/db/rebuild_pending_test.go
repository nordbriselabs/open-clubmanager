package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestRebuildPendingMigration checks migration 36: existing sync state is
// untouched, a pending rebuild needs its cause and reason, the cutoff may be
// absent, and the warning flag takes only 0 and 1.
func TestRebuildPendingMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 35); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_rebuild_marks (scope, marks, recorded_at) VALUES ('members.core', '[]', '2025-03-01T08:15:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 36); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var marks string
	if err := conn.QueryRow(`SELECT scope || '|' || marks || '|' || recorded_at FROM sync_rebuild_marks`).Scan(&marks); err != nil ||
		marks != "members.core|[]|2025-03-01T08:15:00.000Z" {
		t.Errorf("rebuild copy after migration: %q, %v", marks, err)
	}

	if _, err := conn.Exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-b', 'members.core', 'no_base')`); err != nil {
		t.Errorf("pending rebuild without a cutoff: %v", err)
	}
	var warning int
	var since, updated string
	if err := conn.QueryRow(`SELECT security_warning, since, updated_at FROM sync_rebuild_pending WHERE scope = 'finance'`).Scan(&warning, &since, &updated); err != nil {
		t.Fatal(err)
	}
	if warning != 0 || since == "" || updated == "" {
		t.Errorf("defaults: warning %d, since %q, updated %q", warning, since, updated)
	}
	for name, q := range map[string]string{
		"without reason": `INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope) VALUES ('inventory', 'dev-b', 'inventory')`,
		"without device": `INSERT INTO sync_rebuild_pending (scope, cause_scope, reason) VALUES ('inventory', 'inventory', 'no_base')`,
		"other warning":  `INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason, security_warning) VALUES ('inventory', 'dev-b', 'inventory', 'no_base', 2)`,
		"second row":     `INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-c', 'finance', 'no_base')`,
	} {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("%s accepted", name)
		}
	}

	if _, err := provider.DownTo(ctx, 35); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sqlite_master WHERE name = 'sync_rebuild_pending'`).Scan(&warning); err != nil || warning != 0 {
		t.Errorf("table left after down: %d, %v", warning, err)
	}
}
