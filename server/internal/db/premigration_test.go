package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestOpenBacksUpBeforePendingMigrations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	want := backupName(prev, "20261215-101500.000")
	if got := preMigrationBackups(t, dir); !slices.Equal(got, []string{want}) {
		t.Fatalf("backups = %v, want [%s]", got, want)
	}
	backup := filepath.Join(dir, want)
	if runtime.GOOS != "windows" {
		fi, err := os.Stat(backup)
		if err != nil {
			t.Fatal(err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Errorf("backup permissions = %o, want 600", perm)
		}
	}
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
	latest, _ := LatestVersion()
	if v := schemaVersion(t, path); v != latest {
		t.Errorf("database schema version = %d, want %d", v, latest)
	}
	b, err := sql.Open("sqlite", backup)
	if err != nil {
		t.Fatal(err)
	}
	var name string
	if err := b.QueryRow(`SELECT last_name FROM members`).Scan(&name); err != nil || name != "Muster" {
		t.Errorf("backup member = %q (%v)", name, err)
	}
	b.Close()
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		assertMissing(t, filepath.Join(dir, want+".tmp"+suffix))
	}
}

func TestOpenWritesNoBackupWithoutPendingMigrations(t *testing.T) {
	// A new database has nothing to save; a migrated one nothing to migrate.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	for range 2 {
		conn, err := Open(context.Background(), path)
		if err != nil {
			t.Fatalf("Open: %v", err)
		}
		conn.Close()
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("backups = %v, want none", got)
	}
}

func TestOpenWritesNoPreMigrationBackupForLegacyDatabase(t *testing.T) {
	// A legacy database gets only its .pre-uuid- copy; it has no schema
	// version to put into a pre-migration backup name.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("pre-migration backups = %v, want none", got)
	}
	if _, err := os.Stat(filepath.Join(dir, "club.pre-uuid-20261215-101500.db")); err != nil {
		t.Errorf("legacy backup: %v", err)
	}
}

func TestOpenKeepsBackupWhenMigrationFails(t *testing.T) {
	// The backup is written before goose runs, so it survives a migration
	// that fails, and the error is the migration's.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	latest, _ := LatestVersion()
	useMigrations(t, map[string]string{
		fmt.Sprintf("%05d_broken.sql", latest+1): "-- +goose Up\nSELECT * FROM no_such_table;\n",
	})

	conn, err := Open(context.Background(), path)
	if err == nil {
		conn.Close()
		t.Fatal("Open succeeded although a migration fails")
	}
	if !strings.Contains(err.Error(), "apply migrations") {
		t.Errorf("error %q is not the migration's", err)
	}
	backup := filepath.Join(dir, backupName(prev, "20261215-101500.000"))
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
}

func TestOpenGivesEachBackupAUniqueName(t *testing.T) {
	// Two starts within the same millisecond, or something under a temporary
	// name that Open may not delete, must neither fail the update nor
	// overwrite a file. (A leftover temporary file is deleted first, see
	// tempcleanup_test.go.)
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 123_000_000, time.UTC))

	older := filepath.Join(dir, backupName(prev, "20261215-101500.123"))
	// A directory is never removed, so the temporary name of the next
	// candidate stays taken.
	taken := filepath.Join(dir, backupName(prev, "20261215-101500.123-1")+".tmp")
	if err := os.WriteFile(older, []byte("older backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(taken, 0o700); err != nil {
		t.Fatal(err)
	}
	// After the update, rotation would delete the older backup of the same
	// version; it stays here to show that it was not overwritten.
	replaceHook(t, &removeFile, func(name string) error {
		if name == older {
			return &os.PathError{Op: "remove", Path: name, Err: fs.ErrPermission}
		}
		return os.Remove(name)
	})

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	backup := filepath.Join(dir, backupName(prev, "20261215-101500.123-2"))
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
	// Files of other origin are never touched.
	assertContent(t, older, "older backup")
	if fi, err := os.Lstat(taken); err != nil || !fi.IsDir() {
		t.Errorf("directory %s was changed: %v", filepath.Base(taken), err)
	}
	assertMissing(t, filepath.Join(dir, backupName(prev, "20261215-101500.123-1")))
}

func TestBackupNameTriesAreBounded(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	for n := range maxBackupNameTries {
		if err := os.WriteFile(preMigrationBackupPath(path, prev, n), []byte("taken"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("error %v does not carry the cause", err)
	}
	if got := preMigrationBackups(t, dir); len(got) != maxBackupNameTries {
		t.Errorf("%d files, want the %d taken names only", len(got), maxBackupNameTries)
	}
}

func TestPreMigrationBackupNamesAreUniquePerMillisecond(t *testing.T) {
	path := filepath.Join("dir", "club.db")
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	a := preMigrationBackupPath(path, 17, 0)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 1_000_000, time.UTC))
	b := preMigrationBackupPath(path, 17, 0)
	c := preMigrationBackupPath(path, 17, 3)
	want := []string{
		filepath.Join("dir", "club.pre-migration-v00017-20261215-101500.000.db"),
		filepath.Join("dir", "club.pre-migration-v00017-20261215-101500.001.db"),
		filepath.Join("dir", "club.pre-migration-v00017-20261215-101500.001-3.db"),
	}
	if got := []string{a, b, c}; !slices.Equal(got, want) {
		t.Errorf("names = %v, want %v", got, want)
	}
}

func TestBackupIsWrittenUnderTemporaryNameUntilChecked(t *testing.T) {
	// A copy that is cut off or fails its check must never be found under a
	// backup name: it is written to a temporary name and renamed only once
	// checked and on disk.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	final := filepath.Join(dir, backupName(prev, "20261215-101500.000"))

	var checked string
	replaceHook(t, &verifyBackup, func(ctx context.Context, p string, want int64) error {
		checked = p
		assertMissing(t, final)
		if runtime.GOOS != "windows" {
			if fi, err := os.Stat(p); err != nil || fi.Mode().Perm() != 0o600 {
				t.Errorf("temporary copy mode: %v (%v), want 600", fi, err)
			}
		}
		if err := verifyBackupFile(ctx, p, want); err != nil {
			t.Errorf("temporary copy is not a complete backup: %v", err)
		}
		return ErrCorrupt // as if the copy had been cut off
	})

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if checked != final+".tmp" {
		t.Errorf("checked %q, want the temporary name %q", checked, final+".tmp")
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed copy: %v", got)
	}
}

func TestAppliedVersion(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "v.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if v, err := appliedVersion(ctx, conn); err != nil || v != 0 {
		t.Errorf("without version table: %d, %v; want 0", v, err)
	}
	if _, err := conn.Exec(`CREATE TABLE goose_db_version (id INTEGER PRIMARY KEY,
		version_id INTEGER NOT NULL, is_applied INTEGER NOT NULL)`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied)
		VALUES (0, 1), (16, 1), (17, 1), (18, 0)`); err != nil {
		t.Fatal(err)
	}
	if v, err := appliedVersion(ctx, conn); err != nil || v != 17 {
		t.Errorf("appliedVersion = %d, %v; want 17 (rows not applied do not count)", v, err)
	}
}

func TestBackupBeforeMigrationFailsWhenBackupDirIsMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, previousVersion(t))

	conn, provider := openForBackup(t, path)
	// The backup goes next to the given path, whose directory does not exist.
	backup, err := backupBeforeMigration(context.Background(), conn, provider, filepath.Join(dir, "missing", "club.db"))
	if err == nil || !strings.Contains(err.Error(), "no migration was attempted") {
		t.Fatalf("backupBeforeMigration = %q, %v, want an error", backup, err)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("error %v does not carry the cause", err)
	}
}

func TestOpenDoesNotMigrateWhenBackupFailsCheck(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	replaceHook(t, &verifyBackup, func(context.Context, string, int64) error { return ErrCorrupt })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, ErrCorrupt) {
		t.Errorf("error %v does not carry the cause", err)
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("backup that failed its check was kept: %v", got)
	}
}

func TestWriteBackupRemovesCopyWhenVacuumFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, previousVersion(t))

	conn, _ := openForBackup(t, path)
	// VACUUM cannot run inside a transaction, so the copy fails after the
	// temporary file was created.
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "copy.db")
	if err := writeBackup(ctx, conn, dest, nil); err == nil {
		t.Fatal("writeBackup succeeded inside a transaction")
	}
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		assertMissing(t, dest+suffix, dest+".tmp"+suffix)
	}
}

func TestVerifyBackupFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	ctx := context.Background()

	if err := verifyBackupFile(ctx, path, prev); err != nil {
		t.Errorf("intact backup: %v", err)
	}
	if err := verifyBackupFile(ctx, path, prev+1); !errors.Is(err, ErrCorrupt) {
		t.Errorf("wrong schema version: err = %v, want ErrCorrupt", err)
	}

	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("not a database at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupFile(ctx, garbage, prev); !errors.Is(err, ErrNotSQLite) {
		t.Errorf("garbage: err = %v, want ErrNotSQLite", err)
	}

	// A valid header followed by damaged pages.
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for i := 100; i < len(data); i++ {
		data[i] = 0xAB
	}
	damaged := filepath.Join(dir, "damaged.db")
	if err := os.WriteFile(damaged, data, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyBackupFile(ctx, damaged, prev); err == nil {
		t.Error("damaged backup passed the check")
	}
}

func TestBackupNeverReplacesFileThatAppearsBeforeRename(t *testing.T) {
	// Another program creates the backup name after the existence check but
	// before the copy gets that name. The copy must not replace that file;
	// it is dropped and written again under the next free name.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	first := filepath.Join(dir, backupName(prev, "20261215-101500.000"))
	second := filepath.Join(dir, backupName(prev, "20261215-101500.000-1"))

	calls := 0
	replaceHook(t, &linkFile, func(oldname, newname string) error {
		calls++
		if calls == 1 {
			if err := os.WriteFile(newname, []byte("foreign file"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return os.Link(oldname, newname)
	})

	conn, provider := openForBackup(t, path)
	backup, err := backupBeforeMigration(context.Background(), conn, provider, path)
	if err != nil {
		t.Fatalf("backupBeforeMigration: %v", err)
	}
	if backup != second {
		t.Errorf("backup = %s, want %s", backup, second)
	}
	assertContent(t, first, "foreign file")
	assertMissing(t, first+".tmp", second+".tmp")
	if v := schemaVersion(t, second); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
}

func TestBackupFallsBackToRenameWithoutHardLinks(t *testing.T) {
	// FAT and some network drives have no hard links. There the copy is
	// renamed after checking that the name is still free.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	first := filepath.Join(dir, backupName(prev, "20261215-101500.000"))
	second := filepath.Join(dir, backupName(prev, "20261215-101500.000-1"))

	calls := 0
	replaceHook(t, &linkFile, func(oldname, newname string) error {
		calls++
		if calls == 1 {
			// The name is taken while the copy is written.
			if err := os.WriteFile(newname, []byte("foreign file"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return &os.LinkError{Op: "link", Old: oldname, New: newname, Err: errors.ErrUnsupported}
	})

	conn, provider := openForBackup(t, path)
	backup, err := backupBeforeMigration(context.Background(), conn, provider, path)
	if err != nil {
		t.Fatalf("backupBeforeMigration: %v", err)
	}
	if calls != 2 {
		t.Errorf("link tried %d times, want 2", calls)
	}
	if backup != second {
		t.Errorf("backup = %s, want %s", backup, second)
	}
	assertContent(t, first, "foreign file")
	assertMissing(t, first+".tmp", second+".tmp")
	if v := schemaVersion(t, second); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
}

func TestOpenDoesNotMigrateWhenFlushingBackupFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	errFlush := errors.New("flush failed")
	replaceHook(t, &syncBackupFile, func(string) error { return errFlush })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, errFlush) {
		t.Errorf("error %v does not carry the cause", err)
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed flush: %v", got)
	}
}

func TestOpenDoesNotMigrateWhenFlushingBackupDirFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	errFlush := errors.New("flush failed")
	replaceHook(t, &syncBackupDir, func(string) error { return errFlush })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, errFlush) {
		t.Errorf("error %v does not carry the cause", err)
	}
	// A backup whose name may not survive a power loss is not kept.
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed flush: %v", got)
	}
}

func TestSyncHelpers(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := syncFile(file); err != nil {
		t.Errorf("syncFile: %v", err)
	}
	if err := syncFile(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("syncFile on a missing file: %v, want ErrNotExist", err)
	}
	if err := syncDir(dir); err != nil {
		t.Errorf("syncDir: %v", err)
	}
	if runtime.GOOS != "windows" {
		if err := syncDir(filepath.Join(dir, "missing")); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("syncDir on a missing directory: %v, want ErrNotExist", err)
		}
	}
}
