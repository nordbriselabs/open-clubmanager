package handlers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// The app never deletes members by itself (#657, ADR 0004): members who left
// stay in the member list and still owe their open fees.
func TestFormerMemberStaysWithOpenFee(t *testing.T) {
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	api := New(&config.Config{}, conn)
	router := chi.NewRouter()
	openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
		Middlewares: []openapi.MiddlewareFunc{asAdmin(t)}})
	router.Method(http.MethodGet, "/api/v2/reports/outstanding-fees", asAdmin(t)(http.HandlerFunc(api.OutstandingFeesReport)))

	// The exit date is stored as midnight UTC, as the member dialog sends it.
	today := time.Now().UTC().Truncate(24 * time.Hour)
	names := []string{"Yesterday", "Today", "Tomorrow"}
	for i, name := range names {
		var member openapi.Member
		if code := doJSON(t, router, http.MethodPost, "/api/v2/members", map[string]any{
			"number": i + 1, "firstName": "Exit", "lastName": name, "exitDate": today.AddDate(0, 0, i-1),
		}, &member); code != http.StatusCreated {
			t.Fatalf("create %s: %d", name, code)
		}
		if code := doJSON(t, router, http.MethodPost, "/api/v2/finance/memberfees", map[string]any{
			"memberId": member.Id, "amount": 60, "dueDate": "2026-01-15T00:00:00Z", "year": 2026,
		}, nil); code != http.StatusCreated {
			t.Fatalf("create fee of %s: %d", name, code)
		}
	}

	var list openapi.MembersListResponse
	if code := doJSON(t, router, http.MethodGet, "/api/v2/members", nil, &list); code != http.StatusOK {
		t.Fatalf("list members: %d", code)
	}
	var listed []string
	for _, m := range list.Items {
		listed = append(listed, m.LastName)
	}
	for _, name := range names {
		if !slices.Contains(listed, name) {
			t.Errorf("member list %v lacks %s", listed, name)
		}
	}

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/api/v2/reports/outstanding-fees?from=2026-01-01&to=2026-12-31&format=csv", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("report: %d %s", rec.Code, rec.Body)
	}
	for _, name := range names {
		if want := `"` + name + `, Exit",60.00,0.00,60.00`; !strings.Contains(rec.Body.String(), want) {
			t.Errorf("report lacks %q:\n%s", want, rec.Body)
		}
	}
}
