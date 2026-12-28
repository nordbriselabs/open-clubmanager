package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestUndonePurgeHLCMigration checks migration 60: every note stays as it is, with no
// clock, and one row can have several since. Down keeps one note per row.
func TestUndonePurgeHLCMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 59); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_undone_purges (tbl, pk, scope, own, noted_at) VALUES
		('members', 'm1', 'members.core', 1, '2025-03-01'), ('members', 'm2', 'members.core', 0, '2025-03-02'),
		('member_contacts', 'm1', 'members.contact', 1, '2025-03-03')`); err != nil {
		t.Fatal(err)
	}
	check := func(when, query, want string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(`SELECT group_concat(line, ';') FROM (` + query + `)`).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", when, got, err, want)
		}
	}
	const line = `SELECT tbl || ' ' || pk || ' ' || scope || ' ' || own || ' ' || noted_at`
	if _, err := provider.UpTo(ctx, 60); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	const all = "member_contacts m1 members.contact 1 2025-03-03;members m1 members.core 1 2025-03-01;members m2 members.core 0 2025-03-02"
	check("after the migration", line+` AS line FROM sync_undone_purges WHERE hlc = '' ORDER BY tbl, pk`, all)
	if _, err := conn.Exec(`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, noted_at) VALUES
		('members', 'm1', 'h1', 'members.core', 1, '2025-04-01'), ('members', 'm2', 'h2', 'members.core', 1, '2025-01-01')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 59); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down", line+` AS line FROM sync_undone_purges ORDER BY tbl, pk`,
		"member_contacts m1 members.contact 1 2025-03-03;members m1 members.core 1 2025-03-01;members m2 members.core 1 2025-01-01")
}
