package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/collab"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// erasureSetup serves the API behind the JWT middleware and ScopeGuard, as
// the app does, and returns a function that sends a request with a token of
// the given role.
func erasureSetup(t *testing.T) (*sql.DB, func(role openapi.AppRole, method, path string, body any) *httptest.ResponseRecorder) {
	t.Helper()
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
	do := func(role openapi.AppRole, method, path string, body any) *httptest.ResponseRecorder {
		data, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		token, err := auth.NewToken("admin@example.org", role, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(data))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	return conn, do
}

func erasureCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var e openapi.ErrorResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &e); err != nil || e.Code == nil {
		return ""
	}
	return *e.Code
}

func TestEraseMemberEndpoint(t *testing.T) {
	conn, do := erasureSetup(t)
	create := func(number int, exitDate any) string {
		body := map[string]any{"number": number, "firstName": "Erika", "lastName": "Musterfrau", "gender": "female",
			"email": fmt.Sprintf("erika%d@example.org", number), "iban": "DE02120300000000202051"}
		if exitDate != nil {
			body["exitDate"] = exitDate
		}
		rec := do(openapi.ADMIN, http.MethodPost, "/api/v2/members", body)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create member: %d %s", rec.Code, rec.Body)
		}
		var m openapi.Member
		if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
			t.Fatal(err)
		}
		return m.Id
	}
	left := create(1, "2025-01-31T00:00:00Z")
	active := create(2, nil)
	erase := func(role openapi.AppRole, id string, body any) *httptest.ResponseRecorder {
		return do(role, http.MethodPost, "/api/v2/members/"+id+"/erasure", body)
	}
	confirm := map[string]any{"confirmLastName": "Musterfrau"}

	for _, role := range []openapi.AppRole{openapi.SECRETARY, openapi.TREASURER, openapi.READONLY} {
		if rec := erase(role, left, confirm); rec.Code != http.StatusForbidden {
			t.Errorf("%s: %d, want 403", role, rec.Code)
		}
	}
	for _, tc := range []struct {
		name string
		id   string
		body any
		want int
		code string
	}{
		{"missing confirmation", left, map[string]any{}, http.StatusBadRequest, "ERASURE_NOT_CONFIRMED"},
		{"wrong confirmation", left, map[string]any{"confirmLastName": "Muster"}, http.StatusBadRequest, "ERASURE_NOT_CONFIRMED"},
		{"unknown field", left, map[string]any{"confirmLastName": "Musterfrau", "force": true}, http.StatusBadRequest, ""},
		{"unknown member", dbpkg.NewID(), confirm, http.StatusNotFound, ""},
		{"member has not left", active, confirm, http.StatusConflict, "MEMBER_NOT_LEFT"},
	} {
		rec := erase(openapi.ADMIN, tc.id, tc.body)
		if rec.Code != tc.want || erasureCode(t, rec) != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, rec.Code, rec.Body, tc.want, tc.code)
		}
	}
	var before int
	conn.QueryRow(`SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`).Scan(&before)
	if before != 0 {
		t.Fatalf("refused erasures left %d purge marks", before)
	}

	rec := erase(openapi.ADMIN, left, confirm)
	if rec.Code != http.StatusOK {
		t.Fatalf("erase: %d %s", rec.Code, rec.Body)
	}
	var res openapi.MemberErasureResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.Rows < 3 || !slices.Equal(res.Scopes, []string{"members.bank", "members.contact", "members.core"}) {
		t.Errorf("result %+v", res)
	}
	if rec := do(openapi.ADMIN, http.MethodGet, "/api/v2/members/"+left, nil); rec.Code != http.StatusNotFound {
		t.Errorf("erased member is still readable: %d", rec.Code)
	}
	var last string
	conn.QueryRow(`SELECT last_name FROM members WHERE id = ?`, left).Scan(&last)
	if last != "" {
		t.Errorf("last name after erasure: %q", last)
	}
	// The erasure is in the audit log, by id only.
	var action string
	var data *string
	if err := conn.QueryRow(`SELECT action, data FROM audit_log WHERE entity = 'MemberErasure' AND entity_id = ?`, left).Scan(&action, &data); err != nil {
		t.Fatalf("audit entry: %v", err)
	}
	if action != "DELETE" || data != nil {
		t.Errorf("audit entry %s %v", action, data)
	}

	if rec := erase(openapi.ADMIN, left, confirm); rec.Code != http.StatusConflict || erasureCode(t, rec) != "MEMBER_ALREADY_ERASED" {
		t.Errorf("second erasure: %d %s", rec.Code, rec.Body)
	}
}

// In a club whose device keys are locked nothing is writable, so the
// erasure is refused before anything is read or written.
func TestEraseMemberInLockedClub(t *testing.T) {
	conn, do := erasureSetup(t)
	rec := do(openapi.ADMIN, http.MethodPost, "/api/v2/members", map[string]any{
		"number": 1, "firstName": "Erika", "lastName": "Musterfrau", "gender": "female", "exitDate": "2025-01-31T00:00:00Z"})
	if rec.Code != http.StatusCreated {
		t.Fatalf("create member: %d", rec.Code)
	}
	var m openapi.Member
	json.Unmarshal(rec.Body.Bytes(), &m)
	lockClub(t, conn)
	rec = do(openapi.ADMIN, http.MethodPost, "/api/v2/members/"+m.Id+"/erasure", map[string]any{"confirmLastName": "Musterfrau"})
	if rec.Code != http.StatusForbidden {
		t.Errorf("erasure in a locked club: %d %s, want 403", rec.Code, rec.Body)
	}
	var last string
	conn.QueryRow(`SELECT last_name FROM members WHERE id = ?`, m.Id).Scan(&last)
	if last != "Musterfrau" {
		t.Errorf("last name %q", last)
	}
}

// The device must be able to write the admin scope, and in a club purge ops
// are only written once this app applies received ones.
func TestErasureRefusal(t *testing.T) {
	perms := func(admin string) map[dbpkg.Scope]string {
		p := map[dbpkg.Scope]string{}
		for _, s := range dbpkg.Scopes {
			p[s] = collab.PermWrite
		}
		p[dbpkg.ScopeAdmin] = admin
		return p
	}
	for _, tc := range []struct {
		name    string
		status  collab.Status
		applied bool
		want    int
		code    string
	}{
		{"local mode", collab.Status{Mode: "local", Permissions: perms(collab.PermWrite)}, false, 0, ""},
		{"club, purges applied", collab.Status{Mode: "member", Permissions: perms(collab.PermWrite)}, true, 0, ""},
		{"club, purges not applied yet", collab.Status{Mode: "member", Permissions: perms(collab.PermWrite)}, false, http.StatusConflict, "ERASURE_NOT_AVAILABLE"},
		{"club, admin read-only", collab.Status{Mode: "member", Permissions: perms(collab.PermRead)}, true, http.StatusForbidden, "FORBIDDEN"},
		{"club, no admin access", collab.Status{Mode: "member", Permissions: perms(collab.PermNone)}, true, http.StatusForbidden, "FORBIDDEN"},
	} {
		st := tc.status
		got, code, _ := erasureRefusal(&st, tc.applied)
		if got != tc.want || code != tc.code {
			t.Errorf("%s: %d %s, want %d %s", tc.name, got, code, tc.want, tc.code)
		}
	}
}

// A club creation refused because of the purge marks of an erasure answers
// 409 CLUB_CREATE_NOT_AVAILABLE, which the setup wizard translates.
func TestCollabErrorClubCreateNotAvailable(t *testing.T) {
	rec := httptest.NewRecorder()
	collabError(rec, fmt.Errorf("create: %w", collab.ErrClubCreateNotAvailable))
	if rec.Code != http.StatusConflict || erasureCode(t, rec) != "CLUB_CREATE_NOT_AVAILABLE" {
		t.Errorf("answer %d %s, want 409 CLUB_CREATE_NOT_AVAILABLE", rec.Code, rec.Body)
	}
}
