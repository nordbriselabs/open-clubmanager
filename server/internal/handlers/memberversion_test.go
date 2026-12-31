package handlers

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// expectLoaded makes an update out of a loaded member: it applies to the state
// that was loaded. Returns member.
func expectLoaded(member jsonObject) jsonObject {
	member["expectedVersionToken"] = member["versionToken"]
	return member
}

// memberToken loads the version token of the member at path.
func memberToken(t *testing.T, h http.Handler, path string) string {
	t.Helper()
	var m openapi.Member
	if code := doJSON(t, h, http.MethodGet, path, nil, &m); code != http.StatusOK || m.VersionToken == nil {
		t.Fatalf("load %s: %d, token %v", path, code, m.VersionToken)
	}
	return *m.VersionToken
}

func (b *memberBankAPI) exec(query string, args ...any) {
	b.t.Helper()
	if _, err := b.conn.Exec(query, args...); err != nil {
		b.t.Fatal(err)
	}
}

func (b *memberBankAPI) load(role openapi.AppRole, id string) jsonObject {
	b.t.Helper()
	return expectLoaded(b.must(role, http.MethodGet, "/api/v2/members/"+id, nil))
}

func (b *memberBankAPI) version(role openapi.AppRole, id string) string {
	b.t.Helper()
	token, _ := b.load(role, id)["versionToken"].(string)
	if token == "" {
		b.t.Fatalf("%s gets no version token", role)
	}
	return token
}

// everything returns all rows a save of a member or household can write, the
// record for the sync and the history included.
func (b *memberBankAPI) everything() []string {
	b.t.Helper()
	var out []string
	for _, table := range []string{"members", "member_contacts", "member_bank_details", "member_roles", "member_groups",
		"member_sections", "households", "household_members", "sync_outbox", "sync_field_clock", "sync_device", "audit_log"} {
		rows, err := b.conn.Query(`SELECT * FROM ` + table + ` ORDER BY 1, 2, 3`)
		if err != nil {
			b.t.Fatal(err)
		}
		cols, err := rows.Columns()
		if err != nil {
			b.t.Fatal(err)
		}
		for rows.Next() {
			values, ptrs := make([]any, len(cols)), make([]any, len(cols))
			for i := range values {
				ptrs[i] = &values[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				b.t.Fatal(err)
			}
			out = append(out, table+fmt.Sprint(values))
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			b.t.Fatal(err)
		}
	}
	return out
}

// refused checks that a save is answered with status and code and that it
// left everything as it was.
func (b *memberBankAPI) refused(what string, role openapi.AppRole, id string, body jsonObject, status int, code string) {
	b.t.Helper()
	before := b.everything()
	rec := b.send(role, http.MethodPut, "/api/v2/members/"+id, body)
	if rec.Code != status || errorCode(b.t, rec.Body.String()) != code {
		b.t.Errorf("%s: %d %s, want %d %s", what, rec.Code, rec.Body, status, code)
	}
	if after := b.everything(); !reflect.DeepEqual(after, before) {
		b.t.Errorf("%s: the refused save changed the data:\n%v\nwant\n%v", what, after, before)
	}
}

// The treasurer enters a new account for one member of a household, then
// changes only the comment of another one that was loaded before. That must
// not bring back the old account of the whole household (#648).
func TestStaleSaveKeepsNewerSharedBankData(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), true)
	const role = openapi.TREASURER
	stale := f.load(role, f.ole)

	f.saveMember(role, f.payer, func(m jsonObject) {
		m["iban"], m["confirmedIbanMemberIds"] = familyIBANs[4], []string{f.ole, f.ida}
	})
	banks := f.banks()

	stale["comment"] = "pays in cash"
	f.refused("stale save", role, f.ole, stale, http.StatusConflict, "MEMBER_CHANGED")
	if after := f.banks(); !reflect.DeepEqual(after, banks) {
		t.Errorf("bank details:\n%v\nwant\n%v", after, banks)
	}

	f.saveMember(role, f.ole, func(m jsonObject) { m["comment"] = "pays in cash" })
	for _, id := range []string{f.payer, f.ole, f.ida} {
		if got := f.load(role, id)["iban"]; got != familyIBANs[4] {
			t.Errorf("IBAN after the save of the current state = %v, want %s", got, familyIBANs[4])
		}
	}
}

// The same with the address, which a save always gives to the household (#648).
func TestStaleSaveKeepsNewerSharedAddress(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), false)
	f.exec(`UPDATE households SET share_address = 1 WHERE id = ?`, f.id)
	const role = openapi.SECRETARY
	f.saveMember(role, f.payer, func(m jsonObject) { m["street"], m["city"] = "Altweg 1", "Kiel" })
	stale := f.load(role, f.ole)

	f.saveMember(role, f.payer, func(m jsonObject) { m["street"], m["city"] = "Neuweg 2", "Eckernförde" })
	stale["comment"] = "new address"
	f.refused("stale save", role, f.ole, stale, http.StatusConflict, "MEMBER_CHANGED")
	for _, id := range []string{f.payer, f.ole, f.ida} {
		if m := f.load(role, id); m["street"] != "Neuweg 2" || m["city"] != "Eckernförde" {
			t.Errorf("address = %v, %v", m["street"], m["city"])
		}
	}
}

// A save without a token cannot say which state it applies to.
func TestMemberSaveNeedsVersionToken(t *testing.T) {
	b := newMemberBankAPI(t, true)
	id, _ := b.member(1, "Grace")
	member := b.load(openapi.ADMIN, id)
	member["firstName"] = "Amazing"
	for what, token := range map[string]any{"empty": "", "null": nil} {
		member["expectedVersionToken"] = token
		b.refused(what, openapi.ADMIN, id, member, http.StatusBadRequest, "VERSION_TOKEN_REQUIRED")
	}
	delete(member, "expectedVersionToken")
	b.refused("missing", openapi.ADMIN, id, member, http.StatusBadRequest, "VERSION_TOKEN_REQUIRED")
	member["expectedVersionToken"] = "made up"
	b.refused("made up", openapi.ADMIN, id, member, http.StatusConflict, "MEMBER_CHANGED")
	other, _ := b.member(2, "Ole")
	member["expectedVersionToken"] = b.version(openapi.ADMIN, other)
	b.refused("of another member", openapi.ADMIN, id, member, http.StatusConflict, "MEMBER_CHANGED")
}

// Every answer with a member has the same token for the same state, and it
// changes with every field that can be seen.
func TestVersionTokenFollowsVisibleFields(t *testing.T) {
	b := newMemberBankAPI(t, true)
	const role = openapi.ADMIN
	entity := map[string]string{}
	for _, kind := range []string{"roles", "groups", "sections"} {
		entity[kind] = b.must(role, http.MethodPost, "/api/v2/"+kind, jsonObject{"name": "Test"})["id"].(string)
	}
	created := b.must(role, http.MethodPost, "/api/v2/members", jsonObject{"number": 1, "firstName": "Grace", "lastName": "Hopper", "email": "grace@example.org"})
	id := created["id"].(string)
	last := b.version(role, id)
	if created["versionToken"] != last {
		t.Errorf("create answered token %v, loading %s", created["versionToken"], last)
	}
	seen := map[string]bool{last: true}

	for _, change := range []struct {
		field string
		value any
	}{
		{"number", 2}, {"firstName", "Ada"}, {"lastName", "Lovelace"}, {"birthday", "1990-05-17T00:00:00Z"}, {"gender", "female"},
		{"entryDate", "2020-01-01T00:00:00Z"}, {"exitDate", "2098-01-01T00:00:00Z"}, {"comment", "x"},
		{"email", "ada@example.org"}, {"phone", "1"}, {"phoneMobile", "1"}, {"street", "1"}, {"postalCode", "1"}, {"city", "1"}, {"state", "1"},
		{"accountHolder", "Grace"}, {"iban", changedIBAN}, {"bic", "GENODEF1XXX"}, {"bankName", "x"}, {"sepaMandateDate", "2024-05-01T00:00:00Z"},
		{"roleIds", []string{entity["roles"]}}, {"groupIds", []string{entity["groups"]}}, {"sectionIds", []string{entity["sections"]}},
	} {
		member := b.load(role, id)
		delete(member, "roles")
		delete(member, "groups")
		delete(member, "sections")
		member[change.field] = change.value
		saved := b.must(role, http.MethodPut, "/api/v2/members/"+id, member)["versionToken"]
		now := b.version(role, id)
		if saved != now {
			t.Errorf("%s: save answered token %v, loading %s", change.field, saved, now)
		}
		if seen[now] {
			t.Errorf("%s: the token did not change", change.field)
		}
		seen[now] = true
		for _, item := range b.must(role, http.MethodGet, "/api/v2/members", nil)["items"].([]any) {
			if got := item.(jsonObject)["versionToken"]; got != now {
				t.Errorf("%s: the list has token %v, loading %s", change.field, got, now)
			}
		}
	}
}

// Without the right to bank data the token is the same whatever is stored, and
// a token cannot be used to try out an IBAN (#648).
func TestVersionTokenTellsNothingAboutBankData(t *testing.T) {
	b := newMemberBankAPI(t, true)
	id, path := b.member(1, "Grace")
	const secretary, admin = openapi.SECRETARY, openapi.ADMIN
	hidden, full := b.version(secretary, id), b.version(admin, id)
	if hidden == full {
		t.Error("the tokens with and without bank data are the same")
	}
	stored := b.bankRows()
	for _, query := range []string{
		`UPDATE member_bank_details SET iban = '` + changedIBAN + `'`,
		`UPDATE member_bank_details SET account_holder = NULL, sepa_mandate_date = 'unreadable'`,
		`UPDATE member_bank_details SET deleted_at = '2026-01-01T00:00:00.000Z'`,
		`DELETE FROM member_bank_details`,
	} {
		b.exec(query)
		if got := b.version(secretary, id); got != hidden {
			t.Errorf("%s: the token without the right to bank data changed", query)
		}
		if got := b.version(admin, id); got == full {
			t.Errorf("%s: the token with the right to bank data did not change", query)
		}
	}

	// Whether a token with bank data fits the stored data is not answered to a
	// login without the right to them.
	b = newMemberBankAPI(t, true)
	id, path = b.member(1, "Grace")
	member := b.load(secretary, id)
	fits := b.version(admin, id)
	b.exec(`UPDATE member_bank_details SET iban = ?`, changedIBAN)
	for what, token := range map[string]string{"outdated": fits, "current": b.version(admin, id)} {
		member["expectedVersionToken"] = token
		b.refused(what+" token with bank data", secretary, id, member, http.StatusConflict, "MEMBER_CHANGED")
	}

	// A treasurer whose app loaded the member without bank data may save the
	// rest, but may not replace bank data the app never showed.
	member = b.load(secretary, id)
	member["iban"] = familyIBANs[2]
	b.refused("IBAN on a state without bank data", openapi.TREASURER, id, member, http.StatusConflict, "MEMBER_CHANGED")
	delete(member, "iban")
	stored = b.bankRows()
	b.must(openapi.TREASURER, http.MethodPut, path, member)
	if after := b.bankRows(); !reflect.DeepEqual(after, stored) {
		t.Errorf("bank rows changed:\n%v\nwant\n%v", after, stored)
	}
}

// Nothing but a change of the member changes the token: not the order of
// roles with the same name, not an unreadable date, not a save without
// changes, and not the mandate reference and fee model, which the same dialog
// saves before the member. Another unreadable date is a change, although both
// are shown as empty.
func TestVersionTokenIsStable(t *testing.T) {
	b := newMemberBankAPI(t, true)
	id, path := b.member(1, "Grace")
	const role = openapi.ADMIN
	for _, r := range []string{"r3", "r1", "r2"} {
		b.exec(`INSERT INTO roles (id, name, created_at, updated_at) VALUES (?, 'Trainer', '2026-01-01T00:00:00.000Z', '2026-01-01T00:00:00.000Z')`, r)
		b.exec(`INSERT INTO member_roles (member_id, role_id, updated_at) VALUES (?, ?, '2026-01-01T00:00:00.000Z')`, id, r)
	}
	b.exec(`UPDATE members SET birthday = 'sometime' WHERE id = ?`, id)
	token := b.version(role, id)

	ref := "NW-2"
	if err := b.api.store().SetMandateReference(context.Background(), id, &ref); err != nil {
		t.Fatal(err)
	}
	b.exec(`UPDATE members SET updated_at = '2027-01-01T00:00:00.000Z'`)
	b.exec(`UPDATE roles SET name = 'Coach' WHERE id = 'r3'`)
	b.exec(`UPDATE member_roles SET rowid = -rowid`)
	if got := b.version(role, id); got != token {
		t.Error("the token changed without a change of the member")
	}
	b.exec(`UPDATE members SET birthday = 'some other time' WHERE id = ?`, id)
	if got := b.version(role, id); got == token {
		t.Error("the token did not change with an unreadable date")
	}

	saved := b.must(role, http.MethodPut, path, b.load(role, id))["versionToken"]
	b.clearOutbox()
	if again := b.must(role, http.MethodPut, path, b.load(role, id))["versionToken"]; again != saved || b.ops("") != 0 {
		t.Errorf("a save without changes: token %v, want %v; %d changes recorded", again, saved, b.ops(""))
	}
}
