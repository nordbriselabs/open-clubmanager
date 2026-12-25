package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestRebuildUncheckedMigration checks migration 54: a scope pending for a
// branch left is unchecked, one pending for a revocation makes the check due
// again, and nothing else changes, up and down.
func TestRebuildUncheckedMigration(t *testing.T) {
	const (
		branch     = `INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason, acl_branch) VALUES ('finance', 'dev-b', 'finance', 'no_base', 1)`
		revocation = `INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, cutoff_seq, reason) VALUES ('inventory', 'dev-c', 'inventory', 2, 'no_base')`
	)
	for _, tc := range []struct {
		name    string
		pending []string
		want    string
		// unchecked lists the scopes that are.
		unchecked string
	}{
		{"nothing pending", nil, "left:done,seen:none|", ""},
		{"branch left", []string{branch}, "left:done,seen:none|finance:dev-b:0:1", "finance"},
		{"revocation too", []string{branch, revocation}, "left:due,seen:none|finance:dev-b:0:1,inventory:dev-c:2:0", "finance"},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			if _, err := provider.UpTo(ctx, 53); err != nil {
				t.Fatal(err)
			}
			for _, q := range append([]string{
				`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck) VALUES ('left', 4, x'01', x'02', '2026-12-02T00:00:00.000Z', 'done')`,
				`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('seen', 4, x'03', x'04')`,
			}, tc.pending...) {
				if _, err := conn.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			state := func() (out string) {
				t.Helper()
				if err := conn.QueryRow(`SELECT (SELECT group_concat(hash || ':' || COALESCE(recheck, 'none')) FROM (SELECT * FROM sync_acl_branches ORDER BY hash))
					|| '|' || COALESCE((SELECT group_concat(scope || ':' || device_id || ':' || COALESCE(cutoff_seq, 0) || ':' || acl_branch)
					FROM (SELECT * FROM sync_rebuild_pending ORDER BY scope)), '')`).Scan(&out); err != nil {
					t.Fatal(err)
				}
				return out
			}
			if _, err := provider.UpTo(ctx, 54); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if got := state(); got != tc.want {
				t.Errorf("after the migration: %s, want %s", got, tc.want)
			}
			var unchecked string
			if err := conn.QueryRow(`SELECT COALESCE(group_concat(scope), '') FROM sync_rebuild_pending WHERE unchecked = 1`).Scan(&unchecked); err != nil || unchecked != tc.unchecked {
				t.Errorf("unchecked %q, %v", unchecked, err)
			}
			if _, err := provider.DownTo(ctx, 53); err != nil {
				t.Fatalf("migrate down: %v", err)
			}
			if got := state(); got != tc.want {
				t.Errorf("after down: %s", got)
			}
		})
	}
}
