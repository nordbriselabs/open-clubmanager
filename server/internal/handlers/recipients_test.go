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

func TestMailRecipientsEndpoint(t *testing.T) {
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
	router.Get("/api/v2/mail-recipients", func(w http.ResponseWriter, r *http.Request) {
		auth.Middleware(secret)(http.HandlerFunc(api.ListMailRecipients)).ServeHTTP(w,
			r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
	})

	var group openapi.NamedEntity
	if code := doJSON(t, router, http.MethodPost, "/api/v2/groups", map[string]any{"name": "Jugend"}, &group); code != http.StatusCreated {
		t.Fatalf("create group: %d", code)
	}
	members := []map[string]any{
		{"number": 1, "firstName": "Pia", "lastName": "Kite", "email": "pia@example.org", "groupIds": []string{group.Id}},
		{"number": 2, "firstName": "=Ole", "lastName": "Kite", "street": "Strand 5", "postalCode": "24103", "city": "Kiel",
			"groupIds": []string{group.Id}},
		{"number": 3, "firstName": "Max", "lastName": "Kite", "email": "max@example.org", "exitDate": "2020-01-31T00:00:00.000Z"},
	}
	ids := make([]string, len(members))
	for i, body := range members {
		var m openapi.Member
		if code := doJSON(t, router, http.MethodPost, "/api/v2/members", body, &m); code != http.StatusCreated {
			t.Fatalf("create member %d: %d", i, code)
		}
		ids[i] = m.Id
	}
	if code := doJSON(t, router, http.MethodPost, "/api/v2/finance/memberfees", map[string]any{
		"memberId": ids[1], "amount": 60, "dueDate": "2026-03-01T00:00:00.000Z", "year": 2026,
	}, nil); code != http.StatusCreated {
		t.Fatalf("create fee: %d", code)
	}

	call := func(role openapi.AppRole, query string) *httptest.ResponseRecorder {
		token, err := auth.NewToken("sec@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v2/mail-recipients"+query, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	decode := func(rec *httptest.ResponseRecorder) mailRecipientsJSON {
		t.Helper()
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		var out mailRecipientsJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}

	// Without login there is no list.
	req := httptest.NewRequest(http.MethodGet, "/api/v2/mail-recipients", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("anonymous: %d, want 401", rec.Code)
	}

	// Contact data must not be kept in any cache, in JSON or CSV.
	for _, q := range []string{"", "?format=csv&list=email", "?format=csv&list=letter"} {
		if rec := call(openapi.ADMIN, q); rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%q: status %d, Cache-Control %q, want no-store", q, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}

	// Active members by default; the address only for those without e-mail.
	out := decode(call(openapi.READONLY, ""))
	if len(out.WithEmail) != 1 || out.WithEmail[0].Email != "pia@example.org" || out.WithEmail[0].Street != nil {
		t.Errorf("withEmail = %+v", out.WithEmail)
	}
	if len(out.WithoutEmail) != 1 || out.WithoutEmail[0].City == nil || *out.WithoutEmail[0].City != "Kiel" {
		t.Errorf("withoutEmail = %+v", out.WithoutEmail)
	}
	if out := decode(call(openapi.TRAINER, "?status=all")); len(out.WithEmail) != 2 {
		t.Errorf("status=all: %+v", out.WithEmail)
	}
	if out := decode(call(openapi.SECRETARY, "?status=former")); len(out.WithEmail) != 1 || out.WithEmail[0].FirstName != "Max" {
		t.Errorf("status=former: %+v", out.WithEmail)
	}
	if out := decode(call(openapi.ADMIN, "?groupIds="+group.Id+",unknown&status=all")); len(out.WithEmail) != 1 || len(out.WithoutEmail) != 1 {
		t.Errorf("group filter: %+v", out)
	}

	// The fee filter shows finance data: only for roles that see finances.
	if rec := call(openapi.READONLY, "?feeOpen=true"); rec.Code != http.StatusForbidden {
		t.Errorf("read-only with feeOpen: %d, want 403", rec.Code)
	}
	if rec := call(openapi.SECRETARY, "?feeOpen=true"); rec.Code != http.StatusForbidden {
		t.Errorf("secretary with feeOpen: %d, want 403", rec.Code)
	}
	if out := decode(call(openapi.TREASURER, "?feeOpen=true")); len(out.WithEmail) != 0 || len(out.WithoutEmail) != 1 {
		t.Errorf("feeOpen: %+v", out)
	}

	for _, q := range []string{"?status=gone", "?feeOpen=maybe", "?format=xml", "?format=csv&list=fax"} {
		if rec := call(openapi.ADMIN, q); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, rec.Code)
		}
	}

	// CSV exports: e-mail list and letter list, formulas neutralised.
	rec = call(openapi.ADMIN, "?format=csv&list=email")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Fatalf("csv email: %d %s", rec.Code, rec.Header())
	}
	if got := rec.Body.String(); got != "number,firstName,lastName,email\n1,Pia,Kite,pia@example.org\n" {
		t.Errorf("csv email = %q", got)
	}
	rec = call(openapi.ADMIN, "?format=csv&list=letter")
	if got := rec.Body.String(); got != "number,firstName,lastName,street,postalCode,city\n2,'=Ole,Kite,Strand 5,24103,Kiel\n" {
		t.Errorf("csv letter = %q", got)
	}
}
