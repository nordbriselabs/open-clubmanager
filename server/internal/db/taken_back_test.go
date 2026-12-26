package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestTakenBackMigration checks migration 56: only an own stream with void
// segments whose scope has waiting changes is settled once more, and no change
// that waits gets lost, up and down.
func TestTakenBackMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 55); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO sync_streams (device_id, scope, seq, hash, own_checked, settled_seq) VALUES
			('own', 'members.core', 3, 'h1', 1, 3), ('own', 'finance', 3, 'h2', 1, 3), ('own', 'inventory', 3, 'h3', 1, 3)`,
		`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes) VALUES
			('own', 'members.core', 2, 2, 'p', 'h', '[]'), ('own', 'inventory', 2, 2, 'p', 'h', '[]'), ('other', 'finance', 2, 2, 'p', 'h', '[]')`,
		`INSERT INTO sync_outbox (scope, hlc, op) VALUES ('members.core', '1', '{"t":"members"}'), ('finance', '2', '{"t":"finance_transactions"}')`,
	} {
		if _, err := conn.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	check := func(query, want string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(query).Scan(&got); err != nil || got != want {
			t.Errorf("%s: %q, %v, want %q", query, got, err, want)
		}
	}
	const streams = `SELECT group_concat(scope || ':' || own_checked || ':' || settled_seq) FROM (SELECT * FROM sync_streams ORDER BY scope)`
	const want = "finance:1:3,inventory:1:3,members.core:0:3"
	if _, err := provider.UpTo(ctx, 56); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check(streams, want)
	check(`SELECT group_concat(hlc || ':' || op || ':' || taken_back || ':' || (taken_from IS NULL), ' ') FROM sync_outbox`, `1:{"t":"members"}:0:1 2:{"t":"finance_transactions"}:0:1`)
	if _, err := conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op, taken_back, taken_from) VALUES ('members.core', '3', '{"set":{}}', 3, 2), ('members.core', '4', '{"t":"x"}', 2, 2)`); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.DownTo(ctx, 55); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check(streams, want)
	check(`SELECT group_concat(hlc, ' ') FROM sync_outbox`, "1 2 4")
}
