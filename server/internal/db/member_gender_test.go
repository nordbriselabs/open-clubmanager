package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestMemberGenderMigration checks migration 21: existing members, live and
// tombstoned, keep all their values and get no gender (no statement); the
// column then takes the values the app writes.
func TestMemberGenderMigration(t *testing.T) {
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
	if _, err := provider.UpTo(ctx, 20); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO members (id, number, first_name, last_name, birthday, comment, created_at, updated_at)
		VALUES ('m1', 1, 'Erika', 'Musterfrau', '1980-04-01T00:00:00.000Z', 'Kasse', '2025-01-15T10:00:00.000Z', '2025-02-20T18:30:00.000Z')`)
	mustExec(`INSERT INTO members (id, number, first_name, last_name, updated_at, deleted_at)
		VALUES ('m2', 2, 'Max', 'Mustermann', '2025-04-02T12:00:00.000Z', '2025-04-02T12:00:00.000Z')`)
	const cols = `id || '|' || number || '|' || first_name || '|' || last_name || '|' || IFNULL(birthday, '-') || '|' ||
		IFNULL(comment, '-') || '|' || created_at || '|' || updated_at || '|' || IFNULL(deleted_at, '-')`
	read := func() []string {
		t.Helper()
		rows, err := conn.Query(`SELECT ` + cols + ` FROM members ORDER BY id`)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	before := read()

	if _, err := provider.UpTo(ctx, 21); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	after := read()
	if len(after) != 2 || after[0] != before[0] || after[1] != before[1] {
		t.Errorf("members changed by the migration:\nbefore %q\nafter  %q", before, after)
	}
	var withGender int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM members WHERE gender IS NOT NULL`).Scan(&withGender); err != nil || withGender != 0 {
		t.Errorf("existing members with a gender: %d, %v", withGender, err)
	}
	for _, g := range []string{"female", "male", "diverse"} {
		mustExec(`UPDATE members SET gender = ? WHERE id = 'm1'`, g)
	}

	if _, err := provider.DownTo(ctx, 20); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	if got := read(); len(got) != 2 || got[0] != before[0] || got[1] != before[1] {
		t.Errorf("members changed by the down migration: %q", got)
	}
}
