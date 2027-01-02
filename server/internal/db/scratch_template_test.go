package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func openTestScratch(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := OpenScratch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// rowsOf returns the rows of a query as text.
func rowsOf(t *testing.T, conn *sql.DB, q string) []string {
	t.Helper()
	rows, err := conn.Query(q)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for rows.Next() {
		vals, ptrs := make([]any, len(cols)), make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		line := ""
		for i, v := range vals {
			if cols[i] == "tstamp" {
				continue // when goose applied the migration
			}
			line += fmt.Sprintf("%s=%v ", cols[i], v)
		}
		out = append(out, line)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// The migrations run at most once per process, also when several databases are
// opened at the same time.
func TestOpenScratchMigratesOnce(t *testing.T) {
	var runs atomic.Int32
	orig := migrationSource
	replaceHook(t, &migrationSource, func() (fs.FS, error) {
		runs.Add(1)
		return orig()
	})
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			conn, err := OpenScratch(context.Background())
			if err != nil {
				t.Error(err)
				return
			}
			defer conn.Close()
			if _, err := conn.Exec(`CREATE TABLE mine (x); INSERT INTO mine VALUES (?)`, i); err != nil {
				t.Errorf("not a database of its own: %v", err)
			}
		})
	}
	wg.Wait()
	if n := runs.Load(); n > 1 {
		t.Errorf("migrated %d times", n)
	}
}

// A scratch database equals a freshly migrated one: the same tables, indexes and
// triggers, and the same rows created by migrations.
func TestOpenScratchEqualsMigrated(t *testing.T) {
	fresh, err := newScratchConn()
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if err := migrateScratch(context.Background(), fresh); err != nil {
		t.Fatal(err)
	}
	conn := openTestScratch(t)
	equal := func(q string) []string {
		t.Helper()
		got, want := rowsOf(t, conn, q), rowsOf(t, fresh, q)
		if !slices.Equal(got, want) {
			t.Errorf("%s:\n%s\nwant\n%s", q, strings.Join(got, "\n"), strings.Join(want, "\n"))
		}
		return want
	}
	if schema := equal(`SELECT type, name, tbl_name, sql FROM sqlite_schema ORDER BY type, name`); len(schema) < len(SyncedTables) {
		t.Fatalf("only %d schema entries", len(schema))
	}
	equal(`PRAGMA user_version`)
	equal(`PRAGMA integrity_check`)
	tables, err := fresh.Query(`SELECT name FROM sqlite_schema WHERE type = 'table'`)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for tables.Next() {
		var name string
		if err := tables.Scan(&name); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if err := errors.Join(tables.Err(), tables.Close()); err != nil {
		t.Fatal(err)
	}
	filled := 0
	for _, name := range names {
		if len(equal(`SELECT * FROM "`+name+`"`)) > 0 {
			filled++
		}
	}
	if filled == 0 {
		t.Error("no rows compared, not even the applied migrations")
	}
}

// What is written to one scratch database, decrypted data of a comparison, never
// shows up in one opened later.
func TestOpenScratchNeverSeesOlderData(t *testing.T) {
	first := openTestScratch(t)
	if _, err := first.Exec(`CREATE TABLE secret (x); INSERT INTO secret VALUES ('DE02')`); err != nil {
		t.Fatal(err)
	}
	if got := rowsOf(t, openTestScratch(t), `SELECT name FROM sqlite_schema WHERE name = 'secret'`); len(got) != 0 {
		t.Errorf("found %v", got)
	}
}

// The copy stays in memory with its rollback journal, too, and grows beyond the
// size of the template.
func TestOpenScratchJournalInMemory(t *testing.T) {
	conn := openTestScratch(t)
	if got := rowsOf(t, conn, `PRAGMA journal_mode`); !slices.Equal(got, []string{"journal_mode=memory "}) {
		t.Errorf("journal %v", got)
	}
	if _, err := conn.Exec(`CREATE TABLE big (x)`); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i < 2000)
		INSERT INTO big SELECT zeroblob(10000) FROM n`); err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if got := rowsOf(t, conn, `SELECT COUNT(*) AS n FROM big`); !slices.Equal(got, []string{"n=0 "}) {
		t.Errorf("after the rollback: %v", got)
	}
}

// An error or a canceled context while the template is made is not kept: the next
// call makes it.
func TestScratchTemplateAfterError(t *testing.T) {
	var tpl scratchTemplate
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := tpl.get(canceled); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
	t.Run("no migrations", func(t *testing.T) {
		broken := errors.New("no migrations")
		replaceHook(t, &migrationSource, func() (fs.FS, error) { return nil, broken })
		if _, err := tpl.get(context.Background()); !errors.Is(err, broken) {
			t.Fatalf("broken: %v", err)
		}
	})
	raw, err := tpl.get(context.Background())
	if err != nil || len(raw) == 0 {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
}

func BenchmarkOpenScratch(b *testing.B) {
	for b.Loop() {
		conn, err := OpenScratch(context.Background())
		if err != nil {
			b.Fatal(err)
		}
		conn.Close()
	}
}
