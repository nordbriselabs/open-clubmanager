package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestSnapshotVerdictsMigration checks migration 70: it adds an empty table that takes
// only a verdict with what belongs to it, and leaves the bases as they are, both ways.
func TestSnapshotVerdictsMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 69); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_scopes (scope, snapshot, hash, loaded_at, accepted) VALUES ('finance', 'snapshots/finance/1/a.snap', 'h', '2026-12-01', 'accepted')`); err != nil {
		t.Fatal(err)
	}
	check := func(when string) {
		t.Helper()
		var got string
		if err := conn.QueryRow(`SELECT snapshot || ' ' || hash || ' ' || loaded_at || ' ' || accepted FROM sync_scopes`).Scan(&got); err != nil ||
			got != "snapshots/finance/1/a.snap h 2026-12-01 accepted" {
			t.Errorf("%s: %q, %v", when, got, err)
		}
	}
	if _, err := provider.UpTo(ctx, 70); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	check("after the migration")
	for _, tc := range []struct {
		name, hash, verdict, segments string
		gap                           int
		ok                            bool
	}{
		{name: "complete", hash: "a", verdict: "complete", segments: "[]", ok: true},
		{name: "lacking", hash: "b", verdict: "lacking", segments: `[{"d":"x","s":1,"h":"h"}]`, ok: true},
		{name: "lacking with a gap", hash: "c", verdict: "lacking", segments: `[{"d":"x","s":1,"h":"h"}]`, gap: 1, ok: true},
		{name: "the same file again", hash: "a", verdict: "complete", segments: "[]"},
		{name: "open", hash: "d", verdict: "open", segments: "[]"},
		{name: "lacking without segments", hash: "d", verdict: "lacking", segments: "[]"},
		{name: "complete with segments", hash: "d", verdict: "complete", segments: `[{"d":"x","s":1,"h":"h"}]`},
		{name: "complete with a gap", hash: "d", verdict: "complete", segments: "[]", gap: 1},
		{name: "no JSON", hash: "d", verdict: "lacking", segments: "x"},
	} {
		_, err := conn.Exec(`INSERT INTO sync_snapshot_verdicts (hash, acl_head, scope, path, verdict, gap, segments) VALUES (?, 'v', 'finance', 'p', ?, ?, ?)`,
			tc.hash, tc.verdict, tc.gap, tc.segments)
		if (err == nil) != tc.ok {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	if _, err := provider.DownTo(ctx, 69); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	check("after down")
}
