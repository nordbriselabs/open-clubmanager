package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// camtImportSetup returns a database and a function that imports the example
// statement of testdata/ as a treasurer, returning status and body. With
// guarded the request goes through the routes as main mounts them, ScopeGuard
// included; without, it reaches the handler directly.
func camtImportSetup(t *testing.T, guarded bool) (*sql.DB, func() (int, string)) {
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
	if guarded {
		api.MountAPI(router, auth.MiddlewareAllowing(secret, api.AllowAnonymous))
	} else {
		router.Post("/api/v2/finance/transactions/import/camt053", func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(secret)(http.HandlerFunc(api.ImportFinanceTransactionsCamt053)).ServeHTTP(w,
				r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		})
	}

	xml, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "camt053-reconciliation.xml"))
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"xml": string(xml)})
	if err != nil {
		t.Fatal(err)
	}
	return conn, func() (int, string) {
		t.Helper()
		token, err := auth.NewToken("kasse@example.org", openapi.TREASURER, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/api/v2/finance/transactions/import/camt053", strings.NewReader(string(body)))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec.Code, rec.Body.String()
	}
}

func countRows(t *testing.T, conn *sql.DB, table string) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM ` + table).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// errorCode returns the code of an ErrorResponse body, or "".
func errorCode(t *testing.T, body string) string {
	t.Helper()
	var res openapi.ErrorResponse
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatalf("error body %q: %v", body, err)
	}
	if res.Code == nil {
		return ""
	}
	return *res.Code
}

// If the collaboration status cannot be determined, the import stops with
// 503 before the first entry instead of storing it without its bank data:
// in the app, where ScopeGuard checks the finance scope first, and in the
// handler itself.
func TestCamt053ImportAbortsOnStatusError(t *testing.T) {
	for _, guarded := range []bool{true, false} {
		conn, importStatement := camtImportSetup(t, guarded)
		// Make Status() fail with an error other than "no club".
		if _, err := conn.Exec(`DROP TABLE sync_club`); err != nil {
			t.Fatal(err)
		}
		code, body := importStatement()
		if code != http.StatusServiceUnavailable {
			t.Fatalf("guarded=%v: import on status error = %d (%s), want 503", guarded, code, body)
		}
		if c := errorCode(t, body); c != "COLLAB_STATUS_UNAVAILABLE" {
			t.Errorf("guarded=%v: error code = %q, want COLLAB_STATUS_UNAVAILABLE", guarded, c)
		}
		if n := countRows(t, conn, "finance_transactions"); n != 0 {
			t.Errorf("guarded=%v: %d transactions imported on status error, want 0", guarded, n)
		}
		if n := countRows(t, conn, "finance_transaction_bank"); n != 0 {
			t.Errorf("guarded=%v: %d bank rows imported on status error, want 0", guarded, n)
		}
	}
}

// Without write permission for finance the guarded import is still refused
// as a read-only area (403), not as an unknown status.
func TestCamt053ImportReadOnlyAreaWhenLocked(t *testing.T) {
	conn, importStatement := camtImportSetup(t, true)
	// A club whose device keys are not unlocked: the status is readable and
	// grants no scope.
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		VALUES (1, 'club', 'Testverein', 'pub', 'age', x'00', x'00', 'member')`); err != nil {
		t.Fatal(err)
	}
	code, body := importStatement()
	if code != http.StatusForbidden {
		t.Fatalf("import without finance permission = %d (%s), want 403", code, body)
	}
	if c := errorCode(t, body); c != "READ_ONLY_AREA" {
		t.Errorf("error code = %q, want READ_ONLY_AREA", c)
	}
	if n := countRows(t, conn, "finance_transactions"); n != 0 {
		t.Errorf("%d transactions stored without finance permission, want 0", n)
	}
}

// Without permission for the bank data the import goes on as before and
// stores the entries without payer, IBAN and references.
func TestCamt053ImportWithoutBankPermission(t *testing.T) {
	conn, importStatement := camtImportSetup(t, false)
	// A club whose device keys are not unlocked: the status is readable and
	// grants no scope, members.bank included.
	if _, err := conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
		VALUES (1, 'club', 'Testverein', 'pub', 'age', x'00', x'00', 'member')`); err != nil {
		t.Fatal(err)
	}
	code, body := importStatement()
	if code != http.StatusOK {
		t.Fatalf("import without bank permission = %d (%s), want 200", code, body)
	}
	var res openapi.Camt053ImportResponse
	if err := json.Unmarshal([]byte(body), &res); err != nil {
		t.Fatal(err)
	}
	if res.ImportedCount != 8 || res.MatchedMemberCount != 0 {
		t.Errorf("import result %+v, want 8 imported, 0 matched", res)
	}
	if n := countRows(t, conn, "finance_transactions"); n != 8 {
		t.Errorf("%d transactions stored, want 8", n)
	}
	if n := countRows(t, conn, "finance_transaction_bank"); n != 0 {
		t.Errorf("%d bank rows stored without permission, want 0", n)
	}
}
