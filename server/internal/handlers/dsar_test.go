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

func TestExportMemberData(t *testing.T) {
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
		Middlewares: []openapi.MiddlewareFunc{asAdmin(t)}})
	router.Get("/api/v2/members/{id}/data-export", func(w http.ResponseWriter, r *http.Request) {
		auth.Middleware(secret)(http.HandlerFunc(api.ExportMemberData)).
			ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
	})

	var m openapi.Member
	if code := doJSON(t, router, http.MethodPost, "/api/v2/members", map[string]any{
		"number": 7, "firstName": "Ada", "lastName": "Lovelace", "email": "ada@example.org", "iban": "DE02120300000000202051",
		"gender": "female",
	}, &m); code != http.StatusCreated {
		t.Fatalf("create member: %d", code)
	}

	get := func(role openapi.AppRole, path string) *httptest.ResponseRecorder {
		token, err := auth.NewToken("export@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// The export is complete, bank data and finances included, so only
	// administrators get it (#643).
	for _, role := range allAppRoles {
		if role == openapi.ADMIN {
			continue
		}
		for _, format := range []string{"pdf", "json"} {
			rec := get(role, "/api/v2/members/"+m.Id+"/data-export?format="+format)
			if rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "DE02120300000000202051") {
				t.Errorf("%s as %s: %d, want 403", format, role, rec.Code)
			}
		}
	}
	if rec := get(openapi.ADMIN, "/api/v2/members/nope/data-export"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown member: %d, want 404", rec.Code)
	}

	rec := get(openapi.ADMIN, "/api/v2/members/"+m.Id+"/data-export?format=json")
	if rec.Code != http.StatusOK {
		t.Fatalf("json: %d %s", rec.Code, rec.Body)
	}
	var report struct {
		Sections []struct {
			Key     string
			Records []map[string]any
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatal(err)
	}
	found := map[string]int{}
	for _, s := range report.Sections {
		found[s.Key] = len(s.Records)
	}
	if found["masterData"] != 1 || found["bank"] != 1 || !strings.Contains(rec.Body.String(), "DE02120300000000202051") {
		t.Errorf("sections = %v", found)
	}
	for _, s := range report.Sections {
		if s.Key == "masterData" && (len(s.Records) != 1 || s.Records[0]["gender"] != "female") {
			t.Errorf("gender missing in the master data: %v", s.Records)
		}
	}
	if _, ok := found["fees"]; !ok {
		t.Errorf("fees section missing: %v", found)
	}

	rec = get(openapi.ADMIN, "/api/v2/members/"+m.Id+"/data-export")
	if rec.Code != http.StatusOK || !strings.HasPrefix(rec.Body.String(), "%PDF-") || !strings.Contains(rec.Body.String(), "Lovelace") {
		t.Errorf("pdf: %d, %.20q", rec.Code, rec.Body.String())
	}
	checkPlainPDF(t, "data export", rec.Body.String())
	if strings.Contains(rec.Body.String(), "TV Vorlage") {
		t.Error("club name in the data export without a template")
	}

	entries, err := api.store().ListAudit(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, e := range entries {
		if e.Entity == "MemberDataExport" && e.EntityID == m.Id && e.UserID == "export@example.org" {
			n++
		}
	}
	if n != 2 {
		t.Errorf("audit entries for exports = %d, want 2", n)
	}

	// With a print template the export carries all of it, page numbers in
	// English like the report.
	useTestTemplate(t, api)
	rec = get(openapi.ADMIN, "/api/v2/members/"+m.Id+"/data-export")
	if rec.Code != http.StatusOK {
		t.Fatalf("pdf with template: %d", rec.Code)
	}
	checkTemplatePDF(t, "data export", rec.Body.String(), tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
	if !strings.Contains(rec.Body.String(), "(Page 1 of ") {
		t.Error("no page number in the data export")
	}
}
