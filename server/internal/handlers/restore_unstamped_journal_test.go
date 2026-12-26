package handlers

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// Tests of a restore while a journal is still aside without a time stamp,
// because the start could not copy the database file (#695). The restore
// replaces the only database file the journal fits to.

// failDatabaseCopy makes the copy of the database file fail, as on a full
// disk. fix ends the trouble.
func failDatabaseCopy(t *testing.T) (fix func()) {
	t.Helper()
	old, oldOpen := keepDatabaseCopy, keepOpenDatabaseCopy
	fix = func() { keepDatabaseCopy, keepOpenDatabaseCopy = old, oldOpen }
	keepDatabaseCopy = func(string, string) error { return errors.New("disk full") }
	keepOpenDatabaseCopy = func(string, string) (func(), error) { return func() {}, errors.New("disk full") }
	t.Cleanup(fix)
	return fix
}

// assertNotKept checks that the only notice is the one for journal files that
// could not be kept yet, and that it names files.
func assertNotKept(t *testing.T, got []keptJournalNotice, files ...string) {
	t.Helper()
	if len(got) != 1 || got[0].ID != asideName || got[0].Kind != noticeJournalNotKept || !slices.Equal(got[0].Files, files) || !got[0].DeleteAfter.IsZero() {
		t.Errorf("notices %+v, want one for %v that could not be kept", got, files)
	}
}

// restoredBackup is a backup to restore.
func restoredBackup(t *testing.T) []byte {
	t.Helper()
	return zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")})
}

// filesAtRest is folderState without the journal of the open database, which
// SQLite may write at any time.
func filesAtRest(t *testing.T, dbPath string) map[string]string {
	t.Helper()
	state := folderState(t, filepath.Dir(dbPath))
	delete(state, filepath.Base(dbPath)+"-wal")
	delete(state, filepath.Base(dbPath)+"-shm")
	return state
}

// reopen opens the database at the configured path in the app.
func (e *restoreEnv) reopen(t *testing.T) {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), e.api.databasePath())
	if err != nil {
		t.Fatal(err)
	}
	e.api.conn, e.api.st = conn, store.New(conn)
}

// unstampedEnv is an app whose start found a journal aside and could not copy
// the database file: the database is open without the journal.
func unstampedEnv(t *testing.T) (e *restoreEnv, fix func()) {
	t.Helper()
	e = closedEnv(t)
	removeDBFiles(e.dbPath)
	writePartlyCheckpointed(t, e.dbPath, e.dbPath+asideSuffix)
	fix = failDatabaseCopy(t)
	if err := RecoverInterruptedRestore(e.dbPath, time.Now()); err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
		t.Fatalf("error %v, want one that lets the database open", err)
	}
	e.reopen(t)
	return e, fix
}

func TestRestoreKeepsUnstampedJournalWithItsDatabase(t *testing.T) {
	e, fix := unstampedEnv(t)
	before, wal := string(readFile(t, e.dbPath)), string(readFile(t, e.dbPath+asideSuffix+"-wal"))
	fix()

	if status, resp := e.restore(t, restoredBackup(t)); status != http.StatusOK {
		t.Fatalf("status %d: %s", status, resp.Error)
	}
	if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
		t.Errorf("active database: %v", got)
	}
	assertNoAside(t, e.dbPath)
	if copies, err := listCopies(e.dbPath, &restoreFailedKind); err != nil || len(copies) != 0 {
		t.Errorf("journal files with a time stamp but without the database: %+v, %v", copies, err)
	}
	got := noticesOf(t, e.dbPath)
	if len(got) != 1 || got[0].Kind != noticeJournalAside || len(got[0].Files) != 3 {
		t.Fatalf("notices %+v, want one for the journal with the database from before the restore", got)
	}
	main, keptWAL := got[0].Files[0], got[0].Files[1]
	if filepath.Dir(main) != filepath.Dir(e.dbPath) {
		t.Errorf("%s is not next to the database", main)
	}
	assertFiles(t, map[string]string{main: before, keptWAL: wal})
	if got := markersOfPair(t, main, keptWAL); !slices.Equal(got, previousMarkers) {
		t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
	}
	if len(e.api.openCopies) != 0 {
		t.Error("the replaced database file is still held open")
	}
}

// The journal cannot be kept with a copy of the database in the restore either:
// the disk is still full, or the journal cannot be renamed. Then nothing is
// replaced and nothing is moved, with or without an open database.
func TestRestoreChangesNothingIfUnstampedJournalCannotBeKept(t *testing.T) {
	for name, open := range map[string]bool{"open database": true, "database that did not open": false} {
		for what, stillBroken := range map[string]func(t *testing.T, fix func()) (fixed func()){
			"copy": func(_ *testing.T, fix func()) func() { return fix },
			"rename": func(t *testing.T, fix func()) func() {
				fix()
				works := renameFile
				failRename(t, func(from, _ string) bool { return from == asideName+"-wal" })
				return func() { renameFile = works }
			},
		} {
			t.Run(name+", "+what+" fails", func(t *testing.T) {
				e, fix := unstampedEnv(t)
				if !open {
					if err := e.api.conn.Close(); err != nil {
						t.Fatal(err)
					}
					e.api.conn, e.api.st = nil, nil
				}
				if open {
					// Entered since; it is in the journal of the open database.
					insertMarker(t, e.api.conn, "later@example.org")
				}
				fixed := stillBroken(t, fix)
				before := filesAtRest(t, e.dbPath)

				status, resp := e.restore(t, restoredBackup(t))
				wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_JOURNAL_NOT_KEPT")
				if after := filesAtRest(t, e.dbPath); !maps.Equal(after, before) {
					t.Errorf("files changed: %v, before %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(before)))
				}
				assertNotKept(t, noticesOf(t, e.dbPath), e.dbPath+asideSuffix+"-wal")
				if open {
					if got := e.markers(t); !slices.Equal(got, []string{"later@example.org"}) {
						t.Errorf("active database: %v, want the previous one", got)
					}
				} else if e.api.conn != nil {
					t.Error("a database is open")
				}

				// Once the trouble is over, the restore works and loses nothing.
				fixed()
				if status, resp := e.restore(t, restoredBackup(t)); status != http.StatusOK {
					t.Fatalf("status %d: %s", status, resp.Error)
				}
				got := noticesOf(t, e.dbPath)
				if len(got) != 1 || got[0].Kind != noticeJournalAside {
					t.Fatalf("notices %+v, want one for the kept pair", got)
				}
				if got := markersOfPair(t, got[0].Files[0], got[0].Files[1]); !slices.Equal(got, previousMarkers) {
					t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
				}
			})
		}
	}
}

// The configured path is a link, and an earlier version left the journal next to
// the link. The restore replaces the database at the target, so that journal
// needs its copy first, too.
func TestRestoreKeepsUnstampedJournalNextToLink(t *testing.T) {
	eachLink(t, func(t *testing.T, link, target string) {
		e := closedEnv(t)
		e.api.cfg.DatabasePath = link
		writePartlyCheckpointed(t, target, link+asideSuffix)
		before := string(readFile(t, target))
		fix := failDatabaseCopy(t)
		if err := RecoverInterruptedRestore(link, time.Now()); err == nil || errors.Is(err, ErrPreviousDatabaseAside) {
			t.Fatalf("error %v, want one that lets the database open", err)
		}
		e.reopen(t)
		links, targets := folderState(t, filepath.Dir(link)), filesAtRest(t, target)

		status, resp := e.restore(t, restoredBackup(t))
		wantCode(t, status, resp, http.StatusInternalServerError, "RESTORE_JOURNAL_NOT_KEPT")
		assertFolder(t, filepath.Dir(link), links)
		if after := filesAtRest(t, target); !maps.Equal(after, targets) {
			t.Errorf("files next to the database: %v, before %v", slices.Sorted(maps.Keys(after)), slices.Sorted(maps.Keys(targets)))
		}
		assertNotKept(t, noticesOf(t, link), link+asideSuffix+"-wal")

		fix()
		if status, resp := e.restore(t, restoredBackup(t)); status != http.StatusOK {
			t.Fatalf("status %d: %s", status, resp.Error)
		}
		assertNoAside(t, link)
		assertLink(t, link, target)
		got := noticesOf(t, link)
		if len(got) != 1 || got[0].Kind != noticeJournalAside || len(got[0].Files) != 3 {
			t.Fatalf("notices %+v, want one for the kept pair", got)
		}
		main, wal := got[0].Files[0], got[0].Files[1]
		if !dbpkg.SameFile(filepath.Dir(main), filepath.Dir(target)) || filepath.Dir(wal) != filepath.Dir(link) {
			t.Errorf("files %v, want the copy next to the database and the journal next to the link", got[0].Files)
		}
		assertFiles(t, map[string]string{main: before})
		if got := markersOfPair(t, main, wal); !slices.Equal(got, previousMarkers) {
			t.Errorf("users in the kept pair: %v, want %v", got, previousMarkers)
		}
	})
}

// What holds no changes, or has no database to go with, never stops a restore:
// it gets its time stamp without a copy, as before.
func TestRestoreNeedsNoCopyForJournalFilesWithoutDatabase(t *testing.T) {
	for name, tc := range map[string]struct {
		suffix   string
		database bool
	}{
		"index alone":             {"-shm", true},
		"no database at the path": {"-wal", false},
	} {
		t.Run(name, func(t *testing.T) {
			e := closedEnv(t)
			if !tc.database {
				removeDBFiles(e.dbPath)
			}
			writeFiles(t, map[string]string{e.dbPath + asideSuffix + tc.suffix: "aside"})
			if tc.database {
				e.reopen(t)
			}
			failDatabaseCopy(t)

			if status, resp := e.restore(t, restoredBackup(t)); status != http.StatusOK {
				t.Fatalf("status %d: %s", status, resp.Error)
			}
			assertNoAside(t, e.dbPath)
			copies, err := listCopies(e.dbPath, &restoreFailedKind, &restoreAsideKind)
			if err != nil || len(copies) != 1 || copies[0].kind != &restoreFailedKind || !slices.Equal(copies[0].files, []string{copies[0].name + tc.suffix}) {
				t.Errorf("kept files %+v, %v; want only the %s", copies, err, tc.suffix)
			}
			if got := noticesOf(t, e.dbPath); len(got) != 0 {
				t.Errorf("notices %+v, want none", got)
			}
		})
	}
}

// The notice for a journal that could not be kept has no date: it does not
// expire. A previous database aside is no such journal.
func TestKeptJournalsNameJournalThatCouldNotBeKept(t *testing.T) {
	e, _ := unstampedEnv(t)
	status, resp := e.keptJournals(t, openapi.ADMIN)
	if status != http.StatusOK {
		t.Fatalf("status %d", status)
	}
	assertNotKept(t, resp.Notices, e.dbPath+asideSuffix+"-wal")
	if body, err := json.Marshal(resp); err != nil || strings.Contains(string(body), "deleteAfter") {
		t.Errorf("answer %s, %v; want no date", body, err)
	}
	if status, resp := e.keptJournals(t, openapi.TREASURER); status != http.StatusForbidden || len(resp.Notices) != 0 {
		t.Errorf("not an administrator: %d %+v, want 403", status, resp)
	}
	// It stays as long as it is needed.
	RemoveExpiredCopies(context.Background(), e.api.conn, e.dbPath, time.Now().Add(2*preRestoreRetention))
	assertNotKept(t, noticesOf(t, e.dbPath), e.dbPath+asideSuffix+"-wal")

	writeFiles(t, map[string]string{e.dbPath + asideSuffix: "previous"})
	if got := noticesOf(t, e.dbPath); len(got) != 0 {
		t.Errorf("notices with the previous database aside: %+v, want none", got)
	}
}
