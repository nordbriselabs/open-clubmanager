package db

import (
	"context"
	"errors"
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

func TestRemoveLeftoverTempBackups(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")

	gone := []string{
		// New format, with all side files.
		"club.pre-migration-v00017-20261215-101500.123.db.tmp",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-wal",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-shm",
		"club.pre-migration-v00017-20261215-101500.123.db.tmp-journal",
		// With a counter.
		"club.pre-migration-v00017-20261215-101500.123-2.db.tmp",
		// Old format without milliseconds.
		"club.pre-migration-v00016-20261214-090000.db.tmp",
		"club.pre-migration-v00016-20261214-090000-1.db.tmp",
		// Copy of a legacy database.
		"club.pre-uuid-20261215-101500.db.tmp",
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
	removeLeftoverTempBackups(path)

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
	if strings.Contains(logs.String(), dir) || strings.Contains(logs.String(), filepath.ToSlash(dir)) {
		t.Errorf("log names the directory:\n%s", logs.String())
	}
}

func TestRemoveLeftoverTempBackupsOnlyLogsFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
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

	removeLeftoverTempBackups(path)

	assertContent(t, filepath.Join(dir, stuck), stuck)
	assertMissing(t, filepath.Join(dir, stuck+"-wal"), filepath.Join(dir, other))
	out := logs.String()
	if !strings.Contains(out, stuck) || !strings.Contains(out, syscall.EACCES.Error()) {
		t.Errorf("log does not name the file and the cause:\n%s", out)
	}
	if strings.Contains(out, dir) || strings.Contains(out, filepath.ToSlash(dir)) {
		t.Errorf("log names the directory:\n%s", out)
	}
}

func TestRemoveLeftoverTempBackupsWithoutFolder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "club.db")
	logs := captureLog(t)
	removeLeftoverTempBackups(path)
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
	logs := captureLog(t)

	removeLeftoverTempBackups(path)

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
	leftover := filepath.Join(dir, backupName(latest-1, "20261201-080000.000")+tempBackupSuffix)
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
