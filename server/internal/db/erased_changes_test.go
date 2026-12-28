package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestErasedChangesMigration checks migration 61: every note stays as it is, and it is
// open whether its erasure was sent. Down keeps every note too.
func TestErasedChangesMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 60); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_undone_purges (tbl, pk, hlc, scope, own, noted_at) VALUES
		('members', 'm1', '', 'members.core', 1, '2025-03-01'), ('members', 'm1', 'h1', 'members.core', 1, '2025-03-02'),
		('members', 'm2', '', 'members.core', 0, '2025-03-03')`); err != nil {
		t.Fatal(err)
	}
	check := func(when, where string) {
		t.Helper()
		const want = "m1  1 2025-03-01;m1 h1 1 2025-03-02;m2  0 2025-03-03"
		var got string
		if err := conn.QueryRow(`SELECT group_concat(line, ';') FROM (SELECT pk || ' ' || hlc || ' ' || own || ' ' || noted_at AS line
			FROM sync_undone_purges ` + where + ` ORDER BY pk, hlc)`).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", when, got, err, want)
		}
	}
	if _, err := provider.UpTo(ctx, 61); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration", `WHERE sent IS NULL`)
	for _, sent := range []int{0, 1} {
		if _, err := conn.Exec(`UPDATE sync_undone_purges SET sent = ? WHERE hlc = 'h1'`, sent); err != nil {
			t.Errorf("sent = %d: %v", sent, err)
		}
	}
	if _, err := conn.Exec(`UPDATE sync_undone_purges SET sent = 2`); err == nil {
		t.Error("sent = 2 accepted")
	}
	if _, err := conn.Exec(`INSERT INTO sync_erased_changes (tbl, pk, purge_hlc, hlc) VALUES ('members', 'm1', 'h1', 'c1'), ('members', 'm1', 'h1', 'c2')`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 60); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down", "")
}
