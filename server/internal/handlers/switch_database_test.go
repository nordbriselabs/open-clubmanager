package handlers

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// closeActiveDatabase closes the connection a database switch left open.
func closeActiveDatabase(t *testing.T, api *API) {
	t.Helper()
	t.Cleanup(func() {
		api.dbMu.Lock()
		defer api.dbMu.Unlock()
		if api.conn != nil {
			_ = api.conn.Close()
		}
	})
}

// TestSwitchDatabaseConcurrentWithAppPreference switches the database file
// while app preferences are saved. Run with -race: the database path must
// only be written under the config locks, and a preference save must not
// write back the old path after the switch.
func TestSwitchDatabaseConcurrentWithAppPreference(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)
	dir := t.TempDir()

	stop := make(chan struct{})
	var wg sync.WaitGroup
	for g := 0; g < 3; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; ; i++ {
				select {
				case <-stop:
					return
				default:
				}
				body := fmt.Sprintf(`{"value":"v%d-%d"}`, g, i)
				if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", body, token); rec.Code != http.StatusOK {
					t.Errorf("save preference: %d %s", rec.Code, rec.Body)
					return
				}
			}
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				_ = serve(router, http.MethodGet, "/api/v2/settings/db-path", "", token)
				_ = serve(router, http.MethodGet, "/api/v2/settings/database", "", token)
			}
		}
	}()

	var last string
	for i := 0; i < 6; i++ {
		last = filepath.Join(dir, fmt.Sprintf("club-%d.db", i))
		var rec = serve(router, http.MethodPost, "/api/v2/settings/set-db-path", `{"dbPath":"`+last+`"}`, token)
		if i%2 == 1 {
			rec = serve(router, http.MethodPost, "/api/v2/settings/database",
				`{"mode":"sqlite-local","databaseUrl":"`+last+`"}`, token)
		}
		if rec.Code != http.StatusOK {
			close(stop)
			wg.Wait()
			t.Fatalf("switch database %d: %d %s", i, rec.Code, rec.Body)
		}
	}
	close(stop)
	wg.Wait()

	if got := savedConfig(t, api.cfgFilePath).DatabasePath; got != last {
		t.Fatalf("config.json holds database path %q, want the last chosen %q", got, last)
	}
	if got := api.databasePath(); got != last {
		t.Fatalf("database path in memory %q, want %q", got, last)
	}
}

// TestSwitchDatabaseWaitsForConfigWriters checks that a database switch sets
// and saves the path only while holding passwordMu, the lock that serialises
// all writes of the config file.
func TestSwitchDatabaseWaitsForConfigWriters(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)
	path := filepath.Join(t.TempDir(), "next.db")

	api.passwordMu.Lock()
	done := make(chan int)
	go func() {
		done <- serve(router, http.MethodPost, "/api/v2/settings/set-db-path", `{"dbPath":"`+path+`"}`, token).Code
	}()
	select {
	case code := <-done:
		api.passwordMu.Unlock()
		t.Fatalf("switch finished (%d) while another config write held passwordMu", code)
	case <-time.After(200 * time.Millisecond):
	}
	if got := api.databasePath(); got == path {
		api.passwordMu.Unlock()
		t.Fatal("database path changed while another config write held passwordMu")
	}
	api.passwordMu.Unlock()
	if code := <-done; code != http.StatusOK {
		t.Fatalf("switch: %d, want 200", code)
	}
	if got := savedConfig(t, api.cfgFilePath).DatabasePath; got != path {
		t.Fatalf("config.json holds %q, want %q", got, path)
	}
}

// TestSwitchDatabaseSaveFailureReleasesLocks checks that a switch whose
// config cannot be saved answers 500 and leaves the config locks and the
// pause of the collaboration service free.
func TestSwitchDatabaseSaveFailureReleasesLocks(t *testing.T) {
	api, router := newPublicTestRouter(t, "$2a$10$configured")
	closeActiveDatabase(t, api)
	token := tokenFor(t, openapi.ADMIN)

	// A regular file as parent directory makes saving the config fail.
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	api.cfgFilePath = filepath.Join(blocker, "config.json")

	path := filepath.Join(t.TempDir(), "next.db")
	for _, call := range []struct{ path, body string }{
		{"/api/v2/settings/set-db-path", `{"dbPath":"` + path + `"}`},
		{"/api/v2/settings/database", `{"mode":"sqlite-local","databaseUrl":"` + path + `"}`},
		{"/api/v2/setup/configure-database", `{"mode":"sqlite-local","databaseUrl":"` + path + `"}`},
	} {
		if rec := serve(router, http.MethodPost, call.path, call.body, token); rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s with a broken config path: %d, want 500: %s", call.path, rec.Code, rec.Body)
		}
		if !api.passwordMu.TryLock() {
			t.Fatalf("%s left passwordMu locked", call.path)
		}
		api.passwordMu.Unlock()
		if !api.adminMu.TryLock() {
			t.Fatalf("%s left adminMu locked", call.path)
		}
		api.adminMu.Unlock()
		assertCollabFree(t, api)
	}

	// A preference save still goes through the lock (and fails on the same
	// broken path instead of hanging).
	if rec := serve(router, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"Verein"}`, token); rec.Code != http.StatusInternalServerError {
		t.Fatalf("preference save after failed switch: %d, want 500", rec.Code)
	}
}
