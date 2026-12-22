package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestBranchRecheckMigration checks migration 45: a branch of the access
// list left before the update is due to be checked, a version only seen as a
// competitor is not, and a pending rebuild after a revocation stays one.
func TestBranchRecheckMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 44); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at, left_at) VALUES ('left', 4, x'01', x'02', '2026-12-01T00:00:00.000Z', '2026-12-02T00:00:00.000Z')`,
		`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('seen', 4, x'03', x'04')`,
		`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-b', 'members.core', 'no_base')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := provider.UpTo(ctx, 45); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	var got string
	const state = `SELECT (SELECT group_concat(hash || ':' || COALESCE(recheck, 'none') || ':' || COALESCE(left_at, '')) FROM (SELECT * FROM sync_acl_branches ORDER BY hash))
		|| '|' || (SELECT device_id || ':' || acl_branch FROM sync_rebuild_pending)`
	if err := conn.QueryRow(state).Scan(&got); err != nil || got != "left:due:2026-12-02T00:00:00.000Z,seen:none:|dev-b:0" {
		t.Errorf("after the migration: %q, %v", got, err)
	}
	for _, q := range []string{
		`UPDATE sync_acl_branches SET recheck = 'other'`,
		`UPDATE sync_rebuild_pending SET acl_branch = 2`,
	} {
		if _, err := conn.Exec(q); err == nil {
			t.Errorf("accepted: %s", q)
		}
	}
	if _, err := provider.DownTo(ctx, 44); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if err := conn.QueryRow(`SELECT group_concat(hash) FROM (SELECT hash FROM sync_acl_branches ORDER BY hash)`).Scan(&got); err != nil || got != "left,seen" {
		t.Errorf("after down: %q, %v", got, err)
	}
}
