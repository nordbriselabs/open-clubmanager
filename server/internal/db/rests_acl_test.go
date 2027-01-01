package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestRestsACLMigration checks migration 67: what a state rests on is not known at
// first, the bases are due once more only on a device that knows a version outside its
// access list, and everything else stays, up and down.
func TestRestsACLMigration(t *testing.T) {
	const rows = `finance:a:accepted:{"d":1}|own:{}`
	for _, tc := range []struct {
		name, branch string
		due          int
	}{
		{"no fork known", "v1", 0},
		{"branch seen", "seen", 1},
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
			if _, err := provider.UpTo(ctx, 66); err != nil {
				t.Fatal(err)
			}
			for _, q := range []string{
				`INSERT INTO sync_acl (version, hash, body, sig) VALUES (1, 'v1', x'01', x'02')`,
				`INSERT INTO sync_acl_branches (hash, version, body, sig) VALUES ('` + tc.branch + `', 1, x'01', x'02')`,
				`INSERT INTO sync_scopes (scope, snapshot, hash, accepted, assumed) VALUES ('finance', 'a', 'h', 'accepted', '{"d":1}')`,
				`INSERT INTO sync_own_snapshots (path, scope, hash, assumed) VALUES ('own', 'finance', 'h', '{}')`,
			} {
				if _, err := conn.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			check := func(when string, due int) {
				t.Helper()
				var got string
				var n int
				if err := conn.QueryRow(`SELECT (SELECT scope || ':' || snapshot || ':' || accepted || ':' || assumed FROM sync_scopes)
					|| '|' || (SELECT path || ':' || assumed FROM sync_own_snapshots), (SELECT base_due FROM sync_scopes)`).Scan(&got, &n); err != nil || got != rows || n != due {
					t.Errorf("%s: %s, %d due, %v, want %s, %d due", when, got, n, err, rows, due)
				}
			}
			check("before", 0)
			if _, err := provider.UpTo(ctx, 67); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			check("after the migration", tc.due)
			for _, table := range []string{"sync_scopes", "sync_own_snapshots"} {
				var known int
				if err := conn.QueryRow(`SELECT COUNT(rests_acl) FROM ` + table).Scan(&known); err != nil || known != 0 {
					t.Errorf("%s: %d known, %v", table, known, err)
				}
				if _, err := conn.Exec(`UPDATE ` + table + ` SET rests_acl = 0`); err == nil {
					t.Errorf("%s: rests_acl takes 0, which no version has", table)
				}
			}
			if _, err := provider.DownTo(ctx, 66); err != nil {
				t.Fatalf("migrate down: %v", err)
			}
			check("after down", tc.due)
		})
	}
}
