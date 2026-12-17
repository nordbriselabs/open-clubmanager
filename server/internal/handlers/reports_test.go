package handlers

import (
	"context"
	"encoding/json"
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

func TestReports(t *testing.T) {
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	const secret = "test-secret"
	api := New(&config.Config{JWTSecret: secret}, conn)
	router := chi.NewRouter()
	openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
		Middlewares: []openapi.MiddlewareFunc{api.ScopeGuard, auth.Middleware(secret)}})
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(secret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get("/api/v2/reports/members", wrap(api.MemberListReport))
	router.Get("/api/v2/reports/cash", wrap(api.CashReport))
	router.Get("/api/v2/reports/inventory", wrap(api.InventoryReport))

	call := func(role openapi.AppRole, method, path, body string) *httptest.ResponseRecorder {
		token, err := auth.NewToken(strings.ToLower(string(role))+"@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept-Language", "de-DE")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	admin := func(method, path, body string) string {
		rec := call(openapi.ADMIN, method, path, body)
		if rec.Code >= 300 {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Body.String()
	}
	var group struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(admin(http.MethodPost, "/api/v2/groups", `{"name":"Jugend"}`)), &group)
	admin(http.MethodPost, "/api/v2/members", `{"number":1,"firstName":"Ida","lastName":"Kite","email":"ida@example.org",`+
		`"entryDate":"2020-01-01T00:00:00Z","iban":"DE02120300000000202051","groupIds":["`+group.ID+`"]}`)
	admin(http.MethodPost, "/api/v2/members", `{"number":2,"firstName":"Old","lastName":"Gone","entryDate":"2000-01-01T00:00:00Z",`+
		`"exitDate":"2019-12-31T00:00:00Z"}`)
	admin(http.MethodPost, "/api/v2/finance/transactions", `{"date":"2025-12-01T00:00:00Z","description":"Beitrag","amount":100,"type":"income","category":"Beiträge"}`)
	admin(http.MethodPost, "/api/v2/finance/transactions", `{"date":"2026-02-01T00:00:00Z","description":"Halle","amount":40,"type":"expense","category":"Hallenmiete"}`)

	const period = "from=2026-01-01&to=2026-12-31"

	t.Run("member list as CSV", func(t *testing.T) {
		rec := call(openapi.SECRETARY, http.MethodGet, "/api/v2/reports/members?"+period+"&status=active&columns=number,name,email&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		if got := rec.Body.String(); got != "Nr.,Name,E-Mail\n1,\"Kite, Ida\",ida@example.org\n" {
			t.Fatalf("csv = %q", got)
		}
		if !strings.Contains(rec.Header().Get("Content-Disposition"), "members-2026-01-01-2026-12-31.csv") {
			t.Errorf("disposition = %q", rec.Header().Get("Content-Disposition"))
		}
	})

	t.Run("member list as PDF with group filter", func(t *testing.T) {
		rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&groupId="+group.ID+"&columns=name,iban&format=pdf", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" {
			t.Fatalf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Jugend") || !strings.Contains(body, "DE02120300000000202051") || strings.Contains(body, "Gone") {
			t.Fatal("PDF lacks the filter name or bank data, or has a member outside the group")
		}
	})

	t.Run("no bank data for trainers", func(t *testing.T) {
		for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.SECRETARY, openapi.READONLY} {
			rec := call(role, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&columns=name,iban&format=csv", "")
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "DE02") {
				t.Fatalf("%s: %d %s", role, rec.Code, rec.Body)
			}
		}
		rec := call(openapi.TRAINER, http.MethodGet, "/api/v2/reports/members?"+period+"&status=all&columns=name&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("trainer without bank column: %d %s", rec.Code, rec.Body)
		}
	})

	t.Run("bad member list requests", func(t *testing.T) {
		for _, q := range []string{
			period + "&status=all&columns=name&format=xlsx",
			period + "&status=gone&columns=name&format=csv",
			period + "&status=all&columns=password&format=csv",
			period + "&status=all&columns=&format=csv",
			"from=2026-12-31&to=2026-01-01&status=active&columns=name&format=csv",
		} {
			if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/members?"+q, ""); rec.Code != http.StatusBadRequest {
				t.Errorf("%s: %d", q, rec.Code)
			}
		}
	})

	t.Run("cash report", func(t *testing.T) {
		rec := call(openapi.TREASURER, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		want := "type,category,amount\nopening,,100.00\nexpense,Hallenmiete,40.00\nclosing,,60.00\n"
		if got := rec.Body.String(); got != want {
			t.Fatalf("csv = %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Fatalf("Cache-Control = %q", got)
		}
		rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=pdf", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Kassenbericht") {
			t.Fatalf("pdf: %d", rec.Code)
		}
	})

	t.Run("club name in the PDF header", func(t *testing.T) {
		pdfs := []string{
			"/api/v2/reports/members?" + period + "&status=all&columns=number,name&format=pdf",
			"/api/v2/reports/cash?" + period + "&format=pdf",
			"/api/v2/reports/inventory?format=pdf",
		}
		const header = "(TV Musterstadt e.V.) Tj"
		admin(http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"TV Musterstadt e.V."}`)
		for _, path := range pdfs {
			if body := admin(http.MethodGet, path, ""); !strings.Contains(body, header) {
				t.Errorf("%s: no club name in the PDF", path)
			}
		}
		// The CSV stays data only.
		if body := admin(http.MethodGet, "/api/v2/reports/cash?"+period+"&format=csv", ""); strings.Contains(body, "Musterstadt") {
			t.Errorf("club name in the CSV: %q", body)
		}
		admin(http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":""}`)
		for _, path := range pdfs {
			if body := admin(http.MethodGet, path, ""); strings.Contains(body, "Musterstadt") {
				t.Errorf("%s: club name printed after it was cleared", path)
			}
		}
	})

	t.Run("cash report only for finance roles", func(t *testing.T) {
		for _, role := range []openapi.AppRole{openapi.TRAINER, openapi.SECRETARY, openapi.READONLY} {
			if rec := call(role, http.MethodGet, "/api/v2/reports/cash?"+period+"&format=pdf", ""); rec.Code != http.StatusForbidden {
				t.Errorf("%s: %d", role, rec.Code)
			}
		}
	})
}
