package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestScopeMarksMigration checks migration 68 on a database with rows: it marks no
// scope, takes from the rows whether all floors were reached, and calls the pinned
// snapshot ordinary only if the scope rests on exactly that file. Everything else
// stays, up and down.
func TestScopeMarksMigration(t *testing.T) {
	const pin = `UPDATE sync_club SET checkpoint_pinned_at = '2026-12-01'`
	const reached = `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash, reached_at) VALUES ('members.core', 'd', 3, 'h3', '2026-12-01')`
	const ordinary = "sha256:pinned ordinary"
	for _, tc := range []struct {
		name  string
		base  string // path and hash of the base of members.core, or "" for none
		body  string // "" for the checkpoint below
		more  []string
		types string
		all   int // 1: all floors reached
	}{
		{name: "rests on the pinned file", base: "pinned.snap sha256:pinned", more: []string{pin, reached}, types: ordinary, all: 1},
		{name: "rests on a replacement", base: "other.snap sha256:other", more: []string{pin, reached}, all: 1},
		{name: "same path, other hash", base: "pinned.snap sha256:other", more: []string{pin, reached}, all: 1},
		{name: "same hash, other path", base: "other.snap sha256:pinned", more: []string{pin, reached}, all: 1},
		{name: "not started", more: []string{pin, reached}},
		{name: "checkpoint not pinned", base: "pinned.snap sha256:pinned", all: 1},
		{name: "no checkpoint", base: "pinned.snap sha256:pinned", more: []string{pin, `UPDATE sync_club SET checkpoint_body = NULL`}, all: 1},
		{name: "unreadable checkpoint", base: "pinned.snap sha256:pinned", body: "{", more: []string{pin}, all: 1},
		{name: "floor open", base: "pinned.snap sha256:pinned", types: ordinary,
			more: []string{pin, reached, `UPDATE sync_checkpoint_floors SET reached_at = NULL`}},
		{name: "one of two floors open", base: "pinned.snap sha256:pinned", types: ordinary,
			more: []string{pin, reached, `INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES ('members.core', 'e', 1, 'h1')`}},
		// An app version from before migration 37 stored no floors.
		{name: "floor not stored", base: "pinned.snap sha256:pinned", types: ordinary, more: []string{pin}},
		{name: "waits for a rebuild", base: "pinned.snap sha256:pinned", types: ordinary, more: []string{pin, reached,
			`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('members.core', 'd', 'members.core', 'no_base')`}},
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
			if _, err := provider.UpTo(ctx, 67); err != nil {
				t.Fatal(err)
			}
			exec := func(q string, args ...any) {
				t.Helper()
				if _, err := conn.Exec(q, args...); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
			}
			body := tc.body
			if body == "" {
				body = `{"scopes":{"members.core":{"kind":"snapshot","snapshot":{"path":"pinned.snap","hash":"sha256:pinned"},
					"frontiers":{"d":{"seq":3,"hash":"h3"},"self":{"seq":2,"hash":"h2"},"z":{"seq":0,"hash":null}}},
					"finance":{"kind":"streams","snapshot":null,"frontiers":{}}}}`
			}
			exec(`UPDATE sync_device SET device_id = 'self' WHERE id = 1`)
			exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status, checkpoint_body) VALUES (1, 'c', 'TSV', 'r', 'a', x'01', x'02', 'member', ?)`, []byte(body))
			exec(`INSERT INTO sync_scopes (scope, snapshot, hash) VALUES ('finance', 'f.snap', 'sha256:f')`)
			if tc.base != "" {
				exec(`INSERT INTO sync_scopes (scope, snapshot, hash) SELECT 'members.core', substr(?1, 1, instr(?1, ' ') - 1), substr(?1, instr(?1, ' ') + 1)`, tc.base)
			}
			for _, q := range tc.more {
				exec(q)
			}
			text := func(q string) (out string) {
				t.Helper()
				if err := conn.QueryRow(q).Scan(&out); err != nil {
					t.Fatalf("%s: %v", q, err)
				}
				return out
			}
			const old = `SELECT (SELECT group_concat(scope || snapshot || hash || loaded_at) FROM sync_scopes) || '|' || (SELECT COUNT(*) || COUNT(reached_at) FROM sync_checkpoint_floors)`
			before := text(old)

			if _, err := provider.UpTo(ctx, 68); err != nil {
				t.Fatalf("migrate: %v", err)
			}
			if got := text(`SELECT COUNT(*) FROM sync_scope_marks WHERE mark IS NOT NULL`); got != "0" {
				t.Errorf("%s scopes marked by the update", got)
			}
			const all = `SELECT COUNT(*) FROM sync_scope_marks WHERE floors_reached = 1 AND scope = `
			if got := text(all + `'members.core'`); got != fmt.Sprint(tc.all) {
				t.Errorf("all floors reached: %s, want %d", got, tc.all)
			}
			if got := text(all + `'finance'`); got != "1" {
				t.Errorf("scope without a floor: %s, want 1", got)
			}
			if got := text(`SELECT COALESCE(group_concat(hash || ' ' || type), '') FROM sync_pinned_types`); got != tc.types {
				t.Errorf("types %q, want %q", got, tc.types)
			}
			for _, q := range []string{
				`INSERT INTO sync_scope_marks (scope, mark) VALUES ('inventory', 'checked')`,
				`INSERT INTO sync_scope_marks (scope, floors_reached) VALUES ('inventory', 2)`,
				`INSERT INTO sync_pinned_types (scope, hash, type) VALUES ('inventory', 'h', 'unknown')`,
			} {
				if _, err := conn.Exec(q); err == nil {
					t.Errorf("accepted: %s", q)
				}
			}
			if got := text(old); got != before {
				t.Errorf("rows %q after the migration, want %q", got, before)
			}
			if _, err := provider.DownTo(ctx, 67); err != nil {
				t.Fatalf("migrate down: %v", err)
			}
			if got := text(old); got != before {
				t.Errorf("rows %q after down, want %q", got, before)
			}
		})
	}
}
