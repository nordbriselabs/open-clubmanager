package handlers

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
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
		// A folder in the place of the database file cannot be opened as one.
		if err := os.Mkdir(e.dbPath+"-wal", 0o700); err != nil {
			t.Fatal(err)
		}
		e.api.cfgFilePath = filepath.Join(t.TempDir(), "missing-folder", "config.json")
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
