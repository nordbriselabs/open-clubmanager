package handlers

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// memberContactFields are the contact fields of the member API with test values.
var memberContactFields = map[string]string{
	"email": "grace@mail.example", "phone": "0431 1", "phoneMobile": "0170 1",
	"street": "Deich 1", "postalCode": "24103", "city": "Kiel", "state": "Schleswig-Holstein",
}

// memberAPIOf serves the member routes of api. guarded adds ScopeGuard, as main
// mounts the routes; without it a device that may write nothing still reaches
// the handlers.
func memberAPIOf(t *testing.T, api *API, guarded bool) *memberBankAPI {
	t.Helper()
	router := chi.NewRouter()
	if guarded {
		api.MountAPI(router, auth.MiddlewareAllowing(testJWTSecret, api.AllowAnonymous))
	} else {
		openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
			Middlewares: []openapi.MiddlewareFunc{auth.Middleware(testJWTSecret)}})
	}
	return &memberBankAPI{t: t, conn: activeConn(api), api: api, router: router}
}

// newRegistrar returns a device whose role, unlike all default roles, may
// change the core data of members but not read their contact data.
func newRegistrar(t *testing.T) *boardDevice {
	t.Helper()
	d := newBoardDevice(t)
	created := d.newClub("admin-password")
	signChange(t, created.Path, created.RecoveryKit, func(next *acl.ACL) {
		next.Roles["registrar"] = acl.Role{dbpkg.ScopeMembersCore: acl.ReadWrite}
		next.Devices[0].Role = "registrar"
	})
	d.sync()
	if c := d.api.Collab(); !c.CanWrite(context.Background(), dbpkg.ScopeMembersCore) || c.CanRead(context.Background(), dbpkg.ScopeMembersContact) {
		t.Fatal("the device needs write access to the core data of members and none to contact data")
	}
	return d
}

// withoutContact are the devices that may not read contact data. They still
// have some, for example from an earlier role.
var withoutContact = []struct {
	name string
	// writes says that the device may change the core data of members.
	writes bool
	device func(*testing.T) *boardDevice
}{
	{"role without contact data", false, func(t *testing.T) *boardDevice {
		_, d := newClubWith(t, acl.RoleCoach)
		return d
	}},
	{"role with core data only", true, newRegistrar},
	{"removed device", false, func(t *testing.T) *boardDevice {
		board, d := newClubWith(t, acl.RoleSecretary)
		if err := board.api.Collab().Revoke(context.Background(), d.deviceID()); err != nil {
			t.Fatal(err)
		}
		d.sync()
		st, err := d.api.Collab().Status(context.Background())
		if err != nil || st.Mode != club.StatusRevoked {
			t.Fatalf("the device does not know that it was removed: %+v, %v", st, err)
		}
		return d
	}},
	{"locked keys", false, func(t *testing.T) *boardDevice {
		d := newBoardDevice(t)
		d.newClub("admin-password")
		return d.restarted()
	}},
}

// contactFamily is a household of two members with a shared address on a
// device. The members have different addresses, as after a change received from
// another device: saving one must not align them.
type contactFamily struct {
	*memberBankAPI
	grace, ole string
}

func newContactFamily(t *testing.T, api *API, guarded bool) *contactFamily {
	t.Helper()
	ctx, b := context.Background(), memberAPIOf(t, api, guarded)
	add := func(number int, name, city string) string {
		t.Helper()
		text := func(field string) *string { v := memberContactFields[field]; return &v }
		email := strings.ToLower(name) + "@mail.example"
		m, err := api.store().CreateMember(ctx, store.MemberInput{Number: number, FirstName: name, LastName: "Hopper",
			Contact: store.MemberContact{Email: &email, Phone: text("phone"), PhoneMobile: text("phoneMobile"),
				Street: text("street"), PostalCode: text("postalCode"), City: &city, State: text("state")}})
		if err != nil {
			t.Fatal(err)
		}
		return m.ID
	}
	f := &contactFamily{memberBankAPI: b, grace: add(1, "Grace", "Kiel"), ole: add(2, "Ole", "Kiel")}
	if _, err := api.store().CreateHousehold(ctx, store.HouseholdInput{Name: "Familie Hopper", PayerID: &f.grace,
		ShareAddress: true, MemberIDs: []string{f.grace, f.ole}}); err != nil {
		t.Fatal(err)
	}
	b.exec(`UPDATE member_contacts SET city = 'Sylt' WHERE member_id = ?`, f.ole)
	b.clearOutbox()
	return f
}

// contactRows returns every contact row with all columns.
func (b *memberBankAPI) contactRows() []string {
	b.t.Helper()
	rows, err := b.conn.Query(`SELECT member_id, email, phone, phone_mobile, street, postal_code, city, state, updated_at, deleted_at
		FROM member_contacts ORDER BY member_id`)
	if err != nil {
		b.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		values, ptrs := make([]any, 10), make([]any, 10)
		for i := range values {
			ptrs[i] = &values[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			b.t.Fatal(err)
		}
		out = append(out, fmt.Sprint(values...))
	}
	if err := rows.Err(); err != nil {
		b.t.Fatal(err)
	}
	return out
}

// checkContact checks that an answered member has all contact fields, or none
// of them and the mark that they were left out.
func checkContact(t *testing.T, what string, member jsonObject, visible bool) {
	t.Helper()
	for field, want := range memberContactFields {
		got, ok := member[field]
		if visible && got != want {
			t.Errorf("%s: %s = %v, want %q", what, field, got, want)
		}
		if !visible && ok {
			t.Errorf("%s: %s = %v is visible", what, field, got)
		}
	}
	if hidden := member["contactDataHidden"] == true; hidden == visible {
		t.Errorf("%s: contactDataHidden = %v", what, member["contactDataHidden"])
	}
}

// search returns the names found and the total number of matches.
func (b *memberBankAPI) search(text string) (names []string, total any) {
	b.t.Helper()
	answer := b.must(openapi.ADMIN, http.MethodGet, "/api/v2/members?search="+text, nil)
	for _, item := range answer["items"].([]any) {
		names = append(names, item.(jsonObject)["firstName"].(string))
	}
	return names, answer["total"]
}

// A device without the right to contact data shows it to nobody, whatever the
// role of the account, and finds nobody by it (#718).
func TestMemberContactOnDeviceWithoutAccess(t *testing.T) {
	for _, state := range withoutContact {
		t.Run(state.name, func(t *testing.T) {
			f := newContactFamily(t, state.device(t).api, false)
			path := "/api/v2/members/" + f.grace
			for _, role := range allAppRoles {
				for _, item := range f.must(role, http.MethodGet, "/api/v2/members", nil)["items"].([]any) {
					checkContact(t, string(role)+" list", item.(jsonObject), false)
				}
				checkContact(t, string(role)+" single member", f.must(role, http.MethodGet, path, nil), false)
				checkContact(t, string(role)+" update", f.must(role, http.MethodPut, path, f.load(role, f.grace)), false)
			}
			if state.writes {
				checkContact(t, "create", f.must(openapi.ADMIN, http.MethodPost, "/api/v2/members",
					jsonObject{"number": 3, "firstName": "Ida", "lastName": "Hopper"}), false)
			}

			// "mail" is part of every address, "grace@" of one.
			for _, text := range []string{"mail", "grace@", "grace%40mail.example"} {
				if names, total := f.search(text); len(names) != 0 || total != 0.0 {
					t.Errorf("search for %s finds %v, total %v", text, names, total)
				}
			}
			if names, total := f.search("grace"); len(names) != 1 || total != 1.0 {
				t.Errorf("search by name finds %v, total %v", names, total)
			}
		})
	}
}

// Without collaboration, and on a device that may read contact data, every
// account sees it and finds members by it, as before.
func TestMemberContactVisible(t *testing.T) {
	for name, device := range map[string]func(*testing.T) *API{
		"local": func(t *testing.T) *API { return newMemberBankAPI(t, true).api },
		"club": func(t *testing.T) *API {
			d := newBoardDevice(t)
			d.newClub("admin-password")
			return d.api
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := memberAPIOf(t, device(t), true)
			body := jsonObject{"number": 1, "firstName": "Grace", "lastName": "Hopper"}
			for k, v := range memberContactFields {
				body[k] = v
			}
			created := b.must(openapi.SECRETARY, http.MethodPost, "/api/v2/members", body)
			checkContact(t, "create", created, true)
			path := "/api/v2/members/" + created["id"].(string)
			for _, role := range allAppRoles {
				checkContact(t, string(role)+" list", b.must(role, http.MethodGet, "/api/v2/members", nil)["items"].([]any)[0].(jsonObject), true)
				loaded := b.must(role, http.MethodGet, path, nil)
				checkContact(t, string(role)+" single member", loaded, true)
				if canEditData(role) {
					checkContact(t, string(role)+" update", b.must(role, http.MethodPut, path, expectLoaded(loaded)), true)
				}
			}
			if names, total := b.search("mail.example"); len(names) != 1 || total != 1.0 {
				t.Errorf("search by e-mail finds %v, total %v", names, total)
			}
		})
	}
}

// Without the right to contact data the token is the same whatever is stored,
// and a token with contact data is never confirmed (#718).
func TestVersionTokenTellsNothingAboutContactData(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	f := newContactFamily(t, d.api, false)
	full := f.version(openapi.ADMIN, f.grace)
	f.memberBankAPI = memberAPIOf(t, d.restarted().api, false) // locked
	hidden := f.version(openapi.ADMIN, f.grace)
	if hidden == full {
		t.Error("the tokens with and without contact data are the same")
	}
	member := f.load(openapi.ADMIN, f.grace)
	member["expectedVersionToken"] = full
	f.refused("token with contact data", openapi.ADMIN, f.grace, member, http.StatusConflict, "MEMBER_CHANGED")

	for _, query := range []string{
		`UPDATE member_contacts SET email = 'ada@mail.example' WHERE member_id = ?`,
		`UPDATE member_contacts SET phone = NULL, phone_mobile = '1', street = '1', postal_code = '1', city = '1', state = '1' WHERE member_id = ?`,
		`UPDATE member_contacts SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE member_id = ?`,
		`DELETE FROM member_contacts WHERE member_id = ?`,
	} {
		f.exec(query, f.grace)
		if got := f.version(openapi.ADMIN, f.grace); got != hidden {
			t.Errorf("%s: the token changed", query)
		}
	}
}

// A device that may change the core data of members but not see their contact
// data keeps it on a save, also that of the family with the shared address, and
// records nothing about it for the sync (#718).
func TestSaveWithoutContactRightKeepsContactData(t *testing.T) {
	for name, fill := range map[string]func(jsonObject){
		"missing": func(jsonObject) {},
		"null": func(m jsonObject) {
			for k := range memberContactFields {
				m[k] = nil
			}
		},
		"empty": func(m jsonObject) {
			for k := range memberContactFields {
				m[k] = "  "
			}
			m["email"] = nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newContactFamily(t, newRegistrar(t).api, true)
			before := f.contactRows()
			member := f.load(openapi.ADMIN, f.grace)
			fill(member)
			member["firstName"] = "Amazing"
			if saved := f.must(openapi.ADMIN, http.MethodPut, "/api/v2/members/"+f.grace, member); saved["firstName"] != "Amazing" {
				t.Errorf("name not saved: %v", saved)
			}
			if after := f.contactRows(); !reflect.DeepEqual(after, before) {
				t.Errorf("contact rows changed:\n%v\nwant\n%v", after, before)
			}
			if n := f.ops(dbpkg.ScopeMembersContact); n != 0 {
				t.Errorf("%d changes of contact data recorded, want 0", n)
			}
		})
	}
}

// Filled contact fields are refused without the right to them, with the same
// answer whether or not they are stored, for this member or another one. So an
// import cannot add a member again whose address is hidden (#718).
func TestFilledContactFieldsNeedReadRight(t *testing.T) {
	f := newContactFamily(t, newRegistrar(t).api, true)
	answers := map[string]bool{}
	check := func(what, method, path string, body jsonObject) {
		t.Helper()
		before := f.everything()
		rec := f.send(openapi.ADMIN, method, path, body)
		if rec.Code != http.StatusForbidden || errorCode(t, rec.Body.String()) != "READ_ONLY_AREA" {
			t.Errorf("%s: %d %s, want 403 READ_ONLY_AREA", what, rec.Code, rec.Body)
		}
		answers[rec.Body.String()] = true
		if after := f.everything(); !reflect.DeepEqual(after, before) {
			t.Errorf("%s: the refused save changed the data:\n%v\nwant\n%v", what, after, before)
		}
	}
	for field, stored := range memberContactFields {
		for _, value := range []string{stored, "other@mail.example"} {
			member := f.load(openapi.ADMIN, f.grace)
			member[field] = value
			check("update with "+field+" "+value, http.MethodPut, "/api/v2/members/"+f.grace, member)
			check("create with "+field+" "+value, http.MethodPost, "/api/v2/members",
				jsonObject{"number": 3, "firstName": "Ida", "lastName": "Hopper", field: value})
		}
	}
	if len(answers) != 1 {
		t.Errorf("the answers differ: %v", answers)
	}
}

// A member is loaded while the device keys are locked and saved after they
// were unlocked: the contact data the app never got stays (#718).
func TestUnlockBetweenLoadAndSaveKeepsContactData(t *testing.T) {
	d := newBoardDevice(t)
	d.newClub("admin-password")
	d = d.restarted()
	f := newContactFamily(t, d.api, true)
	before := f.contactRows()
	path := "/api/v2/members/" + f.grace
	member := f.load(openapi.ADMIN, f.grace)
	checkContact(t, "locked", member, false)

	d.login()
	filled := maps.Clone(member)
	filled["email"] = "ada@mail.example"
	f.refused("e-mail on a state without contact data", openapi.ADMIN, f.grace, filled, http.StatusConflict, "MEMBER_CHANGED")

	member["firstName"] = "Amazing"
	saved := f.must(openapi.ADMIN, http.MethodPut, path, member)
	checkContact(t, "save after unlocking", saved, true)
	if saved["firstName"] != "Amazing" {
		t.Errorf("name not saved: %v", saved)
	}
	if after := f.contactRows(); !reflect.DeepEqual(after, before) {
		t.Errorf("contact rows changed:\n%v\nwant\n%v", after, before)
	}
	if n := f.ops(dbpkg.ScopeMembersContact); n != 0 {
		t.Errorf("%d changes of contact data recorded, want 0", n)
	}
}

// With the right to contact data a missing field stays as stored and null
// clears it. Without any address field the family keeps its addresses too.
func TestMissingContactFieldsStay(t *testing.T) {
	f := newContactFamily(t, newMemberBankAPI(t, true).api, true)
	path := "/api/v2/members/" + f.grace
	save := func(change jsonObject) jsonObject {
		t.Helper()
		member := f.load(openapi.SECRETARY, f.grace)
		for k := range memberContactFields {
			delete(member, k)
		}
		maps.Copy(member, change)
		return f.must(openapi.SECRETARY, http.MethodPut, path, member)
	}
	oleCity := func() any { return f.load(openapi.SECRETARY, f.ole)["city"] }

	before := f.contactRows()
	checkContact(t, "without contact fields", save(jsonObject{"comment": "x"}), true)
	if after := f.contactRows(); !reflect.DeepEqual(after, before) {
		t.Errorf("contact rows changed:\n%v\nwant\n%v", after, before)
	}

	want := maps.Clone(memberContactFields)
	checkOnly := func(what string, change jsonObject) {
		t.Helper()
		got := save(change)
		for field, value := range want {
			if s, _ := got[field].(string); s != value {
				t.Errorf("%s: %s = %q, want %q", what, field, s, value)
			}
		}
	}
	want["phone"] = "0431 2"
	checkOnly("new phone", jsonObject{"phone": "0431 2"})
	want["email"] = ""
	checkOnly("no e-mail", jsonObject{"email": nil})
	if got := oleCity(); got != "Sylt" {
		t.Errorf("city of the family = %v after saves without an address, want Sylt", got)
	}
	want["city"] = "Plön"
	checkOnly("new city", jsonObject{"city": "Plön"})
	if got := oleCity(); got != "Plön" {
		t.Errorf("city of the family = %v after a new address, want Plön", got)
	}

	cleared := jsonObject{}
	for k := range memberContactFields {
		cleared[k], want[k] = nil, ""
	}
	checkOnly("all cleared", cleared)
	raw, _ := json.Marshal(f.contactRows())
	if n := countRows(t, f.conn, "member_contacts WHERE deleted_at IS NULL AND member_id = '"+f.grace+"'"); n != 0 {
		t.Errorf("cleared contact data is still stored: %s", raw)
	}
}
