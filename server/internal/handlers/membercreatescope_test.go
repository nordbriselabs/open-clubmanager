package handlers

import (
	"context"
	"database/sql"
	"net/http"
	"path/filepath"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// newMemberBody is a member with core, contact and bank data.
func newMemberBody() map[string]any {
	return map[string]any{
		"number": 8, "firstName": "Ada", "lastName": "Lovelace",
		"email": "ada@example.org", "iban": "DE02120300000000202051",
	}
}

// memberCreateRouter serves the generated routes without ScopeGuard, so the
// handler's own scope check is what is tested.
func memberCreateRouter(t *testing.T) (*sql.DB, http.Handler) {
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
	return conn, router
}

// assertNothingCreated fails when a member, its parts, an op or an audit
// entry was written.
func assertNothingCreated(t *testing.T, conn *sql.DB) {
	t.Helper()
	for _, table := range []string{"members", "member_contacts", "member_bank_details", "sync_outbox", "audit_log"} {
		if n := countRows(t, conn, table); n != 0 {
			t.Errorf("%d rows in %s, want 0", n, table)
		}
	}
}

// A device that may not write members.core cannot create a member: 403 and
// nothing is written, no audit entry either.
func TestCreateMemberWithoutCoreWriteAccess(t *testing.T) {
	conn, h := memberCreateRouter(t)
	lockClub(t, conn)

	rec := doRaw(t, h, http.MethodPost, "/api/v2/members", newMemberBody())
	if rec.Code != http.StatusForbidden {
		t.Fatalf("create without permission = %d (%s), want 403", rec.Code, rec.Body.String())
	}
	if c := errorCode(t, rec.Body.String()); c != "READ_ONLY_AREA" {
		t.Errorf("error code = %q, want READ_ONLY_AREA", c)
	}
	assertNothingCreated(t, conn)
}

// If the permissions cannot be read, creating a member fails closed with 503.
func TestCreateMemberFailsClosedOnStatusError(t *testing.T) {
	conn, h := memberCreateRouter(t)
	if _, err := conn.Exec(`DROP TABLE sync_club`); err != nil {
		t.Fatal(err)
	}
	rec := doRaw(t, h, http.MethodPost, "/api/v2/members", newMemberBody())
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("create on status error = %d (%s), want 503", rec.Code, rec.Body.String())
	}
	if c := errorCode(t, rec.Body.String()); c != "COLLAB_STATUS_UNAVAILABLE" {
		t.Errorf("error code = %q, want COLLAB_STATUS_UNAVAILABLE", c)
	}
	assertNothingCreated(t, conn)
}

// In local mode (no club) every scope is writable and a member is created
// with all its parts, as before.
func TestCreateMemberLocalMode(t *testing.T) {
	conn, h := memberCreateRouter(t)
	var got openapi.Member
	if code := doJSON(t, h, http.MethodPost, "/api/v2/members", newMemberBody(), &got); code != http.StatusCreated {
		t.Fatalf("create in local mode = %d, want 201", code)
	}
	if got.Iban == nil || got.Email == nil {
		t.Errorf("member = %+v, want email and IBAN", got)
	}
	if n := countRows(t, conn, "audit_log"); n != 1 {
		t.Errorf("%d audit entries, want 1", n)
	}
}
