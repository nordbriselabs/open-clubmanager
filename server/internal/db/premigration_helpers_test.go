package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pressly/goose/v3"
)

// Shared helpers for the pre-migration backup tests.

// writeDBAtVersion creates a database at path migrated up to version and
// stores one synthetic member in it.
func writeDBAtVersion(t *testing.T, path string, version int64) {
	t.Helper()
	ctx := context.Background()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, version); err != nil {
		t.Fatalf("migrate to %d: %v", version, err)
	}
	if _, err := conn.ExecContext(ctx, `INSERT INTO members (id, number, first_name, last_name)
		VALUES ('0190a5c4-0000-7000-8000-000000000001', 1, 'Erika', 'Muster')`); err != nil {
		t.Fatal(err)
	}
}

// previousVersion returns the version of the migration just before the
// newest one. Version numbers may have gaps, so it is not always latest-1.
func previousVersion(t *testing.T) int64 {
	t.Helper()
	entries, err := embedMigrations.ReadDir("migrations")
	if err != nil {
		t.Fatal(err)
	}
	var latest, prev int64
	for _, e := range entries {
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			t.Fatalf("migration %s: %v", e.Name(), err)
		}
		switch {
		case v > latest:
			latest, prev = v, latest
		case v > prev && v < latest:
			prev = v
		}
	}
	if prev == 0 {
		t.Fatalf("need at least two migrations, newest is %d", latest)
	}
	return prev
}

// schemaVersion reads the schema version of the database file at path.
func schemaVersion(t *testing.T, path string) int64 {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var v int64
	if err := conn.QueryRow(`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// preMigrationBackups lists the files in dir whose name contains the
// pre-migration infix, temporary copies included.
func preMigrationBackups(t *testing.T, dir string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		if strings.Contains(e.Name(), preMigrationInfix) {
			out = append(out, e.Name())
		}
	}
	return out
}

// backupName is the file name of a backup of "club.db".
func backupName(version int64, stamp string) string {
	return fmt.Sprintf("club%s%05d-%s.db", preMigrationInfix, version, stamp)
}

// assertNotMigrated checks that the database at path is still at version and
// that Open's error says no migration was attempted.
func assertNotMigrated(t *testing.T, path string, version int64, err error) {
	t.Helper()
	if err == nil {
		t.Fatal("Open succeeded although the backup failed")
	}
	if !strings.Contains(err.Error(), "no migration was attempted") {
		t.Errorf("error %q does not say that no migration was attempted", err)
	}
	if v := schemaVersion(t, path); v != version {
		t.Errorf("database schema version = %d after a failed backup, want %d", v, version)
	}
}

// openForBackup opens the database at path and a migration provider for it,
// for tests that call backupBeforeMigration directly.
func openForBackup(t *testing.T, path string) (*sql.DB, *goose.Provider) {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	conn.SetMaxOpenConns(1)
	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	return conn, provider
}

// replaceHook sets *hook to fn until the test ends.
func replaceHook[T any](t *testing.T, hook *T, fn T) {
	t.Helper()
	orig := *hook
	*hook = fn
	t.Cleanup(func() { *hook = orig })
}

func assertMissing(t *testing.T, names ...string) {
	t.Helper()
	for _, name := range names {
		if _, err := os.Lstat(name); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists: %v", name, err)
		}
	}
}

func assertContent(t *testing.T, name, want string) {
	t.Helper()
	if got, err := os.ReadFile(name); err != nil || string(got) != want {
		t.Errorf("%s changed: %q (%v), want %q", name, got, err, want)
	}
}

// useMigrations makes Open apply the embedded migrations plus extra, keyed by
// file name, until the test ends.
func useMigrations(t *testing.T, extra map[string]string) {
	t.Helper()
	embedded, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	files := fstest.MapFS{}
	entries, err := fs.ReadDir(embedded, ".")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		data, err := fs.ReadFile(embedded, e.Name())
		if err != nil {
			t.Fatal(err)
		}
		files[e.Name()] = &fstest.MapFile{Data: data}
	}
	for name, sql := range extra {
		files[name] = &fstest.MapFile{Data: []byte(sql)}
	}
	replaceHook(t, &migrationSource, func() (fs.FS, error) { return files, nil })
}
