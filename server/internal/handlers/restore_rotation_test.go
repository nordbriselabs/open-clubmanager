package handlers

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pressly/goose/v3"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// olderBackupDB returns a database file at the schema version before the
// newest one, so that opening it after a restore applies a migration and
// writes a pre-migration backup of it. It returns the file and the version
// it holds.
func olderBackupDB(t *testing.T, marker string) ([]byte, int64) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "older.db")
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS(filepath.Join("..", "db", "migrations")))
	if err != nil {
		t.Fatal(err)
	}
	sources := provider.ListSources()
	if len(sources) < 2 {
		t.Fatalf("need at least two migrations, have %d", len(sources))
	}
	version := sources[len(sources)-2].Version
	if _, err := provider.UpTo(ctx, version); err != nil {
		t.Fatalf("migrate to %d: %v", version, err)
	}
	insertMarker(t, conn, marker)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data, version
}

// preMigrationName is the name of an automatic pre-migration backup of
// club.db at version with the given time stamp.
func preMigrationName(version int64, stamp string) string {
	return fmt.Sprintf("club.pre-migration-v%05d-%s.db", version, stamp)
}

// newPreMigrationBackups lists the pre-migration backups of club.db in dir
// that are not in existing.
func newPreMigrationBackups(t *testing.T, dir string, existing []string) []string {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, "club.pre-migration-") && strings.HasSuffix(name, ".db") && !contains(existing, name) {
			out = append(out, name)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// existingPreMigrationBackups creates backups of club.db that a rotation
// after a migration from version would partly delete: an older copy of
// version itself and a fourth version.
func existingPreMigrationBackups(t *testing.T, dir string, version int64) []string {
	t.Helper()
	names := []string{
		preMigrationName(version, "20261201-090000.000"),
		preMigrationName(version-1, "20261101-090000.000"),
		preMigrationName(version-1, "20261001-090000.000"),
		preMigrationName(version-2, "20260901-090000.000"),
		preMigrationName(version-3, "20260801-090000.000"),
	}
	createFiles(t, dir, names...)
	createFiles(t, dir, names[0]+"-wal")
	return append(names, names[0]+"-wal")
}

// A restore that is rolled back must not have deleted any pre-migration
// backup: until the switch is final, the previous database is the one in use,
// and the copies from before its updates are still needed.
func TestRestoreRolledBackKeepsPreMigrationBackups(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	data, version := olderBackupDB(t, "restored@example.org")
	existing := existingPreMigrationBackups(t, dir, version)

	old := carryOverSyncState
	carryOverSyncState = func(context.Context, *sql.DB, *club.PreviousSyncState) (string, error) {
		return "", errors.New("disk full")
	}
	t.Cleanup(func() { carryOverSyncState = old })

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertUntouched(t)
	assertExist(t, dir, existing...)
	// The restored database was migrated, so a backup of it was written.
	if got := newPreMigrationBackups(t, dir, existing); len(got) != 1 {
		t.Errorf("new pre-migration backups: %v, want one", got)
	}
}

// A restore that succeeds rotates the backups as an update does, keeping the
// one written before the restored database was migrated.
func TestRestoreRotatesPreMigrationBackupsAfterSwitch(t *testing.T) {
	e := newRestoreEnv(t)
	dir := filepath.Dir(e.dbPath)
	data, version := olderBackupDB(t, "restored@example.org")
	existing := existingPreMigrationBackups(t, dir, version)

	status, resp := e.restore(t, zipOf(t, zipEntry{"clubmanager.db", data}))
	if status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); len(got) != 1 || got[0] != "restored@example.org" {
		t.Errorf("markers after restore: %v", got)
	}
	written := newPreMigrationBackups(t, dir, existing)
	if len(written) != 1 {
		t.Fatalf("new pre-migration backups: %v, want one", written)
	}
	assertExist(t, dir, written[0],
		preMigrationName(version-1, "20261101-090000.000"),
		preMigrationName(version-2, "20260901-090000.000"),
	)
	assertGone(t, dir,
		preMigrationName(version, "20261201-090000.000"),
		preMigrationName(version, "20261201-090000.000")+"-wal",
		preMigrationName(version-1, "20261001-090000.000"),
		preMigrationName(version-3, "20260801-090000.000"),
	)
}
