package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestScopeBaseDueMigration checks migration 65: the bases are due only on a device
// that knows a version outside its access list. Everything else stays, up and down.
func TestScopeBaseDueMigration(t *testing.T) {
	const bases = `finance:a:accepted:{"d":1},inventory:b:proven:{},members.bank:c:none:none,members.core:d:own:{"d":2}|own:{}`
	const inChain = `INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('v1', 1, x'01', x'02')`
	for _, tc := range []struct {
		name, branch string
		due          int
	}{
		{"no fork known", "", 0},
		{"only a version of the chain", inChain, 0},
		{"branch seen", `INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('seen', 1, x'01', x'02')`, 4},
		{"branch left", `INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck) VALUES ('left', 1, x'01', x'02', '2026-12-02T00:00:00.000Z', 'done')`, 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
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
			if _, err := provider.UpTo(ctx, 64); err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{
				`INSERT INTO sync_acl (version, hash, body, sig) VALUES (1, 'v1', x'01', x'02')`,
				`INSERT INTO sync_scopes (scope, snapshot, hash, accepted, assumed) VALUES ('finance', 'a', 'h', 'accepted', '{"d":1}'),
					('inventory', 'b', 'h', 'proven', '{}'), ('members.bank', 'c', 'h', NULL, NULL), ('members.core', 'd', 'h', 'own', '{"d":2}')`,
				`INSERT INTO sync_own_snapshots (path, scope, hash, assumed) VALUES ('own', 'finance', 'h', '{}')`,
				tc.branch,
			} {
				if _, err := conn.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			check := func(when string) {
				t.Helper()
				var got string
				if err := conn.QueryRow(`SELECT (SELECT group_concat(scope || ':' || snapshot || ':' || COALESCE(accepted, 'none') || ':' || COALESCE(assumed, 'none'))
					FROM (SELECT * FROM sync_scopes ORDER BY scope)) || '|' || (SELECT path || ':' || COALESCE(assumed, 'none') FROM sync_own_snapshots)`).Scan(&got); err != nil || got != bases {
					t.Errorf("%s: %s, %v, want %s", when, got, err, bases)
				}
			}
			check("before")
			if _, err := provider.UpTo(ctx, 65); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			check("after the migration")
			var due int
			if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_scopes WHERE base_due = 1`).Scan(&due); err != nil || due != tc.due {
				t.Errorf("%d bases due, %v, want %d", due, err, tc.due)
			}
			if _, err := conn.Exec(`UPDATE sync_scopes SET base_due = 2`); err == nil {
				t.Error("base_due takes any value")
			}
			if _, err := provider.DownTo(ctx, 64); err != nil {
				t.Fatalf("migrate down: %v", err)
			}
			check("after down")
		})
	}
}
