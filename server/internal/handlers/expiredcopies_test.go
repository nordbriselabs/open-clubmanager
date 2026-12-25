package handlers

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Names of the unencrypted copies other than pre-restore copies that the app
// leaves next to club.db, made at the given time.

func restoreOldName(created time.Time) string {
	return "club.db.restore-old-" + created.UTC().Format(copyStampLayout)
}

func restoreFailedName(created time.Time) string {
	return "club.db.restore-failed-" + created.UTC().Format(copyStampLayout)
}

func discardedRestoreName(created time.Time) string {
	return "club.db.discarded-restore-" + created.UTC().Format(copyStampLayout)
}

func preUUIDName(created time.Time) string {
	return "club" + dbpkg.LegacyBackupInfix + created.UTC().Format(dbpkg.LegacyBackupStampLayout) + ".db"
}

// foreignFiles are files next to club.db that are no expired copy of it:
// copies of other databases, malformed time stamps, the files of a restore in
// progress, staging files, pre-migration backups. They are never deleted.
var foreignFiles = []string{
	"club.db.restore-old",
	"club.db.restore-old-wal",
	"club.db.restore-old-2020",
	"club.db.restore-old-20201399-000000.000",
	"club.db.restore-old-20200101-000000.000.bak",
	"other.db.restore-old-20200101-000000.000",
	"club.db.restore-failed-20200101-000000",
	"other.db.restore-failed-20200101-000000.000-wal",
	"club.db.discarded-restore-20200101-000000",
	"other.db.discarded-restore-20200101-000000.000",
	"club.discarded-restore-20200101-000000.000.db",
	"club.restore-old-20200101-000000.000",
	"club.db.restore-12345",
	"club.pre-uuid-20200101-000000.000.db",
	"club.pre-uuid-20200101-000000.db.bak",
	"club.pre-uuid-20201399-000000.db",
	"other.pre-uuid-20200101-000000.db",
	"club.db.pre-uuid-20200101-000000.db",
	"club.pre-migration-v00017-20200101-000000.000.db",
	"club.pre-migration-v00017-20200101-000000.000.db-wal",
	"club.db.bak",
	"club-vor-beitritt-20200101.db",
	"club-vor-beitritt-20201399-000000.000.db",
	"club-vor-beitritt-20200101-000000.000.db.bak",
	"club-vor-beitritt-20200101-000000.sqlite",
	"other-vor-beitritt-20200101-000000.db",
	"other-vor-neuanlegen-20200101-000000.000.db",
}

func TestRemoveExpiredCopiesOfEveryKind(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	old, young := daysAgo(31), daysAgo(29)
	expiredFiles := []string{
		restoreOldName(old), restoreOldName(old) + "-wal", restoreOldName(old) + "-shm", restoreOldName(old) + "-journal",
		restoreFailedName(old) + "-wal", restoreFailedName(old) + "-journal",
		discardedRestoreName(old), discardedRestoreName(old) + "-wal",
		preUUIDName(old), preUUIDName(old) + "-wal",
		restoreOldName(expiryNow.Add(-preRestoreRetention)),
		preUUIDName(daysAgo(400)),
	}
	youngFiles := []string{
		restoreOldName(young), restoreOldName(young) + "-wal",
		restoreFailedName(young) + "-wal",
		discardedRestoreName(young),
		preUUIDName(young),
		preUUIDName(expiryNow.Add(time.Hour)),
	}
	createFiles(t, dir, expiredFiles...)
	createFiles(t, dir, youngFiles...)
	createFiles(t, dir, foreignFiles...)
	asDir := preUUIDName(daysAgo(60))
	if err := os.Mkdir(filepath.Join(dir, asDir), 0o700); err != nil {
		t.Fatal(err)
	}

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, expiredFiles...)
	assertExist(t, dir, youngFiles...)
	assertExist(t, dir, foreignFiles...)
	assertExist(t, dir, "club.db", asDir)
	insertMarker(t, conn, "still-open@example.org")
}

// The name comes from the code that makes the copy, not only from the test.
func TestRemoveExpiredCopiesFindsDiscardedBackupOfARestore(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	path, err := restoredBackupPath(dbPath, daysAgo(31))
	if err != nil {
		t.Fatal(err)
	}
	kept := discardedRestoreName(daysAgo(31))
	if path != filepath.Join(dir, kept) {
		t.Fatalf("copy named %s, want %s", path, kept)
	}
	createFiles(t, dir, kept, kept+"-wal")

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, kept, kept+"-wal")
}

// A taken name is never overwritten: the next millisecond is used.
func TestRestoredBackupPathSkipsTakenNames(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "club.db")
	now := time.Date(2026, 12, 15, 10, 15, 0, 123e6, time.UTC)
	createFiles(t, dir, discardedRestoreName(now)+"-wal", discardedRestoreName(now.Add(time.Millisecond))+".tmp")

	path, err := restoredBackupPath(dbPath, now)

	if want := filepath.Join(dir, discardedRestoreName(now.Add(2*time.Millisecond))); err != nil || path != want {
		t.Errorf("restoredBackupPath = %s, %v; want %s", path, err, want)
	}

	for i := range maxCopyNameTries {
		createFiles(t, dir, discardedRestoreName(now.Add(time.Duration(i)*time.Millisecond)))
	}
	if path, err := restoredBackupPath(dbPath, now); err == nil {
		t.Errorf("restoredBackupPath = %s although every name is taken", path)
	}
}

// The names come from the code that makes the copies, not only from the test.
func TestRemoveExpiredCopiesFindsLeftoversOfAnInterruptedRestore(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createFiles(t, dir, "club.db.restore-old", "club.db.restore-old-wal")
	if _, err := keepLeftovers(dbPath, daysAgo(31)); err != nil {
		t.Fatal(err)
	}
	kept := restoreOldName(daysAgo(31))
	assertExist(t, dir, kept, kept+"-wal")

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertGone(t, dir, kept, kept+"-wal")
}

func TestRemoveExpiredCopiesKeepsAllWhileSyncBlocked(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	createClub(t, conn, "TSV")
	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = 'unverified'`); err != nil {
		t.Fatal(err)
	}
	files := []string{
		restoreOldName(daysAgo(90)), restoreOldName(daysAgo(90)) + "-wal",
		restoreFailedName(daysAgo(90)) + "-wal",
		preUUIDName(daysAgo(90)),
		copyName(dbPath, daysAgo(90)),
	}
	createFiles(t, dir, files...)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertExist(t, dir, files...)

	if _, err := conn.Exec(`UPDATE sync_club SET restore_blocked = NULL`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, files...)
}

func TestRemoveExpiredCopiesKeepsAllWhenSyncStateUnknown(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	files := []string{
		restoreOldName(daysAgo(90)),
		restoreFailedName(daysAgo(90)) + "-journal",
		preUUIDName(daysAgo(90)),
	}
	createFiles(t, dir, files...)
	old := syncBlocked
	syncBlocked = func(context.Context, *sql.DB) (string, error) { return "", errors.New("damaged") }
	t.Cleanup(func() { syncBlocked = old })

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertExist(t, dir, files...)

	// Without an open database the state is unknown as well.
	RemoveExpiredCopies(context.Background(), nil, dbPath, expiryNow)
	assertExist(t, dir, files...)
}

// A .pre-uuid- copy is the only copy of the data in the old schema until the
// active database has been migrated.
func TestRemoveExpiredCopiesKeepsPreUUIDCopyUntilMigrated(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	preUUID := preUUIDName(daysAgo(90))
	restoreOld := restoreOldName(daysAgo(90))
	createFiles(t, dir, preUUID, preUUID+"-wal", restoreOld)
	if _, err := conn.Exec(`CREATE TABLE "Member" (id INTEGER PRIMARY KEY)`); err != nil {
		t.Fatal(err)
	}
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, preUUID, preUUID+"-wal")
	assertGone(t, dir, restoreOld)
	if out := logged.String(); !strings.Contains(out, "not migrated") || strings.Contains(out, dir) {
		t.Errorf("log: %q", out)
	}

	if _, err := conn.Exec(`DROP TABLE "Member"`); err != nil {
		t.Fatal(err)
	}
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, preUUID, preUUID+"-wal")
}

func TestRemoveExpiredCopiesKeepsPreUUIDCopyWhenSchemaUnreadable(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	preUUID := preUUIDName(daysAgo(90))
	restoreFailed := restoreFailedName(daysAgo(90)) + "-wal"
	createFiles(t, dir, preUUID, restoreFailed)
	old := legacySchema
	legacySchema = func(context.Context, *sql.DB) (bool, error) { return false, errors.New("damaged") }
	t.Cleanup(func() { legacySchema = old })

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	assertExist(t, dir, preUUID)
	assertGone(t, dir, restoreFailed)
}

func TestRemoveExpiredCopiesGoesOnAfterDeleteFails(t *testing.T) {
	dir, dbPath, conn := expiryEnv(t)
	stuck := restoreOldName(daysAgo(90))
	preUUID := preUUIDName(daysAgo(60))
	failed := restoreFailedName(daysAgo(60))
	createFiles(t, dir, stuck, stuck+"-wal", preUUID, failed+"-wal", failed+"-shm")
	failRemove(t, stuck+"-wal")
	failRemove(t, failed+"-shm")
	logged := captureLog(t)

	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)

	// The main file stays with its journal file.
	assertExist(t, dir, stuck, stuck+"-wal", failed+"-shm")
	assertGone(t, dir, preUUID)
	out := logged.String()
	if !strings.Contains(out, "could not delete") || !strings.Contains(out, stuck+"-wal") || !strings.Contains(out, failed+"-shm") {
		t.Errorf("failures not logged: %q", out)
	}
	if strings.Contains(out, dir) {
		t.Errorf("log names the directory: %q", out)
	}

	// The next start deletes what is left.
	removeFile = os.Remove
	RemoveExpiredCopies(context.Background(), conn, dbPath, expiryNow)
	assertGone(t, dir, stuck, stuck+"-wal", failed+"-wal", failed+"-shm")
}

func TestExpiredCopyKindsMatchTheirOwnNamesOnly(t *testing.T) {
	created := time.Date(2026, 12, 15, 10, 15, 0, 123e6, time.UTC)
	for _, dbPath := range []string{"/data/club.db", "/data/club", "/data/my.club.sqlite"} {
		base := filepath.Base(dbPath)
		ext := filepath.Ext(base)
		stem := strings.TrimSuffix(base, ext)
		names := map[*copyKind]string{
			&preRestoreKind:       filepath.Base(preRestorePath(dbPath, created)),
			&restoreOldKind:       base + ".restore-old-20261215-101500.123",
			&restoreFailedKind:    base + ".restore-failed-20261215-101500.123",
			&restoreAsideKind:     base + ".restore-aside-20261215-101500.123",
			&restoreDiscardedKind: base + ".discarded-restore-20261215-101500.123",
			&preUUIDKind:          stem + ".pre-uuid-20261215-101500" + ext,
			&joinKind:             stem + "-vor-beitritt-20261215-101500.123" + ext,
			&createKind:           stem + "-vor-neuanlegen-20261215-101500.123" + ext,
			&undatedJoinKind:      stem + "-vor-beitritt-20261215-101500.db",
			&undatedCreateKind:    stem + "-vor-neuanlegen-20261215-101500.db",
		}
		for kind, name := range names {
			for _, other := range slices.Concat(expiringKinds, undatedKinds) {
				got, ok := other.created(dbPath, name)
				if other != kind && ok {
					t.Errorf("%s: %s taken for a %s", dbPath, name, other.what)
				}
				want := created
				if other.layout == dbpkg.LegacyBackupStampLayout {
					want = created.Truncate(time.Second)
				}
				if other == kind && (!ok || !got.Equal(want)) {
					t.Errorf("%s: %s parsed as %v %v", dbPath, name, got, ok)
				}
			}
		}
	}
}
