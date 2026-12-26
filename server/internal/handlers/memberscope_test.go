package handlers

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// memberScopeSetup serves the generated routes without ScopeGuard, so the
// handler's own scope check is what is tested, and creates a member in local
// mode.
func memberScopeSetup(t *testing.T) (*sql.DB, http.Handler, map[string]any, string) {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	router := chi.NewRouter()
	openapi.HandlerWithOptions(New(&config.Config{}, conn), openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
		Middlewares: []openapi.MiddlewareFunc{asAdmin(t)}})

	body := map[string]any{
		"number": 7, "firstName": "Grace", "lastName": "Hopper", "gender": "female",
		"email": "grace@example.org", "iban": "DE02120300000000202051",
	}
	var created openapi.Member
	if code := doJSON(t, router, http.MethodPost, "/api/v2/members", body, &created); code != http.StatusCreated {
		t.Fatalf("create member: %d", code)
	}
	return conn, router, body, created.Id
}

// doRaw sends body as JSON and returns the recorded response.
func doRaw(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		t.Fatal(err)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewReader(data)))
	return rec
}

// lockClub turns the database into a club whose device keys are not
// unlocked: the status is readable and no scope is writable.
func lockClub(t *testing.T, conn *sql.DB) {
	t.Helper()
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		VALUES (1, 'club', 'Testverein', 'pub', 'age', x'00', x'00', 'member')`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM sync_outbox`); err != nil {
		t.Fatal(err)
	}
}

// Without write permission, saving a member with unchanged values writes
// nothing and succeeds; changed values are refused with 403 and nothing is
// written.
func TestUpdateMemberRespectsReadOnlyScopes(t *testing.T) {
	conn, h, body, id := memberScopeSetup(t)
	lockClub(t, conn)
	path := "/api/v2/members/" + id
	delete(body, "iban")  // the locked device gets neither bank data (#643)
	delete(body, "email") // nor contact data (#718)
	body["expectedVersionToken"] = memberToken(t, h, path)

	var got openapi.Member
	if code := doJSON(t, h, http.MethodPut, path, body, &got); code != http.StatusOK {
		t.Fatalf("unchanged save without permission = %d, want 200", code)
	}
	if n := countRows(t, conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops after unchanged save, want 0", n)
	}

	for _, change := range []map[string]any{
		{"firstName": "Amazing Grace"},
		{"email": "g@example.org"},
		{"iban": "DE89370400440532013000"},
	} {
		changed := map[string]any{}
		for k, v := range body {
			changed[k] = v
		}
		for k, v := range change {
			changed[k] = v
		}
		rec := doRaw(t, h, http.MethodPut, path, changed)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("save of %v without permission = %d (%s), want 403", change, rec.Code, rec.Body.String())
		}
		if c := errorCode(t, rec.Body.String()); c != "READ_ONLY_AREA" {
			t.Errorf("error code = %q, want READ_ONLY_AREA", c)
		}
		if n := countRows(t, conn, "sync_outbox"); n != 0 {
			t.Errorf("%d ops after refused save of %v, want 0", n, change)
		}
	}
	if code := doJSON(t, h, http.MethodGet, path, nil, &got); code != http.StatusOK {
		t.Fatalf("get: %d", code)
	}
	var iban, email string
	if err := conn.QueryRow(`SELECT b.iban, c.email FROM member_bank_details b JOIN member_contacts c ON c.member_id = b.member_id
		WHERE b.member_id = ? AND b.deleted_at IS NULL AND c.deleted_at IS NULL`, id).Scan(&iban, &email); err != nil {
		t.Fatal(err)
	}
	if got.FirstName != "Grace" || email != "grace@example.org" || iban != "DE02120300000000202051" {
		t.Errorf("member changed by refused saves: %+v, IBAN %s, email %s", got, iban, email)
	}
}

// If the permissions cannot be read, saving a member fails closed with 503.
func TestUpdateMemberFailsClosedOnStatusError(t *testing.T) {
	conn, h, body, id := memberScopeSetup(t)
	body["expectedVersionToken"] = memberToken(t, h, "/api/v2/members/"+id)
	if _, err := conn.Exec(`DROP TABLE sync_club`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`DELETE FROM sync_outbox`); err != nil {
		t.Fatal(err)
	}
	body["firstName"] = "Amazing Grace"
	rec := doRaw(t, h, http.MethodPut, "/api/v2/members/"+id, body)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("save on status error = %d (%s), want 503", rec.Code, rec.Body.String())
	}
	if c := errorCode(t, rec.Body.String()); c != "COLLAB_STATUS_UNAVAILABLE" {
		t.Errorf("error code = %q, want COLLAB_STATUS_UNAVAILABLE", c)
	}
	if n := countRows(t, conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops after save on status error, want 0", n)
	}
}
