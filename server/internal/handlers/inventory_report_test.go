package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

func TestInventoryReport(t *testing.T) {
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
	router.Get("/api/v2/reports/inventory", wrap(api.InventoryReport))
	router.Put("/api/v2/inventory/items/{id}/status", wrap(api.SetItemStatus))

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
	var id struct {
		ID string `json:"id"`
	}
	create := func(path, body string) string {
		rec := call(openapi.ADMIN, http.MethodPost, path, body)
		if rec.Code >= 300 {
			t.Fatalf("POST %s: %d %s", path, rec.Code, rec.Body)
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &id); err != nil {
			t.Fatal(err)
		}
		return id.ID
	}
	member := create("/api/v2/members", `{"number":1,"firstName":"Ida","lastName":"Kite","entryDate":"2020-01-01T00:00:00Z"}`)
	ball := create("/api/v2/inventory/items", `{"name":"Ball","category":"Sport","quantity":10,"location":"Halle",`+
		`"purchaseDate":"2024-03-01T00:00:00Z","purchasePrice":199.99}`)
	beamer := create("/api/v2/inventory/items", `{"name":"Beamer","category":"Technik","quantity":1,"location":"Büro","purchasePrice":450.5}`)
	create("/api/v2/inventory/items", `{"name":"Zelt","category":"Lager","quantity":1,"location":"Keller"}`)
	create("/api/v2/inventory/loans", `{"itemId":"`+ball+`","memberId":"`+member+`","loanedAt":"2026-03-05T00:00:00Z","notes":""}`)
	if rec := call(openapi.ADMIN, http.MethodPut, "/api/v2/inventory/items/"+beamer+"/status", `{"condition":"damaged"}`); rec.Code != http.StatusOK {
		t.Fatalf("status: %d %s", rec.Code, rec.Body)
	}

	t.Run("CSV with total and loan", func(t *testing.T) {
		rec := call(openapi.TRAINER, http.MethodGet, "/api/v2/reports/inventory?format=csv", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%d %s", rec.Code, rec.Body)
		}
		want := "Bezeichnung,Kategorie,Standort,Zustand,Menge,Kaufdatum,Kaufpreis,Ausgeliehen an,Ausgeliehen seit\n" +
			"Ball,Sport,Halle,Einsatzbereit,10,01.03.2024,199.99,\"Kite, Ida\",05.03.2026\n" +
			"Beamer,Technik,Büro,Beschädigt,1,,450.50,,\n" +
			"Zelt,Lager,Keller,Einsatzbereit,1,,,,\n" +
			"Gesamtwert,,,,,,650.49,,\n"
		if got := rec.Body.String(); got != want {
			t.Fatalf("csv =\n%s\nwant\n%s", got, want)
		}
		if !strings.Contains(rec.Header().Get("Content-Disposition"), `filename="inventory-`) || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("headers = %v", rec.Header())
		}
	})

	t.Run("PDF", func(t *testing.T) {
		rec := call(openapi.READONLY, http.MethodGet, "/api/v2/reports/inventory?format=pdf", "")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/pdf" {
			t.Fatalf("%d %s", rec.Code, rec.Header().Get("Content-Type"))
		}
		if body := rec.Body.String(); !strings.Contains(body, "Inventarliste") || !strings.Contains(body, "Kite, Ida seit 05.03.2026") {
			t.Fatal("PDF lacks title or loan")
		}
	})

	t.Run("XLSX", func(t *testing.T) {
		rec := call(openapi.TRAINER, http.MethodGet, "/api/v2/reports/inventory?format=xlsx", "")
		book := readXLSXResponse(t, rec, "inventory-"+time.Now().Format("2006-01-02")+".xlsx")
		want := [][]string{
			{"s:Bezeichnung", "s:Kategorie", "s:Standort", "s:Zustand", "s:Menge", "s:Kaufdatum", "s:Kaufpreis", "s:Ausgeliehen an", "s:Ausgeliehen seit"},
			{"s:Ball", "s:Sport", "s:Halle", "s:Einsatzbereit", "i:10", "d:2024-03-01", "a:199.99", "s:Kite, Ida", "d:2026-03-05"},
			{"s:Beamer", "s:Technik", "s:Büro", "s:Beschädigt", "i:1", "", "a:450.50"},
			{"s:Zelt", "s:Lager", "s:Keller", "s:Einsatzbereit", "i:1"},
			{"s:Gesamtwert", "", "", "", "", "", "a:650.49"},
		}
		if book.Sheet != "Inventarliste" || !slices.EqualFunc(book.Rows, want, slices.Equal) {
			t.Fatalf("book = %+v", book)
		}
	})

	t.Run("bad format", func(t *testing.T) {
		if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/inventory?format=ods", ""); rec.Code != http.StatusBadRequest {
			t.Errorf("ods: %d", rec.Code)
		}
	})

	t.Run("no inventory rights", func(t *testing.T) {
		// A club whose device keys are not unlocked: the status is readable
		// and grants no scope, inventory included.
		if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
			VALUES (1, 'club', 'Testverein', 'pub', 'age', x'00', x'00', 'member')`); err != nil {
			t.Fatal(err)
		}
		for _, format := range []string{"csv", "pdf", "xlsx"} {
			rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/reports/inventory?format="+format, "")
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "Ball") {
				t.Errorf("%s without inventory rights: %d %s", format, rec.Code, rec.Body)
			}
		}
	})
}
