package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// newerDatabase creates a database that a newer app version has migrated:
// it knows one migration more than this build.
func newerDatabase(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "newer.db")
	conn, err := dbpkg.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	latest, err := dbpkg.LatestVersion()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO goose_db_version (version_id, is_applied) VALUES (?, 1)`, latest+1); err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	return path
}

func newNewerDBRouter(t *testing.T, conn *sql.DB, dbPath string) (*API, chi.Router) {
	t.Helper()
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	api := New(&config.Config{
		JWTSecret:     publicTestSecret,
		AdminEmail:    "admin@example.org",
		AdminPassword: "$2a$10$configured",
		DatabasePath:  dbPath,
	}, conn)
	router := chi.NewRouter()
	api.MountAPI(router, auth.MiddlewareAllowing(publicTestSecret, api.AllowAnonymous))
	return api, router
}

func decodeError(t *testing.T, body []byte) openapi.ErrorResponse {
	t.Helper()
	var resp openapi.ErrorResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode %q: %v", body, err)
	}
	return resp
}

// When the server could not open its database because a newer version has
// migrated it, data requests answer with DATABASE_TOO_NEW.
func TestDataRequestsReportDatabaseFromNewerVersion(t *testing.T) {
	path := newerDatabase(t)
	_, openErr := dbpkg.Open(context.Background(), path)
	if openErr == nil {
		t.Fatal("Open succeeded on a database from a newer version")
	}
	api, router := newNewerDBRouter(t, nil, path)
	api.SetDatabaseOpenError(openErr)

	rec := serve(router, http.MethodGet, "/api/v2/members", "", tokenFor(t, openapi.ADMIN))
	wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusServiceUnavailable, "DATABASE_TOO_NEW")
}

// Without that cause a missing database keeps its plain 503 without a code.
func TestDataRequestsWithoutDatabaseKeepPlainError(t *testing.T) {
	api, router := newNewerDBRouter(t, nil, "")
	api.SetDatabaseOpenError(fmt.Errorf("some other failure"))

	rec := serve(router, http.MethodGet, "/api/v2/members", "", tokenFor(t, openapi.ADMIN))
	resp := decodeError(t, rec.Body.Bytes())
	if rec.Code != http.StatusServiceUnavailable || resp.Code != nil {
		t.Fatalf("status %d code %v, want 503 without code", rec.Code, resp.Code)
	}
}

// Switching to a database from a newer version is refused with
// DATABASE_TOO_NEW; the active database and the saved path stay, and the
// newer file is not changed.
func TestSwitchToDatabaseFromNewerVersionIsRefused(t *testing.T) {
	currentPath := filepath.Join(t.TempDir(), "club.db")
	current, err := dbpkg.Open(context.Background(), currentPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { current.Close() })
	api, router := newNewerDBRouter(t, current, currentPath)

	newer := newerDatabase(t)
	before, err := os.ReadFile(newer)
	if err != nil {
		t.Fatal(err)
	}

	body := fmt.Sprintf(`{"mode":"sqlite-local","databaseUrl":%q}`, newer)
	rec := serve(router, http.MethodPost, "/api/v2/settings/database", body, tokenFor(t, openapi.ADMIN))
	wantCode(t, rec.Code, decodeError(t, rec.Body.Bytes()), http.StatusConflict, "DATABASE_TOO_NEW")

	if api.cfg.DatabasePath != currentPath {
		t.Errorf("database path = %q, want %q", api.cfg.DatabasePath, currentPath)
	}
	if api.store() == nil {
		t.Error("the previous database is no longer active")
	}
	after, err := os.ReadFile(newer)
	if err != nil {
		t.Fatal(err)
	}
	if string(before) != string(after) {
		t.Error("the database from the newer version was changed")
	}
}
