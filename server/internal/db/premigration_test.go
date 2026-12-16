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
	"testing/fstest"
	"time"

	"github.com/pressly/goose/v3"
)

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

// previousVersion returns the schema version just before the newest one.
func previousVersion(t *testing.T) int64 {
	t.Helper()
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if latest < 2 {
		t.Fatalf("need at least two migrations, have %d", latest)
	}
	return latest - 1
}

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

func backupName(version int64, stamp string) string {
	return fmt.Sprintf("club%s%05d-%s.db", preMigrationInfix, version, stamp)
}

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
	defer b.Close()
	var name string
	if err := b.QueryRow(`SELECT last_name FROM members`).Scan(&name); err != nil || name != "Muster" {
		t.Errorf("backup member = %q (%v)", name, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Stat(backup + suffix); !os.IsNotExist(err) {
			t.Errorf("side file %s left next to the backup", suffix)
		}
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

func TestOpenKeepsThreeNewestAutomaticBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	older := []string{
		backupName(3, "20250101-080000"),
		backupName(5, "20250601-080000"),
		backupName(7, "20260101-080000"),
		backupName(9, "20261201-080000"),
	}
	foreign := []string{
		"club.pre-uuid-20240101-000000.db",
		"club.pre-migration-v00003-copy.db",
		"club.pre-migration-v00003-20240101-000000.db.zip",
		"club-2.pre-migration-v00003-20240101-000000.db",
		"verein.pre-migration-v00003-20240101-000000.db",
		"club.db.restore-old-20240101-000000.000",
	}
	for _, name := range append(slices.Clone(older), foreign...) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	for _, name := range []string{backupName(prev, "20261215-101500.000"), older[3], older[2]} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should be kept: %v", name, err)
		}
	}
	for _, name := range older[:2] {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s should be deleted: %v", name, err)
		}
	}
	for _, name := range foreign {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("backup of other origin %s was touched: %v", name, err)
		}
	}
}

func TestRotationNeverDeletesTheNewBackup(t *testing.T) {
	// With the clock set back, older backups may carry later time stamps; the
	// one just written still stays.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	names := []string{
		backupName(5, "20200101-000000"),
		backupName(6, "20300101-000000"),
		backupName(7, "20300102-000000"),
		backupName(8, "20300103-000000"),
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rotatePreMigrationBackups(path, filepath.Join(dir, names[0]))

	got := preMigrationBackups(t, dir)
	want := []string{names[0], names[2], names[3]}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups = %v, want %v", got, want)
	}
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

func TestOpenGivesEachBackupAUniqueName(t *testing.T) {
	// Two starts within the same millisecond, or a leftover temporary copy,
	// must neither fail the update nor overwrite a file.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 123_000_000, time.UTC))

	taken := map[string]string{
		backupName(prev, "20261215-101500.123"):            "older backup",
		backupName(prev, "20261215-101500.123-1") + ".tmp": "aborted copy",
	}
	for name, data := range taken {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	// Called directly: Open would rotate the older backup of the same
	// version away afterwards.
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	backup, err := backupBeforeMigration(context.Background(), conn, provider, path)
	if err != nil {
		t.Fatalf("backupBeforeMigration: %v", err)
	}

	if want := filepath.Join(dir, backupName(prev, "20261215-101500.123-2")); backup != want {
		t.Errorf("backup = %s, want %s", backup, want)
	}
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("backup schema version = %d, want %d", v, prev)
	}
	// The name of the leftover was skipped (-2 above); once the new backup
	// exists, the leftover itself is deleted (removeLeftoverTempBackups).
	assertContent(t, filepath.Join(dir, backupName(prev, "20261215-101500.123")), "older backup")
	assertMissing(t, filepath.Join(dir, backupName(prev, "20261215-101500.123-1")+".tmp"))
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
	// backup name: it is written to a temporary name that rotation and users
	// do not take for a backup, and renamed only once checked and on disk.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	final := filepath.Join(dir, backupName(prev, "20261215-101500.000"))

	orig := verifyBackup
	var checked string
	verifyBackup = func(ctx context.Context, p string, want int64) error {
		checked = p
		if _, err := os.Stat(final); !os.IsNotExist(err) {
			t.Errorf("backup name exists before the check: %v", err)
		}
		if err := orig(ctx, p, want); err != nil {
			t.Errorf("temporary copy is not a complete backup: %v", err)
		}
		return ErrCorrupt // as if the copy had been cut off
	}
	t.Cleanup(func() { verifyBackup = orig })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if checked != final+".tmp" {
		t.Errorf("checked %q, want the temporary name %q", checked, final+".tmp")
	}
	if _, _, ok := matchPreMigrationBackup(path, filepath.Base(checked)); ok {
		t.Errorf("temporary name %s matches the backup pattern", checked)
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

func TestRotationMatchesOldAndNewNameFormats(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	names := []string{
		backupName(3, "20250101-080000"),       // old format, deleted
		backupName(5, "20250601-080000"),       // old format, kept
		backupName(7, "20260101-080000.250"),   // older of version 7, deleted
		backupName(7, "20260101-080000.250-1"), // newer of version 7, kept
		backupName(9, "20261201-080000.000"),   // just written
		backupName(9, "20261201-080000.000") + ".tmp",
	}
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	rotatePreMigrationBackups(path, filepath.Join(dir, names[4]))

	got := preMigrationBackups(t, dir)
	want := []string{names[1], names[3], names[4], names[5]}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups = %v, want %v", got, want)
	}
}

func TestRotationContinuesWhenDeletingFails(t *testing.T) {
	// Deleting an old backup can fail (file locked by a virus scanner or a
	// sync client); that is logged, the update counts as done and the other
	// old backups are still deleted.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	older := []string{
		backupName(1, "20240101-080000"),
		backupName(2, "20240601-080000"),
		backupName(3, "20250101-080000"),
		backupName(4, "20250601-080000"),
	}
	for _, name := range older {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("synthetic"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	locked := filepath.Join(dir, older[0])
	orig := removeFile
	removeFile = func(name string) error {
		if name == locked {
			return &fs.PathError{Op: "remove", Path: name, Err: fs.ErrPermission}
		}
		return orig(name)
	}
	t.Cleanup(func() { removeFile = orig })

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open failed because an old backup could not be deleted: %v", err)
	}
	conn.Close()
	latest, _ := LatestVersion()
	if v := schemaVersion(t, path); v != latest {
		t.Errorf("database schema version = %d, want %d", v, latest)
	}
	if _, err := os.Stat(locked); err != nil {
		t.Errorf("locked backup: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, older[1])); !os.IsNotExist(err) {
		t.Errorf("%s should still be deleted: %v", older[1], err)
	}
	for _, name := range older[2:] {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Errorf("%s should be kept: %v", name, err)
		}
	}
}

func TestBackupBeforeMigrationFailsWhenBackupDirIsMissing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)

	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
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

	orig := verifyBackup
	verifyBackup = func(context.Context, string, int64) error { return ErrCorrupt }
	t.Cleanup(func() { verifyBackup = orig })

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

func TestWriteBackupRemovesPartialCopy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, previousVersion(t))

	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	// VACUUM cannot run inside a transaction, so the copy fails after the
	// file was created.
	ctx := context.Background()
	if _, err := conn.ExecContext(ctx, `BEGIN`); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(dir, "copy.db")
	if err := writeBackup(ctx, conn, dest, nil); err == nil {
		t.Fatal("writeBackup succeeded inside a transaction")
	}
	for _, name := range []string{dest, dest + ".tmp"} {
		if _, err := os.Stat(name); !os.IsNotExist(err) {
			t.Errorf("partial backup %s left behind: %v", name, err)
		}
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
	orig := migrationSource
	migrationSource = func() (fs.FS, error) { return files, nil }
	t.Cleanup(func() { migrationSource = orig })
}

const failingMigration = `-- +goose Up
SELECT * FROM no_such_table;
`

const fixedMigration = `-- +goose Up
CREATE TABLE fixed_later (id TEXT PRIMARY KEY);
`

func TestFailedMigrationsNeverDeleteThePreUpdateBackup(t *testing.T) {
	// goose applies each migration in its own transaction: when a later one
	// fails, the earlier ones stay applied and every further start backs up
	// that intermediate state. The copy from before the update must survive
	// any number of failed starts and the successful start after them.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	latest := prev + 1
	writeDBAtVersion(t, path, prev)

	next := fmt.Sprintf("%05d_next.sql", latest+1)
	useMigrations(t, map[string]string{next: failingMigration})
	for i := range 5 {
		fixNow(t, time.Date(2026, 12, 15, 10, i, 0, 0, time.UTC))
		conn, err := Open(context.Background(), path)
		if err == nil {
			conn.Close()
			t.Fatalf("start %d: Open succeeded although a migration fails", i)
		}
	}
	preUpdate := backupName(prev, "20261215-100000.000")
	if _, err := os.Stat(filepath.Join(dir, preUpdate)); err != nil {
		t.Fatalf("pre-update backup %s is gone after failed starts: %v", preUpdate, err)
	}
	if got := preMigrationBackups(t, dir); len(got) != 5 {
		t.Errorf("backups after failed starts = %v, want all 5 kept", got)
	}

	// A fixed release: the migration now works.
	useMigrations(t, map[string]string{next: fixedMigration})
	fixNow(t, time.Date(2026, 12, 16, 9, 0, 0, 0, time.UTC))
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open after the fix: %v", err)
	}
	conn.Close()

	got := preMigrationBackups(t, dir)
	want := []string{preUpdate, backupName(latest, "20261216-090000.000")}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups after the successful update = %v, want %v", got, want)
	}
}

func TestRotationRemovesSideFilesOfDeletedBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	names := []string{
		backupName(3, "20250101-080000"),
		backupName(5, "20250601-080000"),
		backupName(7, "20260101-080000"),
		backupName(9, "20261201-080000"),
	}
	suffixes := []string{"", "-wal", "-shm", "-journal"}
	for _, name := range names {
		for _, suffix := range suffixes {
			if err := os.WriteFile(filepath.Join(dir, name+suffix), []byte("synthetic"), 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	rotatePreMigrationBackups(path, filepath.Join(dir, names[3]))

	for _, suffix := range suffixes {
		if _, err := os.Stat(filepath.Join(dir, names[0]+suffix)); !os.IsNotExist(err) {
			t.Errorf("%s%s of a deleted backup left behind: %v", names[0], suffix, err)
		}
		for _, name := range names[1:] {
			if _, err := os.Stat(filepath.Join(dir, name+suffix)); err != nil {
				t.Errorf("%s%s of a kept backup removed: %v", name, suffix, err)
			}
		}
	}
}
