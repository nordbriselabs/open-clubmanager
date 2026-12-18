package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

func TestQualificationRules(t *testing.T) {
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
	router.Post("/api/v2/qualification-types", wrap(api.CreateQualificationType))
	router.Post("/api/v2/members/{id}/qualifications", wrap(api.CreateQualification))
	router.Get("/api/v2/qualification-rules", wrap(api.ListQualificationRules))
	router.Post("/api/v2/qualification-rules", wrap(api.CreateQualificationRule))
	router.Delete("/api/v2/qualification-rules/{id}", wrap(api.DeleteQualificationRule))

	call := func(role openapi.AppRole, method, path, body string) *httptest.ResponseRecorder {
		token, err := auth.NewToken("sec@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	var group struct{ Id string }
	if code := doJSON(t, router, http.MethodPost, "/api/v2/groups", map[string]any{"name": "Jugend"}, &group); code != http.StatusCreated {
		t.Fatalf("create group: %d", code)
	}
	var m openapi.Member
	if code := doJSON(t, router, http.MethodPost, "/api/v2/members", map[string]any{
		"number": 1, "firstName": "Ada", "lastName": "Lovelace", "groupIds": []string{group.Id},
	}, &m); code != http.StatusCreated {
		t.Fatalf("create member: %d", code)
	}
	rec := call(openapi.ADMIN, http.MethodPost, "/api/v2/qualification-types", `{"name":"Trainerlizenz","validityMonths":48}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create type: %d %s", rec.Code, rec.Body)
	}
	typeID := between(rec.Body.String(), `"id":"`, `"`)
	ruleBody := `{"groupId":"` + group.Id + `","typeId":"` + typeID + `"}`

	// Only administrators and secretaries see and change rules.
	for _, role := range []openapi.AppRole{openapi.READONLY, openapi.TREASURER, openapi.TRAINER} {
		if rec := call(role, http.MethodGet, "/api/v2/qualification-rules", ""); rec.Code != http.StatusForbidden {
			t.Errorf("%s may list: %d", role, rec.Code)
		}
		if rec := call(role, http.MethodPost, "/api/v2/qualification-rules", ruleBody); rec.Code != http.StatusForbidden {
			t.Errorf("%s may create: %d", role, rec.Code)
		}
	}

	for _, tc := range []struct{ name, body string }{
		{"invalid json", `{`},
		{"no group", `{"typeId":"` + typeID + `"}`},
		{"no type", `{"groupId":"` + group.Id + `"}`},
		{"unknown field", `{"groupId":"` + group.Id + `","typeId":"` + typeID + `","x":1}`},
		{"unknown group", `{"groupId":"nope","typeId":"` + typeID + `"}`},
		{"unknown type", `{"groupId":"` + group.Id + `","typeId":"nope"}`},
	} {
		if rec := call(openapi.SECRETARY, http.MethodPost, "/api/v2/qualification-rules", tc.body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", tc.name, rec.Code, rec.Body)
		}
	}

	rec = call(openapi.SECRETARY, http.MethodPost, "/api/v2/qualification-rules", ruleBody)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create rule: %d %s", rec.Code, rec.Body)
	}
	// The answer is the created rule, shaped as in the list.
	var created qualificationRuleJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	if created.ID == "" || created.Group.ID != group.Id || created.Group.Name != "Jugend" ||
		created.Type.ID != typeID || created.Type.Name != "Trainerlizenz" ||
		created.Status != "missing" || created.Holders != 0 {
		t.Errorf("created rule: %s", rec.Body)
	}
	ruleID := created.ID
	rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/qualification-rules", "")
	var listed []qualificationRuleJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &listed); err != nil || len(listed) != 1 || !reflect.DeepEqual(listed[0], created) {
		t.Errorf("list after create: %s, want only %+v (%v)", rec.Body, created, err)
	}
	if rec := call(openapi.SECRETARY, http.MethodPost, "/api/v2/qualification-rules", ruleBody); rec.Code != http.StatusConflict {
		t.Errorf("duplicate rule: %d, want 409", rec.Code)
	}

	issued := time.Now().AddDate(-1, 0, 0).Format(dateLayout)
	if rec := call(openapi.SECRETARY, http.MethodPost, "/api/v2/members/"+m.Id+"/qualifications",
		`{"typeId":"`+typeID+`","issuedDate":"`+issued+`"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create qualification: %d %s", rec.Code, rec.Body)
	}
	rec = call(openapi.ADMIN, http.MethodGet, "/api/v2/qualification-rules", "")
	body := rec.Body.String()
	if rec.Code != http.StatusOK || !strings.Contains(body, `"status":"met"`) || !strings.Contains(body, `"holders":1`) ||
		!strings.Contains(body, `"name":"Jugend"`) || !strings.Contains(body, `"name":"Trainerlizenz"`) {
		t.Errorf("list: %d %s", rec.Code, body)
	}

	if rec := call(openapi.READONLY, http.MethodDelete, "/api/v2/qualification-rules/"+ruleID, ""); rec.Code != http.StatusForbidden {
		t.Errorf("read-only may delete: %d", rec.Code)
	}
	if rec := call(openapi.SECRETARY, http.MethodDelete, "/api/v2/qualification-rules/"+ruleID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := call(openapi.SECRETARY, http.MethodDelete, "/api/v2/qualification-rules/"+ruleID, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete twice: %d, want 404", rec.Code)
	}
	if rec := call(openapi.ADMIN, http.MethodGet, "/api/v2/qualification-rules", ""); rec.Code != http.StatusOK || strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("list after delete: %d %s", rec.Code, rec.Body)
	}
}
