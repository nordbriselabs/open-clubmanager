package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Tests of a database path without a database, but with a journal file next to
// it (#793). The journal may be the last trace of the club data, and SQLite
// deletes it when it creates a database there.

const codeJournalAlone = "DATABASE_EMPTY_WITH_JOURNAL"

// walContent returns the content of the -wal of a database with a marker that
// is only in the -wal, as a crash leaves it.
func walContent(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "source.db")
	conn, err := dbpkg.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	insertMarker(t, conn, "only-in-the-wal@example.org")
	wal, err := os.ReadFile(path + "-wal")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(wal), "only-in-the-wal@example.org") {
		t.Fatal("the marker is not in the -wal")
	}
	return string(wal)
}

func journalContent(t *testing.T, suffix string) string {
	if suffix == "-wal" {
		return walContent(t)
	}
	return "last changes" + suffix
}

// put writes files into the folder of path, named after it, and takes the
// folder as it is then as the expected one.
func (e *missingEnv) put(t *testing.T, path string, files map[string]string) {
	t.Helper()
	for suffix, content := range files {
		if err := os.WriteFile(path+suffix, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.folders[filepath.Dir(path)] = folderState(t, filepath.Dir(path))
}

// assertRefused checks that no way to save the path, and no restore, confirmed
// or not, writes, removes or opens anything.
func (e *missingEnv) assertRefused(t *testing.T, paths ...string) {
	t.Helper()
	logged := captureLog(t)
	for _, confirm := range []bool{false, true} {
		for _, endpoint := range saveEndpoints {
			for _, path := range paths {
				rec := e.save(endpoint, path, confirm)
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
				e.assertNothingCreated(t)
			}
		}
	}
	beforeRestorePause = func() { t.Error("the upload was received") }
	defer func() { beforeRestorePause = nil }()
	for _, query := range []string{"", "confirmMissing=true"} {
		rec := e.restoreWith(t, query)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
		e.assertNothingCreated(t)
	}
	for dir := range e.folders {
		assertNoDirInLog(t, logged.String(), dir)
	}
	if t.Failed() {
		t.FailNow()
	}
}

// Each way starts from fresh files, so that it shows by itself whether the
// journal survives.
func TestAnEmptyFileWithAJournalIsKeptByEveryWay(t *testing.T) {
	ways := map[string]func(t *testing.T, e *missingEnv) *httptest.ResponseRecorder{
		"save": func(_ *testing.T, e *missingEnv) *httptest.ResponseRecorder {
			return e.save(saveEndpoints[0], e.saved, false)
		},
		"save confirmed": func(_ *testing.T, e *missingEnv) *httptest.ResponseRecorder {
			return e.save(saveEndpoints[0], e.saved, true)
		},
		"restore": func(t *testing.T, e *missingEnv) *httptest.ResponseRecorder { return e.restoreWith(t, "") },
		"restore confirmed": func(t *testing.T, e *missingEnv) *httptest.ResponseRecorder {
			return e.restoreWith(t, "confirmMissing=true")
		},
	}
	for _, suffix := range []string{"-wal", "-journal", "-shm"} {
		for name, way := range ways {
			t.Run(suffix+" "+name, func(t *testing.T) {
				eachMissing(t, func(t *testing.T, e *missingEnv) {
					e.put(t, e.dbPath, map[string]string{"": "", suffix: journalContent(t, suffix)})
					rec := way(t, e)
					wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
					e.assertNothingCreated(t)
				})
			})
		}
	}
}

// Every endpoint and every name of the file, one after the other.
func TestAnEmptyFileWithAJournalIsRefusedUnderEveryName(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		e.put(t, e.dbPath, map[string]string{"": "", "-wal": walContent(t)})
		alias := filepath.Join(t.TempDir(), "alias")
		symlink(t, filepath.Dir(e.dbPath), alias)
		e.assertRefused(t, e.saved, "file:"+e.saved, e.dbPath, filepath.Join(alias, "club.db"))
	})
}

// Without the main file, SQLite deletes a -wal or -journal too.
func TestAMissingFileWithAJournalIsRefused(t *testing.T) {
	ways := map[string]func(t *testing.T, e *missingEnv) *httptest.ResponseRecorder{
		"save": func(_ *testing.T, e *missingEnv) *httptest.ResponseRecorder {
			return e.save(saveEndpoints[0], e.saved, true)
		},
		"restore": func(t *testing.T, e *missingEnv) *httptest.ResponseRecorder {
			return e.restoreWith(t, "confirmMissing=true")
		},
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		for name, way := range ways {
			t.Run(suffix+" "+name, func(t *testing.T) {
				eachMissing(t, func(t *testing.T, e *missingEnv) {
					e.put(t, e.dbPath, map[string]string{suffix: journalContent(t, suffix)})
					rec := way(t, e)
					wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
					e.assertNothingCreated(t)
				})
			})
		}
		t.Run(suffix+" every way", func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				e.put(t, e.dbPath, map[string]string{suffix: journalContent(t, suffix)})
				e.assertRefused(t, e.saved, e.dbPath)
			})
		})
	}
}

// What holds no changes does not stand in the way of a missing file: the user
// is asked as before.
func TestAMissingFileWithoutChangesInAJournalStillAsks(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty wal": {"-wal": ""}, "empty journal": {"-journal": ""}, "index": {"-shm": "index"},
	} {
		t.Run(name, func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				e.put(t, e.dbPath, files)
				rec := e.save(saveEndpoints[0], e.saved, false)
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
				rec = e.restoreWith(t, "")
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
				e.assertNothingCreated(t)
				if rec := e.save(saveEndpoints[0], e.saved, true); rec.Code != http.StatusOK {
					t.Errorf("confirmed: status %d: %s", rec.Code, rec.Body)
				}
			})
		})
	}
}

// The journal lies next to the saved link, and there is no database at its
// target. The answer names the journal instead of asking for the file, also if
// the target itself is chosen.
func TestAJournalNextToTheLinkWithoutADatabaseIsRefused(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal"} {
		for name, target := range map[string]map[string]string{"empty": {"": ""}, "missing": {}} {
			t.Run(suffix+" "+name, func(t *testing.T) {
				e := newMissingEnv(t, true, "$2a$10$configured")
				e.put(t, e.dbPath, target)
				e.put(t, e.saved, map[string]string{suffix: journalContent(t, suffix)})
				e.assertRefused(t, e.saved, e.dbPath)
			})
		}
	}
}

// Journal files that a cut-off restore left aside, without its main file, next
// to an empty file: the start moves nothing, and nothing is created there. They
// would get a time stamp otherwise and expire.
func TestAJournalAsideNextToAnEmptyFileStays(t *testing.T) {
	for _, suffix := range []string{"-wal", "-journal"} {
		t.Run(suffix, func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				e.put(t, e.dbPath, map[string]string{"": "", asideSuffix + suffix: journalContent(t, suffix)})
				if err := RecoverInterruptedRestore(e.saved, time.Now()); err != nil {
					t.Errorf("start: %v", err)
				}
				e.assertNothingCreated(t)
				e.assertRefused(t, e.saved, e.dbPath)
			})
		})
	}
}

// The state arises while the upload is checked: the second check refuses, and
// nothing of the upload is left.
func TestRestoreRefusesAJournalThatAppearsDuringTheUpload(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty": {"": "", "-wal": "last changes"}, "missing": {"-wal": "last changes"},
	} {
		for _, query := range []string{"", "confirmMissing=true"} {
			t.Run(name+" "+query, func(t *testing.T) {
				eachMissing(t, func(t *testing.T, e *missingEnv) {
					e.createDatabase(t, "current@example.org")
					called := false
					beforeRestorePause = func() {
						called = true
						// Only the database: the upload is next to it now.
						for _, suffix := range dbFileSuffixes {
							if err := os.Remove(e.dbPath + suffix); err != nil && !os.IsNotExist(err) {
								t.Error(err)
							}
						}
						for suffix, content := range files {
							if err := os.WriteFile(e.dbPath+suffix, []byte(content), 0o600); err != nil {
								t.Error(err)
							}
						}
					}
					t.Cleanup(func() { beforeRestorePause = nil })
					rec := e.restoreWith(t, query)
					wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
					if !called {
						t.Fatal("the second check was not reached")
					}
					want := map[string]string{}
					for suffix, content := range files {
						want[filepath.Base(e.dbPath)+suffix] = content
					}
					e.folders[filepath.Dir(e.dbPath)] = want
					e.assertNothingCreated(t)
				})
			})
		}
	}
}

// Another path is refused as well, and the open database stays in use.
func TestSwitchToAnEmptyFileWithAJournalKeepsTheOpenDatabase(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"empty wal file": {"": "", "-wal": "last changes"}, "empty shm file": {"": "", "-shm": "index"},
		"missing": {"-journal": "last changes"},
	} {
		for kind, linked := range map[string]bool{"file": false, "link": true} {
			t.Run(name+" "+kind, func(t *testing.T) {
				e := newMissingEnv(t, false, "$2a$10$configured")
				e.createDatabase(t, "current@example.org")
				if rec := e.save(saveEndpoints[0], e.saved, false); rec.Code != http.StatusOK {
					t.Fatalf("open: status %d: %s", rec.Code, rec.Body)
				}
				other := filepath.Join(t.TempDir(), "other.db")
				for suffix, content := range files {
					if err := os.WriteFile(other+suffix, []byte(content), 0o600); err != nil {
						t.Fatal(err)
					}
				}
				want := folderState(t, filepath.Dir(other))
				chosen := other
				if linked {
					chosen = makeLink(t, "absolute", other)
				}
				for _, endpoint := range saveEndpoints {
					for _, confirm := range []bool{false, true} {
						rec := e.save(endpoint, chosen, confirm)
						wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
						assertFolder(t, filepath.Dir(other), want)
					}
				}
				if got := e.api.databasePath(); got != e.saved {
					t.Errorf("path %q, want %q", got, e.saved)
				}
				if got := savedConfig(t, e.api.cfgFilePath).DatabasePath; got != e.saved {
					t.Errorf("saved path %q, want %q", got, e.saved)
				}
				if got := e.markers(t); !slices.Equal(got, []string{"current@example.org"}) {
					t.Errorf("users %v, want those of the open database", got)
				}
			})
		}
	}
}

// The first setup takes the same way.
func TestFirstSetupRefusesAnEmptyFileWithAJournal(t *testing.T) {
	for name, linked := range map[string]bool{"file": false, "link": true} {
		t.Run(name, func(t *testing.T) {
			e := newMissingEnv(t, linked, "")
			e.put(t, e.dbPath, map[string]string{"": "", "-wal": walContent(t)})
			rec := serve(e.router, http.MethodPost, "/api/v2/setup/configure-database",
				`{"mode":"sqlite-local","databaseUrl":"`+filepath.ToSlash(e.saved)+`"}`, "")
			wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeJournalAlone)
			e.assertNothingCreated(t)
		})
	}
}

// A database with its own journal opens with the changes in it.
func TestADatabaseWithItsOwnJournalStillOpens(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		source := filepath.Join(t.TempDir(), "source.db")
		conn, err := dbpkg.Open(context.Background(), source)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		insertMarker(t, conn, "own@example.org")
		for _, suffix := range []string{"", "-wal"} {
			content, err := os.ReadFile(source + suffix)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.dbPath+suffix, content, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		if rec := e.save(saveEndpoints[0], e.saved, false); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if got := e.markers(t); !slices.Equal(got, []string{"own@example.org"}) {
			t.Errorf("users %v, want that of the journal", got)
		}
	})
}

// If a journal file cannot be looked at, nothing may be created next to it.
func TestAJournalThatCannotBeLookedAtIsNotOverwritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "club.db")
	// A link that leads to itself exists, but cannot be followed.
	symlink(t, path+"-wal", path+"-wal")
	err := journalWithoutDatabase(path)
	if err == nil || isJournalWithoutDatabase(err) {
		t.Fatalf("error %v, want that of the file", err)
	}
	if strings.Contains(err.Error(), filepath.Dir(path)) {
		t.Errorf("the error names the folder: %v", err)
	}
}

// A previous database aside keeps its own error message, and its files stay.
func TestAPreviousDatabaseAsideKeepsItsOwnError(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		e.put(t, e.dbPath, map[string]string{"": "", "-wal": "whose?", asideSuffix: "previous"})
		rec := e.save(saveEndpoints[0], e.saved, true)
		if resp := decodeError(t, rec.Body.Bytes()); rec.Code != http.StatusInternalServerError ||
			!strings.Contains(resp.Error, ErrPreviousDatabaseAside.Error()) {
			t.Errorf("save: status %d: %s", rec.Code, rec.Body)
		}
		rec = e.restoreWith(t, "confirmMissing=true")
		resp := decodeError(t, rec.Body.Bytes())
		wantCode(t, rec.Code, resp, http.StatusInternalServerError, "RESTORE_FAILED")
		if !strings.Contains(resp.Error, ErrPreviousDatabaseAside.Error()) {
			t.Errorf("restore: %s", resp.Error)
		}
		e.assertNothingCreated(t)
	})
}
