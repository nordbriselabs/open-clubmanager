package handlers

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/pressly/goose/v3"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// Crash tests of a restore (#581). A crash is a copy of all files next to the
// database, taken while the restore stands at some step: that is what the
// next start of the app finds. The start is then run on that copy.

// crashImage copies the files in the folder of dbPath into a new folder and
// returns the path of the database in it. The -shm files are left out: SQLite
// builds them from the -wal again, and Windows keeps parts of them locked.
func crashImage(t *testing.T, dbPath string) string {
	t.Helper()
	dir := t.TempDir()
	entries, err := os.ReadDir(filepath.Dir(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), "-shm") {
			continue
		}
		data := readFile(t, filepath.Join(filepath.Dir(dbPath), entry.Name()))
		if err := os.WriteFile(filepath.Join(dir, entry.Name()), data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(dir, filepath.Base(dbPath))
}

// startApp does what main.go does with the database on every start.
func startApp(t *testing.T, dbPath string, now time.Time) *sql.DB {
	t.Helper()
	if err := RecoverInterruptedRestore(dbPath, now); err != nil {
		t.Fatalf("RecoverInterruptedRestore: %v", err)
	}
	RemoveRestoreStaging(dbPath)
	if _, err := os.Stat(dbPath); err != nil {
		t.Fatalf("no database on start: %v", err)
	}
	conn, err := dbpkg.Open(context.Background(), dbPath)
	if err != nil {
		t.Fatalf("open on start: %v", err)
	}
	t.Cleanup(func() { conn.Close() })
	RemoveExpiredCopies(context.Background(), conn, dbPath, now)
	return conn
}

// crashEnv is a restore environment whose current database is a club that
// went on after the backup was made: it wrote its fourth segment, which still
// waits for upload, took over the second ACL version, had an invite used and
// has read every scope.
type crashEnv struct {
	*restoreEnv
	deviceID string
	backup   []byte // of the same club, at an older schema version
	ownCopy  string // the current database's own pre-migration backup of that version
}

func execAll(t *testing.T, conn *sql.DB, stmts ...string) {
	t.Helper()
	for _, s := range stmts {
		if _, err := conn.Exec(s); err != nil {
			t.Fatalf("%s: %v", s, err)
		}
	}
}

func newCrashEnv(t *testing.T) *crashEnv {
	t.Helper()
	e := &crashEnv{restoreEnv: newRestoreEnv(t)}
	conn := e.api.conn
	c := createClub(t, conn, "TSV")
	e.deviceID = c.Device().ID
	setOwnSeq(t, conn, e.deviceID, 3)
	if _, err := c.CreateInvite(context.Background(), acl.RoleCoach, "", 0); err != nil {
		t.Fatal(err)
	}
	execAll(t, conn, `UPDATE sync_scopes SET unread = 0`)
	var version int64
	e.backup, version = asOlderBackup(t, snapshotOf(t, conn), 2)
	e.ownCopy = preMigrationName(version, "20261201-090000.000")
	createFiles(t, filepath.Dir(e.dbPath), e.ownCopy)

	setOwnSeq(t, conn, e.deviceID, 4)
	execAll(t, conn,
		`INSERT INTO sync_uploads (path, data) VALUES ('waiting', x'04')`,
		`INSERT INTO sync_acl (version, hash, body, sig) VALUES (2, 'sha256:acl2', x'00', x'00')`,
		`UPDATE sync_club SET acl_version = 2, acl_hash = 'sha256:acl2'`,
		`UPDATE sync_invites SET used_at = '2026-12-01T00:00:00Z', used_by = 'x'`)
	return e
}

// asOlderBackup turns a database file into one an app from behind schema
// versions earlier would have written, with restored@example.org as its only
// user. It returns the file and its version.
func asOlderBackup(t *testing.T, data []byte, behind int) ([]byte, int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "older.db")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS(migrationsDir))
	if err != nil {
		t.Fatal(err)
	}
	sources := provider.ListSources()
	version := sources[len(sources)-1-behind].Version
	if _, err := provider.DownTo(context.Background(), version); err != nil {
		t.Fatal(err)
	}
	execAll(t, conn, `DELETE FROM users`)
	insertMarker(t, conn, "restored@example.org")
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	return readFile(t, path), version
}

func countIn(t *testing.T, conn *sql.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// assertStarted checks the database a start left active after a crash: the
// previous one with everything in it, or the restored one with every mark of
// the previous one. It reports whether it is the restored one.
func (e *crashEnv) assertStarted(t *testing.T, conn *sql.DB, reason string) bool {
	t.Helper()
	got := markersIn(t, conn)
	if len(got) != 1 || (got[0] != "current@example.org" && got[0] != "restored@example.org") {
		t.Fatalf("users after the start: %v", got)
	}
	restored := got[0] == "restored@example.org"
	scopes, unread := countIn(t, conn, `SELECT COUNT(*) FROM sync_scopes`), countIn(t, conn, `SELECT COUNT(*) FROM sync_scopes WHERE unread = 1`)
	if scopes == 0 {
		t.Fatal("no scopes")
	}
	if restored && unread != scopes {
		t.Errorf("restored database in use with %d of %d scopes unread", unread, scopes)
	}
	if !restored && unread != 0 {
		t.Errorf("previous database changed: %d scopes unread", unread)
	}
	blocked, err := club.SyncBlocked(context.Background(), conn)
	if err != nil {
		t.Fatal(err)
	}
	if !restored {
		reason = ""
	}
	if blocked != reason {
		t.Errorf("sync blocked %q, want %q (restored: %v)", blocked, reason, restored)
	}
	if blocked != "" {
		if n := countIn(t, conn, `SELECT COUNT(*) FROM sync_restore_marks WHERE marks LIKE '%sha256:acl2%'`); n != 1 {
			t.Error("the marks of the previous database are not remembered")
		}
		return restored
	}
	for _, c := range []struct{ what, query string }{
		{"own seq 4", `SELECT COUNT(*) FROM sync_streams WHERE scope = 'finance' AND seq = 4 AND hash = 'sha256:seg4'`},
		{"waiting upload", `SELECT COUNT(*) FROM sync_uploads WHERE path = 'waiting' AND data = x'04'`},
		{"ACL version 2", `SELECT COUNT(*) FROM sync_club c JOIN sync_acl a ON a.version = c.acl_version WHERE c.acl_version = 2 AND c.acl_hash = a.hash`},
		{"used invite", `SELECT COUNT(*) FROM sync_invites WHERE used_at IS NOT NULL`},
	} {
		if n := countIn(t, conn, c.query); n != 1 {
			t.Errorf("%s missing (restored database: %v)", c.what, restored)
		}
	}
	return restored
}

// The app crashes after the restored database is open and migrated, before
// the sync state of the previous database was carried over. Without the fix,
// the restored database already stood at its place then, and the next start
// used it with the marks of the backup.
func TestCrashBeforeCarryOver(t *testing.T) {
	e := newCrashEnv(t)
	var image string
	old := carryOverSyncState
	carryOverSyncState = func(ctx context.Context, conn *sql.DB, prev *club.PreviousSyncState) (string, error) {
		image = crashImage(t, e.dbPath)
		return old(ctx, conn, prev)
	}
	t.Cleanup(func() { carryOverSyncState = old })

	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, e.backup})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	e.assertStarted(t, startApp(t, image, time.Now()), "")
	e.assertStarted(t, e.active(t), "")
}

// crashPoints restores backup and returns an image of the files for a crash at
// every step, in order.
func (e *crashEnv) crashPoints(t *testing.T, backup []byte) (steps []string, images map[string]string) {
	t.Helper()
	images = map[string]string{}
	crash := func(step string) {
		steps = append(steps, step)
		images[step] = crashImage(t, e.dbPath)
	}
	oldStep, oldOpen := restoreStep, openRestored
	restoreStep = crash
	openRestored = func(ctx context.Context, staged, backupPath string) (*sql.DB, dbpkg.RestoredBackup, error) {
		crash("copy being written")
		// The copy and its journal, cut off while they were written.
		half := filepath.Join(filepath.Dir(images["copy being written"]), filepath.Base(backupPath)+".tmp")
		writeFiles(t, map[string]string{half: "half a copy", half + "-journal": "journal"})

		// The copy is there and the first of two migrations is applied.
		conn, err := sql.Open("sqlite", staged+"?_pragma=journal_mode(WAL)")
		if err != nil {
			t.Fatal(err)
		}
		conn.SetMaxOpenConns(1)
		if _, err := conn.Exec(`VACUUM INTO ?`, backupPath); err != nil {
			t.Fatal(err)
		}
		provider, err := goose.NewProvider(goose.DialectSQLite3, conn, os.DirFS(migrationsDir))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := provider.UpByOne(ctx); err != nil {
			t.Fatal(err)
		}
		crash("migrating")
		if _, err := provider.Down(ctx); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(backupPath); err != nil {
			t.Fatal(err)
		}
		return oldOpen(ctx, staged, backupPath)
	}
	t.Cleanup(func() { restoreStep, openRestored = oldStep, oldOpen })
	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backup})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	crash("done")
	return steps, images
}

// Wherever a restore is cut off, the next start uses the previous database as
// it was, or the restored one with everything carried over (#581).
func TestCrashDuringRestore(t *testing.T) {
	// The first step from which on the restored database is used.
	const switched = "swapped"
	want := []string{"previous closed", "copy being written", "migrating", "migrated", "carried over", "prepared",
		"previous aside", switched, "backup adopted", "aside stamped", "done"}

	run := func(t *testing.T, e *crashEnv, backup []byte, reason string) {
		steps, images := e.crashPoints(t, backup)
		if strings.Join(steps, ",") != strings.Join(want, ",") {
			t.Fatalf("steps %v, want %v", steps, want)
		}
		restoredExpected := false
		for _, step := range steps {
			restoredExpected = restoredExpected || step == switched
			t.Run(step, func(t *testing.T) {
				dbPath := images[step]
				conn := startApp(t, dbPath, time.Now())
				if restored := e.assertStarted(t, conn, reason); restored != restoredExpected {
					t.Errorf("restored database in use: %v, want %v", restored, restoredExpected)
				}
				e.assertLeftovers(t, dbPath, restoredExpected, step == "backup adopted" || step == "aside stamped" || step == "done")
				if err := conn.Close(); err != nil {
					t.Fatal(err)
				}
				// The next start finds the same database.
				again := startApp(t, dbPath, time.Now().Add(preRestoreRetention+time.Hour))
				e.assertStarted(t, again, reason)
				if reason == "" || !restoredExpected {
					// No copy is kept for good; under a block none is deleted.
					if left, err := listCopies(dbPath, expiringKinds...); err != nil || len(left) != 0 {
						t.Errorf("copies after 30 days: %+v, %v", left, err)
					}
				}
			})
		}
		e.assertStarted(t, e.active(t), reason)
	}

	t.Run("same club", func(t *testing.T) {
		e := newCrashEnv(t)
		run(t, e, e.backup, "")
	})
	t.Run("other club", func(t *testing.T) {
		e := newCrashEnv(t)
		other, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
		if err != nil {
			t.Fatal(err)
		}
		defer other.Close()
		createClub(t, other, "FC")
		backup, _ := asOlderBackup(t, snapshotOf(t, other), 2)
		run(t, e, backup, club.BlockOtherClub)
	})
}

// assertLeftovers checks the files next to the database after the start that
// followed a crash: nothing of the prepared file is left, and the current
// database's own backup is replaced only once the switch was final.
func (e *crashEnv) assertLeftovers(t *testing.T, dbPath string, restored, adopted bool) {
	t.Helper()
	dir := filepath.Dir(dbPath)
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		rest, staging := strings.CutPrefix(entry.Name(), "club.db.restore-")
		if (staging && !strings.HasPrefix(rest, "old")) || strings.Contains(entry.Name(), ".tmp") {
			t.Errorf("left behind: %s", entry.Name())
		}
	}
	// Either moved back or given a time stamp, so that it expires (#586).
	assertNoAside(t, dbPath)
	added := newPreMigrationBackups(t, dir, []string{e.ownCopy})
	if adopted {
		assertGone(t, dir, e.ownCopy)
		if len(added) != 1 {
			t.Errorf("backups from before the migration: %v, want one", added)
		}
		return
	}
	assertExist(t, dir, e.ownCopy)
	if len(added) != 0 {
		t.Errorf("the copy of the restored database counts as a backup of the previous one: %v", added)
	}
}

// Right before the switch, the main file of the prepared database alone holds
// the carry-over: nothing of it is only in the -wal.
func TestRestoreIsCompleteInMainFileBeforeSwitch(t *testing.T) {
	e := newCrashEnv(t)
	_, images := e.crashPoints(t, e.backup)
	staged, err := filepath.Glob(images["prepared"] + ".restore-[0-9]*")
	if err != nil {
		t.Fatal(err)
	}
	var checked int
	for _, path := range staged {
		data := readFile(t, path)
		if strings.HasSuffix(path, "-wal") {
			if len(data) > 0 {
				t.Errorf("%d bytes in %s", len(data), filepath.Base(path))
			}
			continue
		}
		if !strings.HasPrefix(string(data), "SQLite format 3") {
			continue // the uploaded archive
		}
		checked++
		alone := filepath.Join(t.TempDir(), "club.db")
		if err := os.WriteFile(alone, data, 0o600); err != nil {
			t.Fatal(err)
		}
		if !e.assertStarted(t, startApp(t, alone, time.Now()), "") {
			t.Error("the prepared file holds the previous database")
		}
	}
	if checked != 1 {
		t.Errorf("%d prepared databases found, want 1", checked)
	}
}

// If a step before the switch fails, the current database is not even moved,
// and it stays in use unchanged.
func TestRestoreFailingBeforeSwitchNeverMovesDatabase(t *testing.T) {
	for name, fail := range map[string]func(){
		"write to disk": func() {
			closeFlushed = func(_ context.Context, conn *sql.DB, _ string) error {
				conn.Close()
				return errors.New("disk full")
			}
		},
		"carry over": func() {
			carryOverSyncState = func(context.Context, *sql.DB, *club.PreviousSyncState) (string, error) {
				return "", errors.New("disk full")
			}
		},
		"migration": func() {
			openRestored = func(context.Context, string, string) (*sql.DB, dbpkg.RestoredBackup, error) {
				return nil, dbpkg.RestoredBackup{}, errors.New("migration failed")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			e := newCrashEnv(t)
			oldFlush, oldCarry, oldOpen, oldStep := closeFlushed, carryOverSyncState, openRestored, restoreStep
			t.Cleanup(func() {
				closeFlushed, carryOverSyncState, openRestored, restoreStep = oldFlush, oldCarry, oldOpen, oldStep
			})
			fail()
			restoreStep = func(step string) {
				if step == "previous aside" {
					t.Error("the current database was moved")
				}
			}
			status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, e.backup}))
			wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
			e.assertUntouched(t)
			if e.assertStarted(t, e.active(t), "") {
				t.Error("the restored database is in use")
			}
			assertExist(t, filepath.Dir(e.dbPath), e.ownCopy)
		})
	}
}

// If the restored database cannot be opened at its final place, the previous
// one is put back, and a crash while that is done is harmless too.
func TestRestoreFailingAfterSwitchRollsBack(t *testing.T) {
	e := newCrashEnv(t)
	old := openSwapped
	openSwapped = func(ctx context.Context, path string) (*sql.DB, error) {
		conn, err := old(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		conn.Close()
		// A journal file of the restored database that must never end up
		// next to the previous one.
		writeFiles(t, map[string]string{path + "-wal": "foreign"})
		return nil, errors.New("cannot open")
	}
	t.Cleanup(func() { openSwapped = old })

	status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, e.backup}))
	wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
	e.assertUntouched(t)
	if e.assertStarted(t, e.active(t), "") {
		t.Error("the restored database is in use")
	}
	if got := newPreMigrationBackups(t, filepath.Dir(e.dbPath), []string{e.ownCopy}); len(got) != 0 {
		t.Errorf("backups of the failed restore: %v", got)
	}
	assertExist(t, filepath.Dir(e.dbPath), e.ownCopy)
}

// removeSwapped deletes the main file last, so that a crash in between leaves
// a complete restored database and never a journal without its database.
func TestRemoveSwappedStopsBeforeMainFile(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "club.db")
	writeFiles(t, map[string]string{dbPath: "restored"})
	// A folder that is not empty cannot be removed like a file.
	if err := os.MkdirAll(filepath.Join(dbPath+"-wal", "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := removeSwapped(dbPath); err == nil {
		t.Fatal("removeSwapped reported no error")
	}
	assertFiles(t, map[string]string{dbPath: "restored"})
}

// The previous database is deleted only once the renames are on disk. If that
// is not sure, it is kept as a copy that expires.
func TestRestoreKeepsPreviousAsideWhenDirectorySyncFails(t *testing.T) {
	e := newCrashEnv(t)
	old := syncDir
	syncDir = func(string) error {
		assertExist(t, filepath.Dir(e.dbPath), "club.db.restore-old")
		return errors.New("i/o error")
	}
	t.Cleanup(func() { syncDir = old })

	if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, e.backup})); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if !e.assertStarted(t, e.active(t), "") {
		t.Error("the restored database is not in use")
	}
	kept, err := listCopies(e.dbPath, &restoreOldKind)
	if err != nil || len(kept) != 1 {
		t.Fatalf("previous database kept aside: %+v, %v; want one copy", kept, err)
	}
	if got := markersInFile(t, filepath.Join(filepath.Dir(e.dbPath), kept[0].name)); len(got) != 1 || got[0] != "current@example.org" {
		t.Errorf("kept copy holds %v", got)
	}
}

// The copy of a database in the pre-UUID schema is handled the same way: it
// expires if the restore fails, and gets its usual name if it succeeds.
func TestRestoreOfLegacyBackupNamesItsCopy(t *testing.T) {
	backup := prismaBackupDB(t, createdByServer, true, "delete")
	copies := func(t *testing.T, e *restoreEnv, kind *copyKind) int {
		t.Helper()
		list, err := listCopies(e.dbPath, kind)
		if err != nil {
			t.Fatal(err)
		}
		return len(list)
	}
	t.Run("restored", func(t *testing.T) {
		e := newRestoreEnv(t)
		if status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backup})); status != http.StatusOK {
			t.Fatalf("status %d: %s", status, resp.Error)
		}
		if n, m := copies(t, e, &preUUIDKind), copies(t, e, &restoreDiscardedKind); n != 1 || m != 0 {
			t.Errorf("%d .pre-uuid- and %d .discarded-restore- copies, want 1 and 0", n, m)
		}
	})
	t.Run("failed", func(t *testing.T) {
		e := newRestoreEnv(t)
		old := carryOverSyncState
		carryOverSyncState = func(context.Context, *sql.DB, *club.PreviousSyncState) (string, error) {
			return "", errors.New("disk full")
		}
		t.Cleanup(func() { carryOverSyncState = old })
		status, resp := e.restore(t, zipOf(t, zipEntry{backupEntry, backup}))
		wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_FAILED")
		e.assertUntouched(t)
		if n, m := copies(t, e, &preUUIDKind), copies(t, e, &restoreDiscardedKind); n != 0 || m != 1 {
			t.Errorf("%d .pre-uuid- and %d .discarded-restore- copies, want 0 and 1", n, m)
		}
	})
}
