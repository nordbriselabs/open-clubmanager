package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestBaseInvalidHeadMigration checks migration 72: it keeps every recorded segment, both
// ways, and notes the present version of the access list for it if there is one.
func TestBaseInvalidHeadMigration(t *testing.T) {
	for _, head := range []string{"", "v3"} {
		t.Run("version "+head, func(t *testing.T) {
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
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := conn.Exec(q, args...); err != nil {
					t.Fatal(err)
				}
			}
			want := func(when, q, want string) {
				t.Helper()
				var got string
				if err := conn.QueryRow(q).Scan(&got); err != nil || got != want {
					t.Errorf("%s: %q, %v, want %q", when, got, err, want)
				}
			}
			const plain = `SELECT group_concat(scope || ' ' || base_hash || ' ' || device_id || ' ' || seq, '; ') FROM (SELECT * FROM sync_base_invalid ORDER BY base_hash, seq)`
			const withHead = `SELECT group_concat(base_hash || ' ' || seq || ' ' || acl_head, '; ') FROM (SELECT * FROM sync_base_invalid ORDER BY base_hash, seq, acl_head)`

			if _, err := provider.UpTo(ctx, 71); err != nil {
				t.Fatal(err)
			}
			if head != "" {
				exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, acl_version, acl_hash, status, created_at)
					VALUES (1, 'c', 'TSV Beispiel', 'p', 'r', x'00', x'00', 3, ?, 'member', '2027-01-01')`, head)
			}
			exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES ('finance', 'h', 'd', 2), ('finance', 'other', 'd', 2)`)
			if _, err := provider.UpTo(ctx, 72); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			want("after the migration", plain, "finance h d 2; finance other d 2")
			want("after the migration", withHead, "h 2 "+head+"; other 2 "+head)

			exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq, acl_head) VALUES ('finance', 'h', 'd', 2, 'v4')`)
			if _, err := conn.Exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES ('finance', 'h', 'd', 0)`); err == nil {
				t.Error("seq 0 accepted")
			}
			if _, err := provider.DownTo(ctx, 71); err != nil {
				t.Fatalf("migrate down: %v", err)
			}
			want("after down", plain, "finance h d 2; finance other d 2")
		})
	}
}
