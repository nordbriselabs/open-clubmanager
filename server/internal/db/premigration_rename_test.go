package db

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// openForBackup opens the database at path and a migration provider for it,
// for tests that call backupBeforeMigration directly: Open would rotate
// other backups of the same schema version away afterwards.
func openForBackup(t *testing.T, path string) (*sql.DB, *goose.Provider) {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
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

func replaceLink(t *testing.T, link func(oldname, newname string) error) {
	t.Helper()
	orig := linkFile
	linkFile = link
	t.Cleanup(func() { linkFile = orig })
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
	replaceLink(t, func(oldname, newname string) error {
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
	replaceLink(t, func(oldname, newname string) error {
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

func TestOpenDoesNotMigrateWhenFlushingBackupDirFails(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	errFlush := errors.New("flush failed")
	orig := syncBackupDir
	syncBackupDir = func(string) error { return errFlush }
	t.Cleanup(func() { syncBackupDir = orig })

	conn, err := Open(context.Background(), path)
	if conn != nil {
		conn.Close()
	}
	assertNotMigrated(t, path, prev, err)
	if !errors.Is(err, errFlush) {
		t.Errorf("error %v does not carry the cause", err)
	}
	// A backup that may not survive a power loss is not kept.
	if got := preMigrationBackups(t, dir); len(got) != 0 {
		t.Errorf("files left after a failed flush: %v", got)
	}
}

func TestOpenRemovesLeftoverTemporaryBackups(t *testing.T) {
	// A copy cut off by a crash holds all member and bank data in clear
	// text. After the next backup was written, such leftovers of this
	// database are deleted; nothing else is touched.
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	stale := []string{
		backupName(prev, "20261201-080000.000") + ".tmp",
		backupName(1, "20240101-000000") + ".tmp", // name from before milliseconds
		"club.pre-uuid-20240101-000000.db.tmp",
	}
	staleSide := backupName(prev, "20261201-080000.000") + ".tmp-wal"
	kept := []string{
		"other.pre-migration-v00001-20240101-000000.000.db.tmp", // another database
		"club.pre-migration-v00001-20240101-000000.000.db.tmp.bak",
		"club.pre-migration-vX-20240101-000000.000.db.tmp",
		"club.pre-restore-20240101-000000.db.tmp",
		"club.db.tmp",
	}
	for _, name := range append(append(append([]string{}, stale...), kept...), staleSide) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Not regular files: a directory and a symbolic link with a matching
	// name stay, and so does the link's target.
	dirName := backupName(2, "20240101-000000.000") + ".tmp"
	if err := os.Mkdir(filepath.Join(dir, dirName), 0o700); err != nil {
		t.Fatal(err)
	}
	linkName := backupName(3, "20240101-000000.000") + ".tmp"
	target := filepath.Join(t.TempDir(), "target.db")
	if err := os.WriteFile(target, []byte("target"), 0o600); err != nil {
		t.Fatal(err)
	}
	haveSymlink := runtime.GOOS != "windows"
	if haveSymlink {
		if err := os.Symlink(target, filepath.Join(dir, linkName)); err != nil {
			t.Fatal(err)
		}
	}

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()

	for _, name := range append(stale, staleSide) {
		assertMissing(t, filepath.Join(dir, name))
	}
	for _, name := range kept {
		assertContent(t, filepath.Join(dir, name), name)
	}
	if fi, err := os.Lstat(filepath.Join(dir, dirName)); err != nil || !fi.IsDir() {
		t.Errorf("directory %s removed: %v", dirName, err)
	}
	if haveSymlink {
		if _, err := os.Lstat(filepath.Join(dir, linkName)); err != nil {
			t.Errorf("symbolic link %s removed: %v", linkName, err)
		}
	}
	assertContent(t, target, "target")
	if _, err := os.Stat(filepath.Join(dir, backupName(prev, "20261215-101500.000"))); err != nil {
		t.Errorf("new backup missing: %v", err)
	}
}

func TestLeftoverCleanupOnlyLogsFailures(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	prev := previousVersion(t)
	writeDBAtVersion(t, path, prev)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))

	stuck := filepath.Join(dir, backupName(prev, "20261201-080000.000")+".tmp")
	other := filepath.Join(dir, backupName(prev, "20261202-080000.000")+".tmp")
	for _, name := range []string{stuck, other} {
		if err := os.WriteFile(name, []byte("copy"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	orig := removeFile
	removeFile = func(name string) error {
		if name == stuck {
			return fs.ErrPermission
		}
		return orig(name)
	}
	t.Cleanup(func() { removeFile = orig })

	conn, err := Open(context.Background(), path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	conn.Close()
	latest, _ := LatestVersion()
	if v := schemaVersion(t, path); v != latest {
		t.Errorf("database schema version = %d, want %d", v, latest)
	}
	assertContent(t, stuck, "copy")
	assertMissing(t, other)
}

func TestLegacyBackupIsCheckedBeforeMigration(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	fixNow(t, time.Date(2026, 12, 15, 10, 15, 0, 0, time.UTC))
	backup := filepath.Join(dir, "club.pre-uuid-20261215-101500.db")

	orig := verifyLegacyBackup
	var checked string
	verifyLegacyBackup = func(ctx context.Context, p string) error {
		checked = p
		if err := orig(ctx, p); err != nil {
			t.Errorf("temporary legacy copy is not intact: %v", err)
		}
		return ErrCorrupt
	}
	t.Cleanup(func() { verifyLegacyBackup = orig })

	conn, err := Open(context.Background(), path)
	if err == nil {
		conn.Close()
		t.Fatal("Open succeeded although the legacy backup failed its check")
	}
	if !errors.Is(err, ErrCorrupt) {
		t.Errorf("error %v does not carry the cause", err)
	}
	if checked != backup+".tmp" {
		t.Errorf("checked %q, want %q", checked, backup+".tmp")
	}
	assertMissing(t, backup, backup+".tmp")
	l, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	if ok, _ := tableExists(context.Background(), l, "Member"); !ok {
		t.Error("legacy table Member is gone after a failed backup")
	}
}

func TestVerifyLegacyBackupFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "club.db")
	writeLegacyDB(t, path)
	ctx := context.Background()

	if err := verifyLegacyBackupFile(ctx, path); err != nil {
		t.Errorf("intact legacy copy: %v", err)
	}
	garbage := filepath.Join(dir, "garbage.db")
	if err := os.WriteFile(garbage, []byte("not a database at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := verifyLegacyBackupFile(ctx, garbage); !errors.Is(err, ErrNotSQLite) {
		t.Errorf("garbage: err = %v, want ErrNotSQLite", err)
	}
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
	if err := verifyLegacyBackupFile(ctx, damaged); err == nil {
		t.Error("damaged legacy copy passed the check")
	}
}
