package db

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func writeFiles(t *testing.T, dir string, names ...string) {
	t.Helper()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

func joinAll(dir string, names []string) []string {
	out := make([]string, len(names))
	for i, name := range names {
		out[i] = filepath.Join(dir, name)
	}
	return out
}

// databaseAt makes removeLeftoverTempBackups see the database at version, or
// fail to read it with err.
func databaseAt(t *testing.T, version int64, err error) {
	t.Helper()
	replaceHook(t, &databaseVersion, func(context.Context, string) (int64, error) { return version, err })
}

// copyDBAtVersion writes a database at version to dest, as a finished
// VACUUM INTO copy would be.
func copyDBAtVersion(t *testing.T, dest string, version int64) {
	t.Helper()
	src := filepath.Join(t.TempDir(), "src.db")
	writeDBAtVersion(t, src, version)
	data, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dest, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func assertLogHasNoDir(t *testing.T, logs fmt.Stringer, dir string) {
	t.Helper()
	if out := logs.String(); strings.Contains(out, dir) || strings.Contains(out, filepath.ToSlash(dir)) {
		t.Errorf("log names the directory:\n%s", out)
	}
}

func TestRemoveLeftoverTempBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	// Not migrated since any of the copies below: each one may go.
	databaseAt(t, 17, nil)

	gone := []string{
		// New format, with all side files.
		"club.pre-migration-v00017-20261215-101500.123.db.tmp",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-wal",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-shm",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-journal",
		// With a counter.
		"club.pre-migration-v00017-20261215-101500.123-2.db.tmp",
		// Old format without milliseconds.
		"club.pre-migration-v00017-20261214-090000.db.tmp",
		"club.pre-migration-v00017-20261214-090000-1.db.tmp",
		// Orphaned side files whose .tmp main file is missing.
		"club.pre-migration-v00018-20261215-101500.123.db.tmp-wal",
		"club.pre-migration-v00018-20261215-101500.123.db.tmp-shm",
		"club.pre-migration-v00018-20261215-101500.123.db.tmp-journal",
		"club.pre-uuid-20261216-101500.db.tmp-wal",
	}
	kept := []string{
		"club.db",
		"club.db.tmp",
		// Finished backups.
		"club.pre-migration-v00017-20261215-101500.123.db",
		"club.pre-uuid-20261215-101500.db",
		"club.pre-migration-v00017-20261215-101500.123.db-wal",
		// Copy of a legacy database at version 0: the database was migrated
		// since and its backup name is taken, so it stays.
		"club.pre-uuid-20261215-101500.db.tmp",
		// Another database in the same folder.
		"other.pre-migration-v00017-20261215-101500.123.db.tmp",
		"xclub.pre-migration-v00017-20261215-101500.123.db.tmp",
		"other.pre-uuid-20261215-101500.db.tmp",
		// Other endings.
		"club.pre-migration-v00017-20261215-101500.123.db.tmp.old",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-foo",
		"club.pre-migration-v00017-20261215-101500.123.db.bak",
		"club.pre-migration-v00017-20261215-101500.123.sqlite.tmp",
		"club.pre-migration-v00017-20261215-101500.123.db.TMP",
		// Not an automatic backup name.
		"club.pre-restore-20261215-101500.123.db.tmp",
		"club.pre-restore-20261215-101500.123.db.tmp-wal",
		"club.pre-migration-vX-20261215-101500.123.db.tmp",
		"club.pre-migration-v00017-2026121-101500.123.db.tmp",
		"club.pre-migration-v00017-20261215-101500.12.db.tmp",
		"club.pre-uuid-20261215-101500.123.db.tmp",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp.tmp",
	}
	writeFiles(t, dir, gone...)
	writeFiles(t, dir, kept...)

	// A directory with a matching name stays, and so does its content.
	subdir := filepath.Join(dir, "club.pre-migration-v00019-20261215-101500.123.db.tmp")
	if err := os.Mkdir(subdir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeFiles(t, subdir, "inside")

	// A symbolic link with a matching name stays, and so does its target.
	outside := t.TempDir()
	target := filepath.Join(outside, "target.db")
	if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "club.pre-migration-v00020-20261215-101500.123.db.tmp")
	sideLink := link + "-wal"
	haveLinks := os.Symlink(target, link) == nil && os.Symlink(target, sideLink) == nil
	if !haveLinks {
		t.Log("symbolic links are not available here; that part is not checked")
	}

	logs := captureLog(t)
	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, joinAll(dir, gone)...)
	for _, name := range kept {
		assertContent(t, filepath.Join(dir, name), name)
	}
	assertContent(t, filepath.Join(subdir, "inside"), "inside")
	if haveLinks {
		for _, l := range []string{link, sideLink} {
			if fi, err := os.Lstat(l); err != nil || fi.Mode()&os.ModeSymlink == 0 {
				t.Errorf("symbolic link %s was removed or changed: %v", filepath.Base(l), err)
			}
		}
		assertContent(t, target, "target")
	}
	assertLogHasNoDir(t, logs, dir)
}

func TestAutomaticBackupVersion(t *testing.T) {
	path := filepath.Join("dir", "club.db")
	for name, want := range map[string]int64{
		"club.pre-migration-v00017-20261215-101500.123.db":  17,
		"club.pre-migration-v00016-20261214-090000-1.db":    16,
		"club.pre-migration-v123456-20261215-101500.123.db": 123456,
		"club.pre-uuid-20261215-101500.db":                  0,
	} {
		if got, ok := automaticBackupVersion(path, name); !ok || got != want {
			t.Errorf("automaticBackupVersion(%s) = %d, %v, want %d", name, got, ok, want)
		}
	}
	// A version that does not fit int64 is no backup name of this app.
	if _, ok := automaticBackupVersion(path, "club.pre-migration-v99999999999999999999-20261215-101500.123.db"); ok {
		t.Error("an overflowing version counts as a backup name")
	}
}

func TestRemoveLeftoverTempBackupsOnlyLogsFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	databaseAt(t, 17, nil)
	stuck := "club.pre-migration-v00017-20261215-101500.123.db.tmp"
	other := "club.pre-migration-v00017-20261215-101600.123.db.tmp"
	writeFiles(t, dir, stuck, stuck+"-wal", other)

	errRemove := &os.PathError{Op: "remove", Path: filepath.Join(dir, stuck), Err: syscall.EACCES}
	replaceHook(t, &removeFile, func(name string) error {
		if filepath.Base(name) == stuck {
			return errRemove
		}
		return os.Remove(name)
	})
	logs := captureLog(t)

	removeLeftoverTempBackups(context.Background(), path)

	// The journal file stays with the copy it belongs to.
	assertContent(t, filepath.Join(dir, stuck), stuck)
	assertContent(t, filepath.Join(dir, stuck+"-wal"), stuck+"-wal")
	assertMissing(t, filepath.Join(dir, other))
	out := logs.String()
	if !strings.Contains(out, stuck) || !strings.Contains(out, syscall.EACCES.Error()) {
		t.Errorf("log does not name the file and the cause:\n%s", out)
	}
	assertLogHasNoDir(t, logs, dir)
}

func TestRemoveLeftoverTempBackupsWithoutFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "club.db")
	logs := captureLog(t)
	removeLeftoverTempBackups(context.Background(), path)
	if logs.Len() != 0 {
		t.Errorf("a missing folder is logged: %s", logs.String())
	}
}

// If moveNoReplace linked the backup but could not remove the .tmp name, the
// .tmp is a second name of the finished backup. Removing it leaves the backup
// as it is.
func TestRemoveLeftoverTempBackupsKeepsBackupBehindSecondName(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	backup := filepath.Join(dir, "club.pre-migration-v00017-20261215-101500.123.db")
	if err := os.WriteFile(backup, []byte("backup"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmp := backup + tempBackupSuffix
	if err := os.Link(backup, tmp); err != nil {
		t.Fatalf("hard links are needed for this test: %v", err)
	}
	same, err := sameFile(tmp, backup)
	if err != nil || !same {
		t.Fatalf("sameFile = %v, %v, want true", same, err)
	}
	// The schema version is not needed to tell that.
	databaseAt(t, 0, errors.New("schema version must not be needed"))
	logs := captureLog(t)

	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, tmp)
	assertContent(t, backup, "backup")
	if !strings.Contains(logs.String(), "second name") {
		t.Errorf("log does not say the leftover was a second name of the backup:\n%s", logs.String())
	}
}

func TestOpenRemovesLeftoverTempBackupsWithoutPendingMigrations(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	writeDBAtVersion(t, path, latest)
	// An aborted copy of the database at its current version.
	leftover := filepath.Join(dir, backupName(latest, "20261201-080000.000")+tempBackupSuffix)
	writeFiles(t, dir, filepath.Base(leftover), filepath.Base(leftover)+"-journal")

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	assertMissing(t, leftover, leftover+"-journal")
}

// A full disk while the new backup is written stops the update, but the
// leftover of an earlier attempt is gone all the same.
func TestOpenRemovesLeftoverTempBackupsWhenBackupFailsWithFullDisk(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	leftover := filepath.Join(dir, backupName(prev, "20261201-080000.000")+tempBackupSuffix)
	orphan := filepath.Join(dir, backupName(prev, "20261202-080000.000")+tempBackupSuffix+"-wal")
	writeFiles(t, dir, filepath.Base(leftover), filepath.Base(orphan))

	replaceHook(t, &syncBackupFile, func(string) error {
		return &os.PathError{Op: "sync", Path: "x", Err: syscall.ENOSPC}
	})

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("error %v does not carry ENOSPC", err)
	}
	assertMissing(t, leftover, orphan)
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed backup: %v", got)
	}
}

// Power loss right after a migration where the directory cannot be flushed
// (Windows, some network drives): the backup's name is lost, the checked .tmp
// survives. It is the only backup from before the migration, so the next
// start keeps it under the backup name instead of deleting it.
func TestOpenKeepsLeftoverAsBackupAfterMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	latest, err := LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	writeDBAtVersion(t, path, latest)
	backup := filepath.Join(dir, backupName(prev, "20261201-080000.000"))
	tmp := backup + tempBackupSuffix
	copyDBAtVersion(t, tmp, prev)
	writeFiles(t, dir, filepath.Base(tmp)+"-wal", filepath.Base(tmp)+"-shm")
	logs := captureLog(t)

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer conn.Close()

	assertMissing(t, tmp, tmp+"-wal", tmp+"-shm")
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("kept backup has schema version %d, want %d", v, prev)
	}
	if !strings.Contains(logs.String(), "as backup "+filepath.Base(backup)) {
		t.Errorf("log does not say the copy was kept as backup:\n%s", logs.String())
	}
	assertLogHasNoDir(t, logs, dir)
}

// The copy of a legacy database holds no schema version; once the database
// was migrated it is kept like a pre-migration backup.
func TestRemoveLeftoverTempBackupsKeepsLegacyCopyAfterMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeDBAtVersion(t, path, previousVersion(t))
	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")
	tmp := backup + tempBackupSuffix
	writeLegacyDB(t, tmp)

	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, tmp)
	conn, err := openForCheck(backup)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if legacy, err := hasLegacySchema(context.Background(), conn); err != nil || !legacy {
		t.Errorf("kept legacy copy has no legacy schema: %v, %v", legacy, err)
	}
}

// A legacy database that was not migrated yet holds everything its aborted
// copy holds.
func TestRemoveLeftoverTempBackupsDeletesLegacyCopyBeforeMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	tmp := filepath.Join(dir, "club.pre-uuid-20261215-101500.db.tmp")
	writeFiles(t, dir, filepath.Base(tmp))

	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, tmp)
}

// Whenever keeping the copy as the backup is not possible, it and its journal
// files stay exactly as they are: no copy that may be the only backup is ever
// deleted after a migration.
func TestRemoveLeftoverTempBackupsKeepsCopyItCannotPreserve(t *testing.T) {
	const name = "club.pre-migration-v00004-20261201-080000.000.db"
	errFlush := &os.PathError{Op: "sync", Path: "x", Err: syscall.EIO}
	for _, tc := range []struct {
		desc      string
		setup     func(t *testing.T, dir string)
		nameTaken bool
		message   string
	}{
		{
			desc: "schema version unknown",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 0, &os.PathError{Op: "open", Path: filepath.Join(dir, "club.db"), Err: syscall.EACCES})
			},
			message: "schema version of the database could not be read",
		},
		{
			desc: "check fails",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 5, nil)
			},
			message: "check:",
		},
		{
			desc: "database version lower than in the name, check fails",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 3, nil)
			},
			message: "older than the copy",
		},
		{
			desc: "backup name taken by another file",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 5, nil)
				writeFiles(t, dir, name)
			},
			nameTaken: true,
			message:   "another file has the backup name",
		},
		{
			desc: "journal file next to the copy",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 5, nil)
				writeFiles(t, dir, name+tempBackupSuffix+"-journal")
				replaceHook(t, &verifyBackup, func(context.Context, string, int64) error {
					t.Error("a copy with a -journal file was opened")
					return nil
				})
			},
			message: "-journal",
		},
		{
			desc: "flush fails",
			setup: func(t *testing.T, dir string) {
				databaseAt(t, 5, nil)
				replaceHook(t, &verifyBackup, func(context.Context, string, int64) error { return nil })
				replaceHook(t, &syncBackupFile, func(string) error { return errFlush })
			},
			message: syscall.EIO.Error(),
		},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "club.db")
			tmp := name + tempBackupSuffix
			writeFiles(t, dir, tmp, tmp+"-wal", tmp+"-shm")
			tc.setup(t, dir)
			logs := captureLog(t)

			removeLeftoverTempBackups(context.Background(), path)

			for _, n := range []string{tmp, tmp + "-wal", tmp + "-shm"} {
				assertContent(t, filepath.Join(dir, n), n)
			}
			if tc.nameTaken {
				assertContent(t, filepath.Join(dir, name), name)
			} else {
				assertMissing(t, filepath.Join(dir, name))
			}
			out := logs.String()
			if !strings.Contains(out, "kept leftover temporary backup "+tmp) || !strings.Contains(out, tc.message) {
				t.Errorf("log does not say the copy was kept and why (%q):\n%s", tc.message, out)
			}
			assertLogHasNoDir(t, logs, dir)
		})
	}
}

// A database older than the copy (a restored older backup, a replaced or
// empty file) does not hold what the copy holds: the copy is kept as the
// backup, not deleted.
func TestRemoveLeftoverTempBackupsKeepsCopyNewerThanDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev-1)
	backup := filepath.Join(dir, backupName(prev, "20261201-080000.000"))
	tmp := backup + tempBackupSuffix
	copyDBAtVersion(t, tmp, prev)
	logs := captureLog(t)

	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, tmp)
	if v := schemaVersion(t, backup); v != prev {
		t.Errorf("kept backup has schema version %d, want %d", v, prev)
	}
	if out := logs.String(); !strings.Contains(out, "as backup "+filepath.Base(backup)) || !strings.Contains(out, "older than the copy") {
		t.Errorf("log does not say the copy was kept as backup and why:\n%s", out)
	}
	assertLogHasNoDir(t, logs, dir)
}

// os.Link and os.Rename fail with an *os.LinkError that names both full
// paths; the log line keeps only the cause.
func TestPreserveLeftoverLogsNoDirectoryOnLinkOrRenameError(t *testing.T) {
	const name = "club.pre-migration-v00004-20261201-080000.000.db"
	for _, tc := range []struct {
		desc  string
		link  func(tmp, dest string) error
		cause error
	}{
		{
			desc: "link finds the name taken",
			link: func(tmp, dest string) error {
				return &os.LinkError{Op: "link", Old: tmp, New: dest, Err: syscall.EEXIST}
			},
			cause: syscall.EEXIST,
		},
		{
			desc: "rename fails after link is not supported",
			link: func(tmp, dest string) error {
				// The copy vanishes, so the fallback os.Rename fails too.
				if err := os.Rename(tmp, tmp+".aside"); err != nil {
					return err
				}
				return &os.LinkError{Op: "link", Old: tmp, New: dest, Err: syscall.EPERM}
			},
			cause: syscall.ENOENT,
		},
	} {
		t.Run(tc.desc, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "club.db")
			writeFiles(t, dir, name+tempBackupSuffix)
			databaseAt(t, 5, nil)
			replaceHook(t, &verifyBackup, func(context.Context, string, int64) error { return nil })
			replaceHook(t, &linkFile, tc.link)
			logs := captureLog(t)

			removeLeftoverTempBackups(context.Background(), path)

			out := logs.String()
			if !strings.Contains(out, "kept leftover temporary backup "+name+tempBackupSuffix) || !strings.Contains(out, tc.cause.Error()) {
				t.Errorf("log does not say the copy was kept and why (%v):\n%s", tc.cause, out)
			}
			assertLogHasNoDir(t, logs, dir)
			assertMissing(t, filepath.Join(dir, name))
		})
	}
}

func TestWithoutPath(t *testing.T) {
	for _, err := range []error{
		&os.PathError{Op: "open", Path: "/home/erika/club.db", Err: syscall.EACCES},
		&os.LinkError{Op: "rename", Old: "/home/erika/a", New: "/home/erika/b", Err: syscall.EACCES},
		fmt.Errorf("rename: %w", &os.LinkError{Op: "link", Old: "/home/erika/a", New: "/home/erika/b", Err: syscall.EACCES}),
	} {
		if got := withoutPath(err); got != syscall.EACCES {
			t.Errorf("withoutPath(%v) = %v, want %v", err, got, syscall.EACCES)
		}
	}
	other := errors.New("no path here")
	if got := withoutPath(other); got != other {
		t.Errorf("withoutPath(%v) = %v, want it unchanged", other, got)
	}
}

// Without the database next to them, copies cannot be judged and stay.
func TestRemoveLeftoverTempBackupsKeepsCopyWithoutDatabase(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	tmp := "club.pre-migration-v00004-20261201-080000.000.db.tmp"
	writeFiles(t, dir, tmp)

	removeLeftoverTempBackups(context.Background(), path)

	assertContent(t, filepath.Join(dir, tmp), tmp)
}

// Once the copy has its backup name, a failed directory flush is only logged:
// the backup is never removed again.
func TestRemoveLeftoverTempBackupsKeepsBackupWhenDirFlushFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	backup := filepath.Join(dir, "club.pre-migration-v00004-20261201-080000.000.db")
	writeFiles(t, dir, filepath.Base(backup)+tempBackupSuffix)
	databaseAt(t, 5, nil)
	replaceHook(t, &verifyBackup, func(context.Context, string, int64) error { return nil })
	replaceHook(t, &syncBackupDir, func(string) error {
		return &os.PathError{Op: "sync", Path: dir, Err: syscall.EIO}
	})
	logs := captureLog(t)

	removeLeftoverTempBackups(context.Background(), path)

	assertMissing(t, backup+tempBackupSuffix)
	assertContent(t, backup, filepath.Base(backup)+tempBackupSuffix)
	if !strings.Contains(logs.String(), syscall.EIO.Error()) {
		t.Errorf("failed directory flush is not logged:\n%s", logs.String())
	}
	assertLogHasNoDir(t, logs, dir)
}

func TestReadDatabaseVersion(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	prev := previousVersion(t)

	current := filepath.Join(dir, "current.db")
	writeDBAtVersion(t, current, prev)
	if v, err := readDatabaseVersion(ctx, current); err != nil || v != prev {
		t.Errorf("readDatabaseVersion = %d, %v, want %d", v, err, prev)
	}
	legacy := filepath.Join(dir, "legacy.db")
	writeLegacyDB(t, legacy)
	if v, err := readDatabaseVersion(ctx, legacy); err != nil || v != 0 {
		t.Errorf("readDatabaseVersion of a legacy database = %d, %v, want 0", v, err)
	}
	if _, err := readDatabaseVersion(ctx, filepath.Join(dir, "missing.db")); err == nil {
		t.Error("readDatabaseVersion of a missing file succeeded")
	}
	writeFiles(t, dir, "garbage.db")
	if _, err := readDatabaseVersion(ctx, filepath.Join(dir, "garbage.db")); err == nil {
		t.Error("readDatabaseVersion of a file that is no database succeeded")
	}
}
