package db

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"
)

// assertFiles checks that exactly the names in want exist in dir.
func assertFiles(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(got)
	want = slices.Clone(want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("files in folder:\n got  %v\n want %v", got, want)
	}
}

// withSideFiles returns names plus their -wal, -shm and -journal files.
func withSideFiles(names ...string) []string {
	var out []string
	for _, name := range names {
		out = append(out, name, name+"-wal", name+"-shm", name+"-journal")
	}
	return out
}

func TestRotatePreMigrationBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")

	kept := []string{
		keep,
		// Newest copy of each of the two next schema versions.
		backupName(17, "20261214-090000.000"),
		backupName(16, "20261201-090000.000"),
		// Side files of kept backups stay.
		backupName(17, "20261214-090000.000") + "-wal",
	}
	gone := withSideFiles(
		// Older copies of versions that keep a newer one.
		backupName(18, "20261214-120000.000"),
		backupName(17, "20261213-090000.000"),
		// Versions beyond the three kept.
		backupName(15, "20261120-090000.000"),
		backupName(14, "20261110-090000.000-1"),
	)
	other := []string{
		"club.db", "club.db-wal", "club.db-shm",
		// Other automatic copies and temporary copies.
		"club.pre-uuid-20261215-101500.db",
		"club.pre-restore-20261215-101500.123.db",
		backupName(10, "20261101-090000.000") + ".tmp",
		// Copies of the user and of other databases.
		"club-kopie.db",
		"club.pre-migration-v00010-20261101-090000.000.db.bak",
		"club.pre-migration-v00010-20261101-090000.000.sqlite",
		"other.pre-migration-v00010-20261101-090000.000.db",
		"xclub.pre-migration-v00010-20261101-090000.000.db",
		"club.pre-migration-vX-20261101-090000.000.db",
		"club.pre-migration-v00010-2026110-090000.000.db",
		"club.pre-migration-v00010-20261101-090000.00.db",
	}
	writeFiles(t, dir, kept...)
	writeFiles(t, dir, gone...)
	writeFiles(t, dir, other...)

	// A directory and a symbolic link with backup names are never touched.
	subdir := backupName(9, "20261001-090000.000")
	if err := os.Mkdir(filepath.Join(dir, subdir), 0o700); err != nil {
		t.Fatal(err)
	}
	link := backupName(8, "20261001-090000.000")
	if err := os.Symlink(filepath.Join(dir, "club-kopie.db"), filepath.Join(dir, link)); err != nil {
		t.Logf("no symbolic link: %v", err)
		link = ""
	}

	logs := captureLog(t)
	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	want := append(slices.Clone(kept), other...)
	want = append(want, subdir)
	if link != "" {
		want = append(want, link)
	}
	assertFiles(t, dir, want...)
	assertLogHasNoDir(t, logs, dir)
	if !strings.Contains(logs.String(), backupName(15, "20261120-090000.000")) {
		t.Errorf("log does not name a deleted backup:\n%s", logs)
	}
}

func TestRotationKeepsEverythingWithinThreeVersions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	names := []string{keep, backupName(17, "20261214-090000.000"), backupName(16, "20261201-090000.000")}
	writeFiles(t, dir, names...)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, names...)
}

func TestRotationMatchesOldAndNewNameFormats(t *testing.T) {
	// Names from before the millisecond time stamp count as .000.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	kept := []string{
		keep,
		backupName(17, "20261214-090000.001"),
		backupName(16, "20261201-090000"),
	}
	gone := []string{
		backupName(17, "20261214-090000"),
		backupName(16, "20261130-090000.999"),
		backupName(15, "20261120-090000"),
		backupName(14, "20261110-090000-2"),
	}
	writeFiles(t, dir, kept...)
	writeFiles(t, dir, gone...)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, kept...)
}

func TestRotationOrdersCopiesOfOneVersionByTimeAndCounter(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	newest := backupName(17, "20261214-090000.000-10")
	writeFiles(t, dir, keep, newest,
		backupName(17, "20261214-090000.000-9"),
		backupName(17, "20261214-090000.000"))

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, keep, newest)
}

func TestRotationWithClockSetBack(t *testing.T) {
	// The clock was set back after the older backups were written: the
	// backup just written carries the oldest time stamp of all. The schema
	// versions, not the time stamps, decide which versions are kept, and the
	// backup just written is the newest copy of its version.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20250101-080000.000")
	kept := []string{
		keep,
		backupName(17, "20301214-090000.000"),
		backupName(16, "20301201-090000.000"),
	}
	gone := []string{
		backupName(18, "20301215-090000.000"),
		backupName(15, "20301231-090000.000"),
	}
	writeFiles(t, dir, kept...)
	writeFiles(t, dir, gone...)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, kept...)
}

func TestRotationAfterRestoringAnOlderBackup(t *testing.T) {
	// After an older backup was restored, the backups from before the
	// update of the restored state come first; backups of newer versions
	// (from before the restore) fill the remaining slots.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(7, "20261215-101500.000")
	kept := []string{
		keep,
		backupName(5, "20261215-100000.000"),
		backupName(20, "20261201-090000.000"),
	}
	gone := []string{
		backupName(19, "20261120-090000.000"),
		backupName(18, "20261110-090000.000"),
	}
	writeFiles(t, dir, kept...)
	writeFiles(t, dir, gone...)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, kept...)
}

func TestRotationKeepsSideFilesOfKeptBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	kept := withSideFiles(keep, backupName(17, "20261214-090000.000"), backupName(16, "20261201-090000.000"))
	writeFiles(t, dir, kept...)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, kept...)
}

func TestRotationRemovesSideFilesOfDeletedBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	fill := []string{backupName(17, "20261214-090000.000"), backupName(16, "20261201-090000.000")}
	writeFiles(t, dir, keep)
	writeFiles(t, dir, fill...)
	writeFiles(t, dir, withSideFiles(backupName(14, "20261110-090000.000"))...)
	// Side files whose backup is already gone are left alone: only what
	// belongs to a backup deleted now is deleted.
	orphan := backupName(13, "20261101-090000.000") + "-wal"
	writeFiles(t, dir, orphan)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	assertFiles(t, dir, append(fill, keep, orphan)...)
}

func TestRotationContinuesWhenDeletingFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	keep := backupName(18, "20261215-101500.000")
	stuck := backupName(15, "20261120-090000.000")
	other := backupName(14, "20261110-090000.000")
	stuckWal := backupName(13, "20261101-090000.000")
	fill := []string{backupName(17, "20261214-090000.000"), backupName(16, "20261201-090000.000")}
	writeFiles(t, dir, fill...)
	writeFiles(t, dir, keep, stuck, stuck+"-wal", other, other+"-wal", stuckWal, stuckWal+"-wal")

	replaceHook(t, &removeFile, func(name string) error {
		switch filepath.Base(name) {
		case stuck, stuckWal + "-wal":
			return &os.PathError{Op: "remove", Path: name, Err: syscall.EACCES}
		}
		return os.Remove(name)
	})
	logs := captureLog(t)

	rotatePreMigrationBackups(path, filepath.Join(dir, keep))

	// A backup that could not be deleted keeps its journal files; a journal
	// file that could not be deleted is only logged.
	assertFiles(t, dir, append(fill, keep, stuck, stuck+"-wal", stuckWal+"-wal")...)
	out := logs.String()
	for _, name := range []string{stuck, stuckWal + "-wal"} {
		if !strings.Contains(out, name) {
			t.Errorf("log does not name %s:\n%s", name, out)
		}
	}
	if !strings.Contains(out, syscall.EACCES.Error()) {
		t.Errorf("log does not name the cause:\n%s", out)
	}
	assertLogHasNoDir(t, logs, dir)
}

func TestRotationDeletesNothingWhenKeepIsNoBackupName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	names := []string{backupName(15, "20261120-090000.000"), backupName(14, "20261110-090000.000"),
		backupName(13, "20261101-090000.000"), backupName(12, "20261001-090000.000")}
	writeFiles(t, dir, names...)

	rotatePreMigrationBackups(path, filepath.Join(dir, "club.pre-uuid-20261215-101500.db"))

	assertFiles(t, dir, names...)
}

func TestRotationWithoutFolder(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "missing")
	logs := captureLog(t)
	rotatePreMigrationBackups(filepath.Join(dir, "club.db"), filepath.Join(dir, backupName(18, "20261215-101500.000")))
	assertLogHasNoDir(t, logs, dir)
}

// migrationFile returns the file name of the embedded migration version.
func migrationFile(t *testing.T, version int64) string {
	t.Helper()
	entries, err := fs.ReadDir(embedMigrations, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	prefix := fmt.Sprintf("%05d_", version)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), prefix) {
			return e.Name()
		}
	}
	t.Fatalf("no migration %d", version)
	return ""
}

func TestFailedMigrationsNeverDeleteThePreUpdateBackup(t *testing.T) {
	// goose applies each migration in its own transaction, so a failed
	// update leaves the database at an intermediate version, and every
	// further start backs up that state. Only a successful update rotates,
	// and the copy from before the update keeps its slot.
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if latest < 8 {
		t.Fatalf("need at least eight migrations, have %d", latest)
	}
	start := latest - 4
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, start)

	older := []string{
		backupName(start-1, "20261101-090000.000"),
		backupName(start-2, "20261001-090000.000"),
		backupName(start-3, "20260901-090000.000"),
	}
	writeFiles(t, dir, older...)

	// The update's second migration fails: the first one stays applied.
	broken := migrationFile(t, start+2)
	useMigrations(t, map[string]string{broken: "-- +goose Up\nSELECT * FROM no_such_table;\n"})
	preUpdate := backupName(start, "20261215-100000.000")
	failed := backupName(start+1, "20261215-100100.000")
	for i, stamp := range []time.Time{
		time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC),
		time.Date(2026, 12, 15, 10, 1, 0, 0, time.UTC),
	} {
		fixNow(t, stamp)
		if conn, err := Open(context.Background(), path); err == nil {
			conn.Close()
			t.Fatalf("start %d: Open succeeded although a migration fails", i+1)
		}
	}
	if v := schemaVersion(t, path); v != start+1 {
		t.Fatalf("schema version after failed starts = %d, want %d", v, start+1)
	}
	// A failed migration deletes nothing.
	assertFiles(t, dir, append(slices.Clone(older), "club.db", preUpdate, failed)...)

	// The fixed update succeeds and rotates.
	useMigrations(t, nil)
	fixNow(t, time.Date(2026, 12, 15, 10, 2, 0, 0, time.UTC))
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open after fix: %v", err)
	}
	conn.Close()
	if v := schemaVersion(t, path); v != latest {
		t.Fatalf("schema version = %d, want %d", v, latest)
	}

	got := preMigrationBackups(t, dir)
	want := []string{
		backupName(start-1, "20261101-090000.000"),
		preUpdate,
		backupName(start+1, "20261215-100200.000"),
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups after the update:\n got  %v\n want %v", got, want)
	}
	if v := schemaVersion(t, filepath.Join(dir, preUpdate)); v != start {
		t.Errorf("pre-update backup schema version = %d, want %d", v, start)
	}
}

func TestOpenSucceedsWhenRotationCannotDelete(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	old := []string{
		backupName(prev-1, "20261101-090000.000"),
		backupName(prev-2, "20261001-090000.000"),
		backupName(prev-3, "20260901-090000.000"),
		backupName(prev-4, "20260801-090000.000"),
	}
	writeFiles(t, dir, old...)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	replaceHook(t, &removeFile, func(name string) error {
		return &os.PathError{Op: "remove", Path: name, Err: syscall.EACCES}
	})

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	for _, name := range old {
		assertContent(t, filepath.Join(dir, name), name)
	}
}

func TestOpenMigratesAndRotatesUnderMigrateMu(t *testing.T) {
	// Backup, migrations and rotation of one Open never interleave with
	// those of another, so no rotation deletes a backup another Open is
	// about to migrate from.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, previousVersion(t))

	migrateMu.Lock()
	done := make(chan error, 1)
	go func() {
		conn, err := Open(context.Background(), path)
		if err == nil {
			conn.Close()
		}
		done <- err
	}()
	select {
	case err := <-done:
		migrateMu.Unlock()
		t.Fatalf("Open finished while migrateMu was held: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("backup written while migrateMu was held: %v", got)
	}
	migrateMu.Unlock()
	if err := <-done; err != nil {
		t.Fatalf("Open: %v", err)
	}
}

func TestOpenRotatesAfterSuccessfulUpdate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	writeFiles(t, dir,
		backupName(prev-1, "20261101-090000.000"),
		backupName(prev-2, "20261001-090000.000"),
		backupName(prev-3, "20260901-090000.000"))
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	got := preMigrationBackups(t, dir)
	want := []string{
		backupName(prev-2, "20261001-090000.000"),
		backupName(prev-1, "20261101-090000.000"),
		backupName(prev, "20261215-101500.000"),
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups:\n got  %v\n want %v", got, want)
	}
}

// restoredCopyName is a name for the copy of a restored database that is no
// automatic backup name.
const restoredCopyName = "club.db.discarded-restore-20261215-101500.000"

func TestOpenRestoredRotatesOnlyWhenAdopted(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	staged := path + ".restore-123"
	prev := previousVersion(t)
	writeDBAtVersion(t, staged, prev)
	old := []string{
		backupName(prev, "20261201-090000.000"),
		backupName(prev-1, "20261101-090000.000"),
		backupName(prev-2, "20261001-090000.000"),
		backupName(prev-3, "20260901-090000.000"),
	}
	writeFiles(t, dir, old...)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	copyPath := filepath.Join(dir, restoredCopyName)
	conn, backup, err := OpenRestored(context.Background(), staged, copyPath)
	if err != nil {
		t.Fatalf("OpenRestored: %v", err)
	}
	defer conn.Close()
	if got := schemaVersion(t, staged); got <= prev {
		t.Errorf("schema version %d, want above %d", got, prev)
	}
	got := preMigrationBackups(t, dir)
	want := slices.Clone(old)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups before the copy is adopted:\n got  %v\n want %v", got, want)
	}
	if backup.Path() != copyPath {
		t.Errorf("Path() = %s, want %s", backup.Path(), copyPath)
	}
	if got := schemaVersion(t, copyPath); got != prev {
		t.Errorf("the copy has schema version %d, want %d", got, prev)
	}

	// The name keeps the time the copy was written.
	fixNow(t, time.Date(2026, 12, 15, 11, 0, 0, 0, time.UTC))
	backup.Adopt(path)
	written := backupName(prev, "20261215-101500.000")
	got = preMigrationBackups(t, dir)
	want = []string{written, backupName(prev-1, "20261101-090000.000"), backupName(prev-2, "20261001-090000.000")}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups after the copy was adopted:\n got  %v\n want %v", got, want)
	}
	if exists(copyPath) {
		t.Error("the copy is still under its first name")
	}
}

// A taken name is never overwritten: the next counter is used.
func TestAdoptKeepsTakenName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	at := time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC)
	taken := backupName(17, "20261215-101500.000")
	writeFiles(t, dir, taken, restoredCopyName)

	RestoredBackup{path: filepath.Join(dir, restoredCopyName), version: 17, at: at}.Adopt(path)

	// As the newest backup of its version the copy replaces the taken one,
	// but only through the rotation.
	assertContent(t, filepath.Join(dir, backupName(17, "20261215-101500.000-1")), restoredCopyName)
	assertMissing(t, filepath.Join(dir, restoredCopyName))
}

// If the copy cannot get its automatic name, it stays where it is and no
// backup is deleted; the log names no directory.
func TestAdoptFailureKeepsEverything(t *testing.T) {
	at := time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC)
	for name, version := range map[string]int64{"legacy name taken": 0, "folder missing": 17} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "club.db")
			if version != 0 {
				path = filepath.Join(dir, "missing", "club.db")
			}
			files := []string{restoredCopyName, "club.pre-uuid-20261215-101500.db", backupName(17, "20261101-090000.000"), backupName(17, "20261001-090000.000")}
			writeFiles(t, dir, files...)
			logs := captureLog(t)

			RestoredBackup{path: filepath.Join(dir, restoredCopyName), version: version, at: at}.Adopt(path)

			for _, f := range files {
				assertContent(t, filepath.Join(dir, f), f)
			}
			if out := logs.String(); !strings.Contains(out, restoredCopyName) || strings.Contains(out, dir) {
				t.Errorf("log: %q", out)
			}
		})
	}
}

func TestOpenRestoredWithoutBackupDeletesNothing(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	conn.Close()
	old := []string{
		backupName(10, "20261201-090000.000"),
		backupName(10, "20261101-090000.000"),
		backupName(9, "20261001-090000.000"),
		backupName(8, "20260901-090000.000"),
		backupName(7, "20260801-090000.000"),
	}
	writeFiles(t, dir, old...)

	conn, backup, err := OpenRestored(context.Background(), path, filepath.Join(dir, restoredCopyName))
	if err != nil {
		t.Fatalf("OpenRestored: %v", err)
	}
	defer conn.Close()
	if backup.Path() != "" || exists(filepath.Join(dir, restoredCopyName)) {
		t.Errorf("Path() = %q without a migration, want empty and no copy", backup.Path())
	}
	backup.Adopt(path)
	got := preMigrationBackups(t, dir)
	slices.Sort(got)
	want := slices.Clone(old)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("backups:\n got  %v\n want %v", got, want)
	}
}

// The copy is written before the migrations and stays, under the name the
// caller chose, when they fail.
func TestOpenRestoredReturnsBackupWhenMigrationFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	useMigrations(t, map[string]string{
		fmt.Sprintf("%05d_broken.sql", latest+1): "-- +goose Up\nSELECT * FROM no_such_table;\n",
	})

	want := filepath.Join(dir, restoredCopyName)
	conn, backup, err := OpenRestored(context.Background(), path, want)
	if err == nil {
		conn.Close()
		t.Fatal("OpenRestored succeeded despite a broken migration")
	}
	if backup.Path() != want {
		t.Errorf("Path() = %q, want %q", backup.Path(), want)
	}
	if _, err := os.Stat(want); err != nil {
		t.Errorf("backup missing: %v", err)
	}
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("pre-migration backups: %v, want none", got)
	}
}

// Without the copy nothing is migrated.
func TestOpenRestoredMigratesNothingWithoutCopy(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	writeFiles(t, dir, restoredCopyName)

	conn, backup, err := OpenRestored(context.Background(), path, filepath.Join(dir, restoredCopyName))
	if err == nil {
		conn.Close()
		t.Fatal("OpenRestored succeeded although the name of the copy is taken")
	}
	if backup.Path() != "" {
		t.Errorf("Path() = %q, want empty", backup.Path())
	}
	if got := schemaVersion(t, path); got != prev {
		t.Errorf("schema version %d, want %d", got, prev)
	}
	assertContent(t, filepath.Join(dir, restoredCopyName), restoredCopyName)
}
