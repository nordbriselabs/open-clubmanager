package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestRebuildMarksMigration checks migration 31: existing purge list entries
// keep all their values and get not_received 0 and an empty comparison; the
// comparison takes only the documented values.
func TestRebuildMarksMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 30); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_purge_list (source, tbl, pk, scope, author, hlc, purge_device, row_known, members, suspicious, recorded_at)
		VALUES ('snapshot', 'members', '{"id":"m1"}', 'members.core', 'dev-a', '0194a1b2c3d4-0003', 'dev-w', 1, '[{"id":"m1","known":true}]', 1, '2025-03-01T08:15:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	const cols = `source || '|' || tbl || '|' || pk || '|' || scope || '|' || author || '|' || hlc || '|' || purge_device || '|' ||
		row_known || '|' || members || '|' || suspicious || '|' || recorded_at`
	var before string
	if err := conn.QueryRow(`SELECT ` + cols + ` FROM sync_purge_list`).Scan(&before); err != nil {
		t.Fatal(err)
	}

	if _, err := provider.UpTo(ctx, 31); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var after, order string
	var notReceived int
	if err := conn.QueryRow(`SELECT `+cols+`, not_received, clock_vs_verified FROM sync_purge_list`).Scan(&after, &notReceived, &order); err != nil {
		t.Fatal(err)
	}
	if after != before || notReceived != 0 || order != "" {
		t.Errorf("entry after migration: %s, not received %d, order %q; before: %s", after, notReceived, order, before)
	}
	for _, v := range []string{"newer", "older", "unknown"} {
		if _, err := conn.Exec(`UPDATE sync_purge_list SET clock_vs_verified = ?`, v); err != nil {
			t.Errorf("%s refused: %v", v, err)
		}
	}
	if _, err := conn.Exec(`UPDATE sync_purge_list SET clock_vs_verified = 'later'`); err == nil {
		t.Error("an undocumented comparison was stored")
	}
	if _, err := conn.Exec(`INSERT INTO sync_rebuild_marks (scope, marks) VALUES ('members.core', '[]')`); err != nil {
		t.Errorf("copy without a verified state: %v", err)
	}
}
