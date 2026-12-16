package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// When the collaboration status cannot be read, scope checks fail closed:
// even an admin gets 403 instead of the data.
func TestScopeChecksFailClosedOnStatusError(t *testing.T) {
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	const secret = "test-secret"
	api := New(&config.Config{JWTSecret: secret}, conn)
	router := chi.NewRouter()
	openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router})
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(secret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get("/api/v2/fee-models", wrap(api.ListFeeModels))
	router.Post("/api/v2/fee-models", wrap(api.CreateFeeModel))

	call := func(method, path, body string) int {
		token, err := auth.NewToken("admin@example.org", openapi.ADMIN, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code
	}

	// Local mode: no club set up, everything is allowed.
	if code := call(http.MethodGet, "/api/v2/fee-models", ""); code != http.StatusOK {
		t.Fatalf("local mode read = %d, want 200", code)
	}

	// Make Status() fail with an error other than "no club".
	if _, err := conn.Exec(`DROP TABLE sync_club`); err != nil {
		t.Fatal(err)
	}
	if code := call(http.MethodGet, "/api/v2/fee-models", ""); code != http.StatusForbidden {
		t.Errorf("read on status error = %d, want 403", code)
	}
	if code := call(http.MethodPost, "/api/v2/fee-models", `{"name":"A","amount":10,"interval":"yearly"}`); code != http.StatusForbidden {
		t.Errorf("write on status error = %d, want 403", code)
	}
}
