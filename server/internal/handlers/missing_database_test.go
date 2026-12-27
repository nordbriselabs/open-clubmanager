package handlers

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Tests of a set-up app whose database file is missing at the saved path, for
// example because its drive is not connected and only the empty folder for it
// is there (#606).

const codeMissing = "DATABASE_FILE_MISSING"

// missingEnv is a set-up app without an open database: nothing is at the saved
// path. e.dbPath is where the database would be, in a folder that is empty;
// saved is the configured path, which is a link to it if linked.
type missingEnv struct {
	*restoreEnv
	saved string
	// folders are the folder of the database and, if linked, that of the link,
	// with what was in them at the start.
	folders map[string]map[string]string
}

func newMissingEnv(t *testing.T, linked bool, admin string) *missingEnv {
	t.Helper()
	target := filepath.Join(t.TempDir(), "club.db")
	saved := target
	if linked {
		saved = makeLink(t, "absolute", target)
	}
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	api := New(&config.Config{
		JWTSecret:     publicTestSecret,
		AdminEmail:    "admin@example.org",
		AdminPassword: admin,
		DatabasePath:  saved,
	}, nil)
	t.Cleanup(func() {
		api.dbMu.Lock()
		if api.conn != nil {
			api.conn.Close()
		}
		api.dbMu.Unlock()
	})
	router := chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(publicTestSecret, api.AllowAnonymous))
	router.Post("/api/v2/system/restore", auth.Middleware(publicTestSecret)(http.HandlerFunc(api.RestoreDatabase)).ServeHTTP)
	e := &missingEnv{
		restoreEnv: &restoreEnv{api: api, router: router, dbPath: target, token: tokenFor(t, openapi.ADMIN)},
		saved:      saved,
		folders:    map[string]map[string]string{},
	}
	for _, dir := range []string{filepath.Dir(target), filepath.Dir(saved)} {
		e.folders[dir] = folderState(t, dir)
	}
	return e
}

// eachMissing runs test for a saved path that is the file itself and for one
// that is a link to it.
func eachMissing(t *testing.T, test func(t *testing.T, e *missingEnv)) {
	for name, linked := range map[string]bool{"file": false, "link": true} {
		t.Run(name, func(t *testing.T) { test(t, newMissingEnv(t, linked, "$2a$10$configured")) })
	}
}

// assertNothingCreated checks that no file was created, also no staging file,
// that no database is open and that the saved path is the same.
func (e *missingEnv) assertNothingCreated(t *testing.T) {
	t.Helper()
	for dir, want := range e.folders {
		assertFolder(t, dir, want)
	}
	if e.api.store() != nil {
		t.Error("a database was opened")
	}
	if got := e.api.databasePath(); got != e.saved {
		t.Errorf("saved path %q, want %q", got, e.saved)
	}
}

// save chooses path in one of the three ways the API has for it.
func (e *missingEnv) save(endpoint, path string, confirm bool) *httptest.ResponseRecorder {
	extra := ""
	if confirm {
		extra = `,"confirmMissing":true`
	}
	body := fmt.Sprintf(`{"mode":"sqlite-local","databaseUrl":%q%s}`, path, extra)
	if endpoint == "/api/v2/settings/set-db-path" {
		body = fmt.Sprintf(`{"dbPath":%q%s}`, path, extra)
	}
	return serve(e.router, http.MethodPost, endpoint, body, e.token)
}

var saveEndpoints = []string{"/api/v2/settings/database", "/api/v2/settings/set-db-path", "/api/v2/setup/configure-database"}

// restoreWith restores a backup with the marker restored@example.org.
func (e *missingEnv) restoreWith(t *testing.T, query string) *httptest.ResponseRecorder {
	t.Helper()
	req := e.restoreRequest(t, zipOf(t, zipEntry{backupEntry, backupDB(t, "restored@example.org")}))
	req.URL.RawQuery = query
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	return rec
}

func TestSavingTheSamePathAsksBeforeCreatingADatabase(t *testing.T) {
	for _, endpoint := range saveEndpoints {
		t.Run(filepath.Base(endpoint), func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				rec := e.save(endpoint, e.saved, false)
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
				e.assertNothingCreated(t)

				// A value that does not confirm is none.
				body := fmt.Sprintf(`{"mode":"sqlite-local","databaseUrl":%q,"dbPath":%q,"confirmMissing":false}`, e.saved, e.saved)
				rec = serve(e.router, http.MethodPost, endpoint, body, e.token)
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
				e.assertNothingCreated(t)
			})
		})
	}
}

// Another spelling of the saved path, and the target of the saved link, lead to
// the same missing file.
func TestOtherNamesOfTheSavedPathAskToo(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		for _, path := range []string{"file:" + e.saved, e.dbPath, filepath.Join(filepath.Dir(e.dbPath), ".", "club.db")} {
			rec := e.save(saveEndpoints[0], path, false)
			wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
			e.assertNothingCreated(t)
		}
	})
}

func TestSavingTheSamePathCreatesADatabaseOnceConfirmed(t *testing.T) {
	for _, endpoint := range saveEndpoints {
		t.Run(filepath.Base(endpoint), func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				if rec := e.save(endpoint, e.saved, true); rec.Code != http.StatusOK {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
				if _, err := os.Stat(e.dbPath); err != nil {
					t.Errorf("no database at the saved path: %v", err)
				}
				if rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token); rec.Code != http.StatusOK {
					t.Errorf("members: status %d: %s", rec.Code, rec.Body)
				}
			})
		})
	}
}

func TestRestoreAsksBeforeItWritesWhereTheDatabaseIsMissing(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		for _, query := range []string{"", "confirmMissing=false", "confirmMissing=1"} {
			rec := e.restoreWith(t, query)
			wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
			e.assertNothingCreated(t)
		}
	})
}

func TestRestoreWritesWhereTheDatabaseIsMissingOnceConfirmed(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		if rec := e.restoreWith(t, "confirmMissing=true"); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
			t.Errorf("users %v after the restore", got)
		}
		if e.saved != e.dbPath {
			assertLink(t, e.saved, e.dbPath)
		}
		e.assertNoStaging(t)
	})
}

// A restore that is cut off leaves the previous database aside. It comes back
// without a question, since it is the database of that path.
func TestPreviousDatabaseAsideComesBackWithoutAQuestion(t *testing.T) {
	aside := func(t *testing.T, e *missingEnv) {
		t.Helper()
		conn, err := dbpkg.Open(context.Background(), e.dbPath)
		if err != nil {
			t.Fatal(err)
		}
		insertMarker(t, conn, "previous@example.org")
		if _, err := conn.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			t.Fatal(err)
		}
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		for _, suffix := range dbFileSuffixes {
			if err := os.Rename(e.dbPath+suffix, e.dbPath+asideSuffix+suffix); err != nil && !os.IsNotExist(err) {
				t.Fatal(err)
			}
		}
	}
	t.Run("save", func(t *testing.T) {
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			aside(t, e)
			if rec := e.save(saveEndpoints[0], e.saved, false); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if got := e.markers(t); !slices.Equal(got, []string{"previous@example.org"}) {
				t.Errorf("users %v, want those of the previous database", got)
			}
		})
	})
	t.Run("restore", func(t *testing.T) {
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			aside(t, e)
			if rec := e.restoreWith(t, ""); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("users %v after the restore", got)
			}
			if copies := e.preRestoreCopies(t); len(copies) != 1 {
				t.Errorf("copies of the previous database: %v, want one", copies)
			}
		})
	})
}

func TestDataRequestsTellThatTheDatabaseFileIsMissing(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusServiceUnavailable, codeMissing)
		e.assertNothingCreated(t)
	})
}

// Why the database is closed is known then, and it is not the missing file.
func TestDataRequestsKeepAnotherCauseOfAClosedDatabase(t *testing.T) {
	e := newMissingEnv(t, false, "$2a$10$configured")
	e.api.SetDatabaseOpenError(fmt.Errorf("open sqlite: %w", dbpkg.ErrSchemaTooNew))
	rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token)
	wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusServiceUnavailable, "DATABASE_TOO_NEW")
}

// Until the admin exists, the setup chooses the place of the database, also a
// second time.
func TestFirstSetupDoesNotAskForTheMissingFile(t *testing.T) {
	for name, linked := range map[string]bool{"file": false, "link": true} {
		t.Run(name, func(t *testing.T) {
			e := newMissingEnv(t, linked, "")
			rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token)
			if resp := decodeError(t, rec.Body.Bytes()); rec.Code != http.StatusServiceUnavailable || resp.Code != nil {
				t.Errorf("members: status %d code %v, want 503 without code", rec.Code, resp.Code)
			}
			if rec := e.save("/api/v2/setup/configure-database", e.saved, false); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if _, err := os.Stat(e.dbPath); err != nil {
				t.Errorf("no database at the chosen path: %v", err)
			}
		})
	}
}

func TestAnotherPathDoesNotAskForTheMissingFile(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		other := filepath.Join(t.TempDir(), "other.db")
		if rec := e.save(saveEndpoints[0], other, false); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if _, err := os.Stat(other); err != nil {
			t.Errorf("no database at the chosen path: %v", err)
		}
		for dir, want := range e.folders {
			assertFolder(t, dir, want)
		}
	})
}

// Once the drive is connected again, the same path opens the database there.
func TestSavingTheSamePathOpensTheDatabaseThatIsBack(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		conn, err := dbpkg.Open(context.Background(), e.dbPath)
		if err != nil {
			t.Fatal(err)
		}
		insertMarker(t, conn, "back@example.org")
		if err := conn.Close(); err != nil {
			t.Fatal(err)
		}
		if rec := e.save(saveEndpoints[0], e.saved, false); rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if got := e.markers(t); !slices.Equal(got, []string{"back@example.org"}) {
			t.Errorf("users %v, want those of the database that is back", got)
		}
	})
}

// If creating the confirmed database fails, the saved path stays and no
// database is open.
func TestConfirmedCreationThatFailsChangesNothing(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		// SQLite cannot open a database whose journal name is taken by a folder.
		if err := os.Mkdir(e.dbPath+"-wal", 0o700); err != nil {
			t.Fatal(err)
		}
		rec := e.save(saveEndpoints[0], e.saved, true)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if e.api.store() != nil {
			t.Error("a database was opened")
		}
		if got := e.api.databasePath(); got != e.saved {
			t.Errorf("saved path %q, want %q", got, e.saved)
		}
	})
}

// The confirmed database was created, but the path cannot be saved: the
// database is closed again and not in use.
func TestConfirmedCreationWhosePathIsNotSavedOpensNothing(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		// A regular file as parent folder makes saving the config fail.
		blocker := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(blocker, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		e.api.cfgFilePath = filepath.Join(blocker, "config.json")
		rec := e.save(saveEndpoints[0], e.saved, true)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		if _, err := os.Stat(e.dbPath); err != nil {
			t.Errorf("the confirmed database was not created, so saving the path was not reached: %v", err)
		}
		if e.api.store() != nil {
			t.Error("a database was opened")
		}
		if got := e.api.databasePath(); got != e.saved {
			t.Errorf("saved path %q, want %q", got, e.saved)
		}
		if rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token); rec.Code != http.StatusServiceUnavailable {
			t.Errorf("members: status %d, want 503", rec.Code)
		}
	})
}

// countedBody counts what the handler reads of a request body.
type countedBody struct {
	io.ReadCloser
	read *atomic.Int64
}

func (b countedBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	b.read.Add(int64(n))
	return n, err
}

// Over a real connection: the server takes the whole upload before it refuses.
// Otherwise it closes the connection while the client still sends, and the
// client can see a network error in place of the answer. Nothing of the upload
// is written.
func TestRestoreRefusalReachesTheClientAfterALargeUpload(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		big := make([]byte, 2<<20)
		if _, err := rand.Read(big); err != nil {
			t.Fatal(err)
		}
		template := e.restoreRequest(t, big)
		body, err := io.ReadAll(template.Body)
		if err != nil {
			t.Fatal(err)
		}
		var read atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			r.Body = countedBody{r.Body, &read}
			e.router.ServeHTTP(w, r)
		}))
		defer srv.Close()

		req, err := http.NewRequest(http.MethodPost, srv.URL+"/api/v2/system/restore", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header = template.Header.Clone()
		resp, err := srv.Client().Do(req)
		if err != nil {
			t.Fatalf("the client got no answer: %v", err)
		}
		defer resp.Body.Close()
		answer, err := io.ReadAll(resp.Body)
		if err != nil {
			t.Fatal(err)
		}
		wantCode(t, resp.StatusCode, decodeError(t, answer), http.StatusConflict, codeMissing)
		if got := read.Load(); got != int64(len(body)) {
			t.Errorf("the server read %d of %d bytes of the upload before it answered", got, len(body))
		}
		e.assertNothingCreated(t)
	})
}

// An upload above the limit is not taken to its end, and the answer is the one
// for a backup that is too large: confirming would not make it fit.
func TestRestoreRefusalReadsNoMoreThanTheUploadLimit(t *testing.T) {
	old := maxUploadBytes
	maxUploadBytes = 64 << 10
	t.Cleanup(func() { maxUploadBytes = old })
	e := newMissingEnv(t, false, "$2a$10$configured")
	req := e.restoreRequest(t, make([]byte, 1<<20))
	var read atomic.Int64
	req.Body = countedBody{req.Body, &read}
	rec := httptest.NewRecorder()
	e.router.ServeHTTP(rec, req)
	wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE")
	if got := read.Load(); got == 0 || got > 2*maxUploadBytes {
		t.Errorf("the server read %d bytes, with a limit of %d", got, maxUploadBytes)
	}
	e.assertNothingCreated(t)
}

// createDatabase puts a database with a marker where the missing one would be.
func (e *missingEnv) createDatabase(t *testing.T, marker string) {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), e.dbPath)
	if err != nil {
		t.Fatal(err)
	}
	insertMarker(t, conn, marker)
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
}

// The file is there when the upload begins and gone when the restore has the
// locks: the second check refuses, and the staging files are removed.
func TestRestoreAsksIfTheDatabaseGoesMissingDuringTheUpload(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		e.createDatabase(t, "current@example.org")
		called := false
		beforeRestorePause = func() {
			called = true
			for _, suffix := range dbFileSuffixes {
				if err := os.Remove(e.dbPath + suffix); err != nil && !os.IsNotExist(err) {
					t.Error(err)
				}
			}
		}
		t.Cleanup(func() { beforeRestorePause = nil })

		rec := e.restoreWith(t, "")
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
		if !called {
			t.Fatal("the restore was refused before the upload, so the second check was not reached")
		}
		e.assertNoStaging(t)
		e.assertNothingCreated(t)
	})
}

// The same folder under another name is the same missing file: through a link
// to the folder, and in another case where the system does not tell names
// apart by it.
func TestSameFolderUnderAnotherNameAsksToo(t *testing.T) {
	t.Run("folder link", func(t *testing.T) {
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			for _, path := range []string{e.dbPath, e.saved} {
				alias := filepath.Join(t.TempDir(), "alias")
				symlink(t, filepath.Dir(path), alias)
				for _, endpoint := range saveEndpoints {
					rec := e.save(endpoint, filepath.Join(alias, filepath.Base(path)), false)
					wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
					e.assertNothingCreated(t)
				}
			}
		})
	})
	t.Run("other case", func(t *testing.T) {
		old := namesFoldCase
		namesFoldCase = true
		t.Cleanup(func() { namesFoldCase = old })
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			rec := e.save(saveEndpoints[0], filepath.Join(filepath.Dir(e.dbPath), "CLUB.db"), false)
			wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
			e.assertNothingCreated(t)
		})
	})
}

// Where the system tells names apart by case, another case is another file.
func TestAnotherCaseIsAnotherPathWhereNamesDoNotFold(t *testing.T) {
	old := namesFoldCase
	namesFoldCase = false
	t.Cleanup(func() { namesFoldCase = old })
	e := newMissingEnv(t, false, "$2a$10$configured")
	other := filepath.Join(filepath.Dir(e.dbPath), "CLUB.db")
	if rec := e.save(saveEndpoints[0], other, false); rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
}

// leftBeside writes files with the given suffixes aside next to path, as a
// cut-off restore leaves them, and takes them into the expected folders.
func (e *missingEnv) leftBeside(t *testing.T, path string, suffixes ...string) {
	t.Helper()
	for _, suffix := range suffixes {
		if err := os.WriteFile(path+asideSuffix+suffix, []byte("left"+suffix), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	e.folders[filepath.Dir(path)] = folderState(t, filepath.Dir(path))
}

// Journal files aside without their main file bring no database back, so the
// file is missing all the same.
func TestJournalFilesAsideAloneDoNotCountAsTheDatabase(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		e.leftBeside(t, e.dbPath, "-wal", "-shm", "-journal")

		rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusServiceUnavailable, codeMissing)
		rec = e.save(saveEndpoints[0], e.saved, false)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
		e.assertNothingCreated(t)

		beforeRestorePause = func() { t.Error("the upload was received") }
		t.Cleanup(func() { beforeRestorePause = nil })
		rec = e.restoreWith(t, "")
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
		e.assertNothingCreated(t)
	})
}

// What an earlier version left aside next to the link may be the only copy of
// the database. A restore is refused then, confirmed or not, and before it
// writes the upload into the folder of the target, which may be the empty
// folder of a drive that is not connected.
func TestRestoreWritesNothingAtTheTargetIfAPreviousDatabaseIsBesideTheLink(t *testing.T) {
	for name, suffixes := range map[string][]string{"database": {"", "-wal"}, "journal": {"-wal"}} {
		for _, query := range []string{"", "confirmMissing=true"} {
			t.Run(name+" "+query, func(t *testing.T) {
				e := newMissingEnv(t, true, "$2a$10$configured")
				e.leftBeside(t, e.saved, suffixes...)
				received := false
				beforeRestorePause = func() { received = true }
				t.Cleanup(func() { beforeRestorePause = nil })

				rec := e.restoreWith(t, query)
				wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusInternalServerError, "RESTORE_FAILED")
				if received {
					t.Error("the upload was written into the folder of the target before the restore was refused")
				}
				e.assertNothingCreated(t)
			})
		}
	}
}

// The same if the target of the saved link is chosen in place of the link: the
// chosen path is no link, so nothing beside one is seen on its way, and a
// database created at the target would hide that the previous one may be next
// to the link. Confirmed or not, nothing is created and the saved path stays.
func TestSavingTheTargetCreatesNothingIfAPreviousDatabaseIsBesideTheLink(t *testing.T) {
	for name, suffixes := range map[string][]string{"database": {"", "-wal"}, "journal": {"-wal"}} {
		for _, endpoint := range saveEndpoints {
			for _, confirm := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s %s confirmed=%t", name, filepath.Base(endpoint), confirm), func(t *testing.T) {
					e := newMissingEnv(t, true, "$2a$10$configured")
					e.leftBeside(t, e.saved, suffixes...)

					for _, path := range []string{e.dbPath, filepath.Join(filepath.Dir(e.dbPath), ".", "club.db")} {
						rec := e.save(endpoint, path, confirm)
						if rec.Code != http.StatusInternalServerError {
							t.Errorf("status %d, want 500: %s", rec.Code, rec.Body)
						}
						if resp := decodeError(t, rec.Body.Bytes()); resp.Code != nil && *resp.Code == codeMissing {
							t.Errorf("code %s: the user would be asked to confirm a database that hides the previous one", codeMissing)
						}
						e.assertNothingCreated(t)
					}
				})
			}
		}
	}
}

// If it cannot be told whether a previous database is aside at the target, a
// restore is refused before it receives the upload, like recoverMissing
// refuses it afterwards. Here the name of the file aside is too long for the
// file system, while that of the database is not.
func TestPreviousBesideLinkRefusesIfTheNameAsideCannotBeLookedAt(t *testing.T) {
	target := filepath.Join(t.TempDir(), strings.Repeat("d", 247)+".db")
	if _, err := os.Lstat(target + asideSuffix); err == nil || os.IsNotExist(err) {
		t.Logf("this file system takes the long name (%v), so the error cannot be made here", err)
		return
	}
	loc, err := dbpkg.Locate(makeLink(t, "absolute", target))
	if err != nil {
		t.Fatal(err)
	}
	if loc.Path != target || len(loc.Links) == 0 {
		t.Fatalf("located %+v, want a link to %s", loc, target)
	}
	if err := previousBesideLink(loc); !errors.Is(err, ErrPreviousDatabaseAside) {
		t.Errorf("error %v, want ErrPreviousDatabaseAside", err)
	}

	// With a database at the target, nothing is missing and nothing is refused.
	if err := os.WriteFile(target, []byte("database"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := previousBesideLink(loc); err != nil {
		t.Errorf("error %v with a database at the target", err)
	}
}

// An empty file holds no database; earlier versions left one when they checked
// the path. It is not filled without a question.
func TestAnEmptyFileAtTheSavedPathIsMissingToo(t *testing.T) {
	eachMissing(t, func(t *testing.T, e *missingEnv) {
		if err := os.WriteFile(e.dbPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		e.folders[filepath.Dir(e.dbPath)] = folderState(t, filepath.Dir(e.dbPath))

		rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusServiceUnavailable, codeMissing)
		rec = e.save(saveEndpoints[0], e.saved, false)
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
		rec = e.restoreWith(t, "")
		wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, codeMissing)
		e.assertNothingCreated(t)
		if info, err := os.Stat(e.dbPath); err != nil || info.Size() != 0 {
			t.Errorf("the empty file was changed: %v, %v", info, err)
		}
	})
}

// Once confirmed, a database is created or a backup restored in place of the
// empty file.
func TestAnEmptyFileAtTheSavedPathIsReplacedOnceConfirmed(t *testing.T) {
	empty := func(t *testing.T, e *missingEnv) {
		t.Helper()
		if err := os.WriteFile(e.dbPath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("save", func(t *testing.T) {
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			empty(t, e)
			if rec := e.save(saveEndpoints[0], e.saved, true); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if rec := serve(e.router, http.MethodGet, "/api/v2/members", "", e.token); rec.Code != http.StatusOK {
				t.Errorf("members: status %d: %s", rec.Code, rec.Body)
			}
		})
	})
	t.Run("restore", func(t *testing.T) {
		eachMissing(t, func(t *testing.T, e *missingEnv) {
			empty(t, e)
			if rec := e.restoreWith(t, "confirmMissing=true"); rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
				t.Errorf("users %v after the restore", got)
			}
		})
	})
}

// With an open database nothing is missing, whatever the request says.
func TestRestoreWithAnOpenDatabaseDoesNotAsk(t *testing.T) {
	for _, query := range []string{"", "confirmMissing=false"} {
		t.Run(query, func(t *testing.T) {
			eachMissing(t, func(t *testing.T, e *missingEnv) {
				if rec := e.save(saveEndpoints[0], e.saved, true); rec.Code != http.StatusOK {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
				if rec := e.restoreWith(t, query); rec.Code != http.StatusOK {
					t.Fatalf("status %d: %s", rec.Code, rec.Body)
				}
				if got := e.markers(t); !slices.Equal(got, []string{"restored@example.org"}) {
					t.Errorf("users %v after the restore", got)
				}
			})
		})
	}
}
