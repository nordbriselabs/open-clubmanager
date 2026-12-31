package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db/dbtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// memberBankFields are the bank fields of the member API with test values.
var memberBankFields = map[string]string{
	"accountHolder": "Grace Hopper", "iban": "DE02120300000000202051", "bic": "GENODEF1XXX",
	"bankName": "Förde Sparkasse", "sepaMandateDate": "2024-05-01T00:00:00Z",
}

const changedIBAN = "DE89370400440532013000"

// allAppRoles are the roles of the app, and one a newer version could add.
var allAppRoles = []openapi.AppRole{openapi.ADMIN, openapi.TREASURER, openapi.SECRETARY, openapi.TRAINER,
	openapi.READONLY, openapi.AppRole("GUEST")}

func mayUseBank(role openapi.AppRole) bool { return role == openapi.ADMIN || role == openapi.TREASURER }

type jsonObject = map[string]any

// memberBankAPI serves the member routes to logins of any role. guarded adds
// ScopeGuard, as main mounts the routes; without it a locked club still
// reaches the handlers.
type memberBankAPI struct {
	t      *testing.T
	conn   *sql.DB
	api    *API
	router http.Handler
}

func newMemberBankAPI(t *testing.T, guarded bool) *memberBankAPI {
	t.Helper()
	conn, err := dbtest.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))
	api := New(&config.Config{JWTSecret: testJWTSecret}, conn)
	router := chi.NewRouter()
	if guarded {
		api.MountAPI(router, auth.MiddlewareAllowing(testJWTSecret, api.AllowAnonymous))
	} else {
		openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
			Middlewares: []openapi.MiddlewareFunc{auth.Middleware(testJWTSecret)}})
	}
	return &memberBankAPI{t: t, conn: conn, api: api, router: router}
}

func (b *memberBankAPI) send(role openapi.AppRole, method, path string, body any) *httptest.ResponseRecorder {
	b.t.Helper()
	data := ""
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			b.t.Fatal(err)
		}
		data = string(raw)
	}
	token, err := auth.NewToken("user@example.org", role, testJWTSecret)
	if err != nil {
		b.t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(data))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	b.router.ServeHTTP(rec, req)
	return rec
}

// must sends a request that has to succeed and returns the answered object.
func (b *memberBankAPI) must(role openapi.AppRole, method, path string, body any) jsonObject {
	b.t.Helper()
	rec := b.send(role, method, path, body)
	if rec.Code >= 300 {
		b.t.Fatalf("%s %s %s: %d %s", role, method, path, rec.Code, rec.Body)
	}
	var out jsonObject
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		b.t.Fatal(err)
	}
	return out
}

// member creates a member with all bank fields and a mandate reference and
// returns its path.
func (b *memberBankAPI) member(number int, firstName string) (id, path string) {
	b.t.Helper()
	body := jsonObject{"number": number, "firstName": firstName, "lastName": "Hopper", "email": strings.ToLower(firstName) + "@example.org"}
	for k, v := range memberBankFields {
		body[k] = v
	}
	id = b.must(openapi.ADMIN, http.MethodPost, "/api/v2/members", body)["id"].(string)
	ref := "NW-" + firstName
	if err := b.api.store().SetMandateReference(context.Background(), id, &ref); err != nil {
		b.t.Fatal(err)
	}
	return id, "/api/v2/members/" + id
}

// bankRows returns every bank and mandate row with all columns.
func (b *memberBankAPI) bankRows() []string {
	b.t.Helper()
	var out []string
	for _, query := range []string{
		`SELECT member_id || '|' || COALESCE(account_holder,'-') || '|' || COALESCE(iban,'-') || '|' || COALESCE(bic,'-') || '|' ||
		   COALESCE(bank_name,'-') || '|' || COALESCE(sepa_mandate_date,'-') || '|' || COALESCE(deleted_at,'live')
		   FROM member_bank_details ORDER BY member_id`,
		`SELECT member_id || '|' || COALESCE(mandate_reference,'-') || '|' || COALESCE(deleted_at,'live') FROM member_sepa_mandates ORDER BY member_id`,
	} {
		rows, err := b.conn.Query(query)
		if err != nil {
			b.t.Fatal(err)
		}
		for rows.Next() {
			var line string
			if err := rows.Scan(&line); err != nil {
				b.t.Fatal(err)
			}
			out = append(out, line)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			b.t.Fatal(err)
		}
	}
	return out
}

func (b *memberBankAPI) clearOutbox() {
	b.t.Helper()
	if _, err := b.conn.Exec(`DELETE FROM sync_outbox`); err != nil {
		b.t.Fatal(err)
	}
}

// ops counts the recorded changes for the sync, in all scopes or in one.
func (b *memberBankAPI) ops(scope dbpkg.Scope) int {
	b.t.Helper()
	var n int
	if err := b.conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox WHERE ? IN ('', scope)`, string(scope)).Scan(&n); err != nil {
		b.t.Fatal(err)
	}
	return n
}

// checkBank checks that an answered member has all bank fields, or none of
// them and the mark that they were left out.
func checkBank(t *testing.T, what string, member jsonObject, visible bool) {
	t.Helper()
	for field, want := range memberBankFields {
		got, ok := member[field]
		if visible && got != want {
			t.Errorf("%s: %s = %v, want %q", what, field, got, want)
		}
		if !visible && ok {
			t.Errorf("%s: %s = %v is visible", what, field, got)
		}
	}
	if hidden := member["bankDataHidden"] == true; hidden == visible {
		t.Errorf("%s: bankDataHidden = %v", what, member["bankDataHidden"])
	}
}

// Every answer with a member carries bank data only for administrators and
// treasurers (#643).
func TestMemberBankDataByRole(t *testing.T) {
	for _, role := range allAppRoles {
		t.Run(string(role), func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			id, path := b.member(1, "Grace")
			visible := mayUseBank(role)

			for _, list := range []string{"/api/v2/members", "/api/v2/members?search=grace"} {
				items := b.must(role, http.MethodGet, list, nil)["items"].([]any)
				if len(items) != 1 {
					t.Fatalf("%s: %d items, want 1", list, len(items))
				}
				checkBank(t, list, items[0].(jsonObject), visible)
			}
			checkBank(t, "single member", b.must(role, http.MethodGet, path, nil), visible)

			if !canEditData(role) {
				return
			}
			body := jsonObject{"number": 1, "firstName": "Amazing", "lastName": "Hopper", "email": "grace@example.org",
				"expectedVersionToken": b.version(role, id)}
			checkBank(t, "update", b.must(role, http.MethodPut, path, body), visible)

			create := jsonObject{"number": 2, "firstName": "Ada", "lastName": "Lovelace", "email": "ada@example.org"}
			if visible {
				for k, v := range memberBankFields {
					create[k] = v
				}
			}
			created := b.must(role, http.MethodPost, "/api/v2/members", create)
			checkBank(t, "create", created, visible)
			if created["id"] == id {
				t.Error("create answered with the old member")
			}
		})
	}
}

// A device that may not read bank data shows it to nobody, whatever the role
// of the login, and saving without the bank fields keeps working.
func TestMemberBankDataOnDeviceWithoutAccess(t *testing.T) {
	b := newMemberBankAPI(t, false)
	_, path := b.member(1, "Grace")
	before := b.bankRows()
	lockClub(t, b.conn)

	for _, role := range allAppRoles {
		for _, list := range []string{"/api/v2/members", "/api/v2/members?search=grace"} {
			checkBank(t, string(role)+" "+list, b.must(role, http.MethodGet, list, nil)["items"].([]any)[0].(jsonObject), false)
		}
		shown := b.must(role, http.MethodGet, path, nil)
		checkBank(t, string(role)+" single member", shown, false)
		checkBank(t, string(role)+" update", b.must(role, http.MethodPut, path, expectLoaded(shown)), false)
	}

	// Sending the stored value back does not confirm it.
	for _, iban := range []string{memberBankFields["iban"], changedIBAN} {
		body := expectLoaded(b.must(openapi.ADMIN, http.MethodGet, path, nil))
		body["iban"] = iban
		rec := b.send(openapi.ADMIN, http.MethodPut, path, body)
		if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "READ_ONLY_AREA" {
			t.Errorf("IBAN %s on a device without access: %d %s, want 403 READ_ONLY_AREA", iban, rec.Code, rec.Body)
		}
	}
	if after := b.bankRows(); !reflect.DeepEqual(after, before) {
		t.Errorf("bank rows changed:\n%v\nwant\n%v", after, before)
	}
	if n := b.ops(""); n != 0 {
		t.Errorf("%d changes recorded, want 0", n)
	}
}

// A secretary loads a member, changes the name and saves: the bank details
// and the mandate reference stay, also those of the family that shares them,
// and nothing about them goes into the sync (#643). It holds whether the bank
// fields are missing, null or empty.
func TestSecretarySaveKeepsBankData(t *testing.T) {
	for name, fill := range map[string]func(member jsonObject){
		"missing": func(jsonObject) {},
		"null": func(m jsonObject) {
			for k := range memberBankFields {
				m[k] = nil
			}
		},
		"empty": func(m jsonObject) {
			for k := range memberBankFields {
				m[k] = "  "
			}
			m["sepaMandateDate"] = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			ctx := context.Background()
			parent, path := b.member(1, "Grace")
			child, childPath := b.member(2, "Ole")
			if _, err := b.api.store().CreateHousehold(ctx, store.HouseholdInput{Name: "Familie Hopper", PayerID: &parent,
				ShareAddress: true, ShareBank: true, MemberIDs: []string{parent, child}}); err != nil {
				t.Fatal(err)
			}
			// The child's details differ, as after a change received from
			// another device: saving the parent must not align them.
			if _, err := b.conn.Exec(`UPDATE member_bank_details SET iban = ? WHERE member_id = ?`, changedIBAN, child); err != nil {
				t.Fatal(err)
			}
			before := b.bankRows()
			b.clearOutbox()

			member := expectLoaded(b.must(openapi.SECRETARY, http.MethodGet, path, nil))
			for k := range memberBankFields {
				delete(member, k)
			}
			fill(member)
			member["firstName"], member["city"] = "Amazing Grace", "Kiel"
			saved := b.must(openapi.SECRETARY, http.MethodPut, path, member)
			if saved["firstName"] != "Amazing Grace" {
				t.Errorf("name not saved: %v", saved)
			}
			if after := b.bankRows(); !reflect.DeepEqual(after, before) {
				t.Errorf("bank rows changed:\n%v\nwant\n%v", after, before)
			}
			if n := b.ops(dbpkg.ScopeMembersBank); n != 0 {
				t.Errorf("%d changes of bank data recorded, want 0", n)
			}
			// The shared address still reaches the family.
			if got := b.must(openapi.SECRETARY, http.MethodGet, childPath, nil); got["city"] != "Kiel" {
				t.Errorf("shared address = %v, want Kiel", got["city"])
			}
		})
	}
}

// An account without the right to bank data becomes treasurer while the
// member dialog is open. The fields it never got are missing in the save and
// stay as stored; a single field sent along changes only itself.
func TestMissingBankFieldsStayAfterRoleChange(t *testing.T) {
	b := newMemberBankAPI(t, true)
	id, path := b.member(1, "Grace")
	before := b.bankRows()
	b.clearOutbox()

	member := expectLoaded(b.must(openapi.SECRETARY, http.MethodGet, path, nil))
	for k := range memberBankFields {
		delete(member, k)
	}
	member["firstName"] = "Amazing Grace"
	checkBank(t, "save after the change of role", b.must(openapi.TREASURER, http.MethodPut, path, member), true)
	if after := b.bankRows(); !reflect.DeepEqual(after, before) {
		t.Errorf("bank rows changed:\n%v\nwant\n%v", after, before)
	}
	if n := b.ops(dbpkg.ScopeMembersBank); n != 0 {
		t.Errorf("%d changes of bank data recorded, want 0", n)
	}

	member["iban"], member["expectedVersionToken"] = changedIBAN, b.version(openapi.TREASURER, id)
	saved := b.must(openapi.TREASURER, http.MethodPut, path, member)
	for field, want := range memberBankFields {
		if field == "iban" {
			want = changedIBAN
		}
		if saved[field] != want {
			t.Errorf("%s = %v, want %q", field, saved[field], want)
		}
	}
}

// Administrators and treasurers change single bank fields and clear them on
// purpose, by sending them empty.
func TestBankRolesChangeAndClearBankData(t *testing.T) {
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.TREASURER} {
		t.Run(string(role), func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			id, path := b.member(1, "Grace")

			member := expectLoaded(b.must(role, http.MethodGet, path, nil))
			member["iban"], member["bic"] = changedIBAN, ""
			got := b.must(role, http.MethodPut, path, member)
			if got["iban"] != changedIBAN || got["bic"] != nil || got["accountHolder"] != memberBankFields["accountHolder"] {
				t.Errorf("after the change: %v", got)
			}

			for k := range memberBankFields {
				member[k] = nil
			}
			member["expectedVersionToken"] = got["versionToken"]
			got = b.must(role, http.MethodPut, path, member)
			for k := range memberBankFields {
				if got[k] != nil {
					t.Errorf("%s = %v after clearing", k, got[k])
				}
			}
			var live int
			if err := b.conn.QueryRow(`SELECT COUNT(*) FROM member_bank_details WHERE member_id = ? AND deleted_at IS NULL`, id).Scan(&live); err != nil {
				t.Fatal(err)
			}
			if live != 0 {
				t.Error("cleared bank details are still stored")
			}

			// Values cleared before do not come back with a single field.
			delete(member, "accountHolder")
			delete(member, "bic")
			member["iban"], member["expectedVersionToken"] = changedIBAN, got["versionToken"]
			got = b.must(role, http.MethodPut, path, member)
			if got["iban"] != changedIBAN || got["accountHolder"] != nil || got["bic"] != nil {
				t.Errorf("after entering an IBAN again: %v", got)
			}
		})
	}
}

// The mandate reference is bank data as well: other roles can neither change
// nor remove it, and a refused request does not tell whether another member
// has the reference (#643).
func TestMandateReferenceNeedsBankRole(t *testing.T) {
	for _, role := range allAppRoles {
		t.Run(string(role), func(t *testing.T) {
			b := newMemberBankAPI(t, true)
			b.router.(chi.Router).With(auth.Middleware(testJWTSecret)).Put("/api/v2/members/{id}/sepa-mandate",
				func(w http.ResponseWriter, r *http.Request) { b.api.SetSEPAMandate(w, r) })
			_, path := b.member(1, "Grace")
			b.member(2, "Ole")
			path += "/sepa-mandate"
			before, audits := b.bankRows(), countRows(t, b.conn, "audit_log")
			b.clearOutbox()

			for _, c := range []struct {
				what string
				ref  any
				want int // for the roles that may use bank data
			}{
				{"taken", "NW-Ole", http.StatusConflict},
				{"malformed", "NW 1", http.StatusBadRequest},
				{"new", "NW-New", http.StatusOK},
				{"removed", nil, http.StatusOK},
			} {
				rec := b.send(role, http.MethodPut, path, jsonObject{"mandateReference": c.ref})
				if mayUseBank(role) {
					if rec.Code != c.want {
						t.Errorf("%s: %d %s, want %d", c.what, rec.Code, rec.Body, c.want)
					}
				} else if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "FORBIDDEN" {
					t.Errorf("%s: %d %s, want 403 FORBIDDEN", c.what, rec.Code, rec.Body)
				}
			}
			if mayUseBank(role) {
				return
			}
			if after := b.bankRows(); !reflect.DeepEqual(after, before) {
				t.Errorf("bank rows changed:\n%v\nwant\n%v", after, before)
			}
			if n, a := b.ops(""), countRows(t, b.conn, "audit_log"); n != 0 || a != audits {
				t.Errorf("%d changes recorded and %d audit entries, want 0 and %d", n, a, audits)
			}
		})
	}
}

// Filled bank fields from an account without the right to them are refused
// with 403, whether or not they match the stored values, and nothing is saved.
func TestFilledBankFieldsNeedBankRole(t *testing.T) {
	b := newMemberBankAPI(t, true)
	id, path := b.member(1, "Grace")
	token := b.version(openapi.SECRETARY, id)
	before := b.bankRows()
	b.clearOutbox()
	members, audits := countRows(t, b.conn, "members"), countRows(t, b.conn, "audit_log")

	check := func(what string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "BANK_DATA_FORBIDDEN" {
			t.Errorf("%s: %d %s, want 403 BANK_DATA_FORBIDDEN", what, rec.Code, rec.Body)
		}
	}
	for field, value := range memberBankFields {
		body := jsonObject{"number": 1, "firstName": "Amazing Grace", "lastName": "Hopper", "email": "grace@example.org",
			"expectedVersionToken": token, field: value}
		check("update with stored "+field, b.send(openapi.SECRETARY, http.MethodPut, path, body))
		body["number"], body["email"] = 2, "new@example.org"
		check("create with "+field, b.send(openapi.SECRETARY, http.MethodPost, "/api/v2/members", body))
	}
	for _, value := range []string{changedIBAN, "DE00"} {
		// The JSON decoder ignores the case of the names, so does the check.
		body := jsonObject{"number": 1, "firstName": "Amazing Grace", "lastName": "Hopper", "email": "grace@example.org",
			"expectedVersionToken": token, "IBAN": value}
		check("update with IBAN "+value, b.send(openapi.SECRETARY, http.MethodPut, path, body))
	}

	if after := b.bankRows(); !reflect.DeepEqual(after, before) {
		t.Errorf("bank rows changed:\n%v\nwant\n%v", after, before)
	}
	if n := b.ops(""); n != 0 {
		t.Errorf("%d changes recorded, want 0", n)
	}
	if got := b.must(openapi.ADMIN, http.MethodGet, path, nil); got["firstName"] != "Grace" {
		t.Errorf("name = %v after refused saves, want Grace", got["firstName"])
	}
	if m, a := countRows(t, b.conn, "members"), countRows(t, b.conn, "audit_log"); m != members || a != audits {
		t.Errorf("%d members and %d audit entries, want %d and %d", m, a, members, audits)
	}
}
