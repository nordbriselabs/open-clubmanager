package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// loadHousehold returns household id as the list answers it to role, nil when
// it is not there.
func (b *memberBankAPI) loadHousehold(role openapi.AppRole, id string) jsonObject {
	b.t.Helper()
	rec := b.send(role, http.MethodGet, "/api/v2/households", nil)
	var list []jsonObject
	if err := json.Unmarshal(rec.Body.Bytes(), &list); rec.Code != http.StatusOK || err != nil {
		b.t.Fatalf("list households: %d %s, %v", rec.Code, rec.Body, err)
	}
	for _, h := range list {
		if h["id"] == id {
			return h
		}
	}
	return nil
}

// householdVersion returns the current version token of a household.
func (b *memberBankAPI) householdVersion(id string) string {
	b.t.Helper()
	token, _ := b.loadHousehold(openapi.ADMIN, id)["versionToken"].(string)
	if token == "" {
		b.t.Fatal("the household has no version token")
	}
	return token
}

// openDialog returns what the dialog sends when nothing is changed in it.
func (b *memberBankAPI) openDialog(role openapi.AppRole, id string) jsonObject {
	b.t.Helper()
	h := b.loadHousehold(role, id)
	if h == nil {
		b.t.Fatalf("household %s is not there", id)
	}
	members := []string{}
	for _, m := range h["members"].([]any) {
		members = append(members, m.(jsonObject)["id"].(string))
	}
	body := jsonObject{"name": h["name"], "shareAddress": h["shareAddress"], "shareBank": h["shareBank"],
		"memberIds": members, "expectedVersionToken": h["versionToken"]}
	if payer, ok := h["payer"].(jsonObject); ok {
		body["payerId"] = payer["id"]
	}
	return body
}

// refusedHousehold checks that saving a household is answered with status and
// code and that it left everything as it was.
func (b *memberBankAPI) refusedHousehold(what string, role openapi.AppRole, id string, body jsonObject, status int, code string) {
	b.t.Helper()
	before := b.everything()
	rec := b.send(role, http.MethodPut, "/api/v2/households/"+id, body)
	if rec.Code != status || errorCode(b.t, rec.Body.String()) != code {
		b.t.Errorf("%s: %d %s, want %d %s", what, rec.Code, rec.Body, status, code)
	}
	if after := b.everything(); !reflect.DeepEqual(after, before) {
		b.t.Errorf("%s: the refused save changed the data:\n%v\nwant\n%v", what, after, before)
	}
}

// Somebody renames a household in a dialog that still shows an older state.
// That must not take back what was changed since, and must not copy bank
// details, for which the server would take the difference (#649).
func TestHouseholdStaleSaveChangesNothing(t *testing.T) {
	changes := map[string]func(f *bankFamily, h jsonObject){
		"bank details no longer shared": func(_ *bankFamily, h jsonObject) { h["shareBank"] = false },
		"member removed": func(f *bankFamily, h jsonObject) {
			h["memberIds"] = []string{f.payer, f.ida}
		},
		"payer changed": func(f *bankFamily, h jsonObject) { h["shareBank"], h["payerId"] = false, f.ole },
		"address shared": func(_ *bankFamily, h jsonObject) {
			h["shareAddress"] = true
		},
		"renamed": func(_ *bankFamily, h jsonObject) { h["name"] = "Hopper-Kite" },
	}
	for name, change := range changes {
		for _, c := range []struct {
			name string
			role openapi.AppRole
			api  func(*testing.T) *memberBankAPI
		}{
			{"treasurer", openapi.TREASURER, newHouseholdAPI},
			{"secretary", openapi.SECRETARY, newHouseholdAPI},
			{"device without bank data", openapi.ADMIN, newHouseholdAPIWithoutBank},
		} {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				f := newBankFamily(c.api(t), true)
				for i, id := range []string{f.payer, f.ole, f.ida} {
					f.exec(`INSERT INTO member_contacts (member_id, street, updated_at) VALUES (?, ?, '2026-01-01T00:00:00.000Z')
						ON CONFLICT (member_id) DO UPDATE SET street = excluded.street, deleted_at = NULL`, id, "Weg "+string(rune('1'+i)))
				}
				stale := f.openDialog(c.role, f.id)
				newer := f.openDialog(c.role, f.id)
				change(f, newer)
				f.must(c.role, http.MethodPut, "/api/v2/households/"+f.id, newer)
				banks := f.banks()

				stale["name"] = "Neu"
				f.refusedHousehold("stale rename", c.role, f.id, stale, http.StatusConflict, "HOUSEHOLD_CHANGED")
				if after := f.banks(); !reflect.DeepEqual(after, banks) {
					t.Errorf("bank details:\n%v\nwant\n%v", after, banks)
				}

				current := f.openDialog(c.role, f.id)
				current["name"] = "Neu"
				f.must(c.role, http.MethodPut, "/api/v2/households/"+f.id, current)
				if after := f.banks(); !reflect.DeepEqual(after, banks) {
					t.Errorf("bank details after renaming the current state:\n%v\nwant\n%v", after, banks)
				}
			})
		}
	}
}

// The same with a change that another device made and the synchronization
// brought.
func TestHouseholdStaleSaveAfterSync(t *testing.T) {
	ctx := context.Background()
	board, device, b := newHouseholdClub(t)
	st := board.api.store()
	ids := make([]string, 3)
	for i, first := range []string{"Grace", "Ole", "Ida"} {
		iban := familyIBANs[i]
		m, err := st.CreateMember(ctx, store.MemberInput{Number: i + 1, FirstName: first, LastName: "Hopper", Bank: store.MemberBank{IBAN: &iban}})
		if err != nil {
			t.Fatal(err)
		}
		ids[i] = m.ID
	}
	h, err := st.CreateHousehold(ctx, store.HouseholdInput{Name: "Hopper", PayerID: &ids[0], MemberIDs: ids})
	if err != nil {
		t.Fatal(err)
	}
	board.sync()
	device.sync()
	stale := b.openDialog(openapi.ADMIN, h.ID)
	if got := stale["memberIds"].([]string); len(got) != 3 {
		t.Fatalf("members on the other device = %v", got)
	}

	if _, err := st.UpdateHousehold(ctx, h.ID, store.HouseholdInput{Name: "Hopper", PayerID: &ids[0], MemberIDs: ids[:2],
		Expected: h.VersionToken()}); err != nil {
		t.Fatal(err)
	}
	board.sync()
	device.sync()
	stale["name"] = "Neu"
	b.refusedHousehold("stale rename", openapi.ADMIN, h.ID, stale, http.StatusConflict, "HOUSEHOLD_CHANGED")
	current := b.openDialog(openapi.ADMIN, h.ID)
	if got := current["memberIds"].([]string); len(got) != 2 {
		t.Errorf("members after the synchronization = %v", got)
	}
	current["name"] = "Neu"
	b.must(openapi.ADMIN, http.MethodPut, "/api/v2/households/"+h.ID, current)
}

// A save without a token cannot say which state it applies to.
func TestHouseholdSaveNeedsVersionToken(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), true)
	const role = openapi.ADMIN
	body := f.openDialog(role, f.id)
	body["name"] = "Neu"
	for what, token := range map[string]any{"empty": "", "null": nil} {
		body["expectedVersionToken"] = token
		f.refusedHousehold(what, role, f.id, body, http.StatusBadRequest, "VERSION_TOKEN_REQUIRED")
	}
	delete(body, "expectedVersionToken")
	f.refusedHousehold("missing", role, f.id, body, http.StatusBadRequest, "VERSION_TOKEN_REQUIRED")
	body["expectedVersionToken"] = "made up"
	f.refusedHousehold("made up", role, f.id, body, http.StatusConflict, "HOUSEHOLD_CHANGED")

	// Creating one needs none.
	other := f.must(role, http.MethodPost, "/api/v2/households", household("Neu", f.max, false, f.max))
	body["expectedVersionToken"] = other["versionToken"]
	f.refusedHousehold("of another household", role, f.id, body, http.StatusConflict, "HOUSEHOLD_CHANGED")

	body["expectedVersionToken"] = f.householdVersion(f.id)
	f.exec(`UPDATE households SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, f.id)
	if rec := f.send(role, http.MethodPut, "/api/v2/households/"+f.id, body); rec.Code != http.StatusNotFound {
		t.Errorf("deleted household: %d %s, want 404", rec.Code, rec.Body)
	}
}

// The token changes with everything a save of the household writes, whoever
// changes it, and every answer has the same one for the same state.
func TestHouseholdVersionTokenFollowsChanges(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), false)
	const role = openapi.ADMIN
	path := "/api/v2/households/" + f.id
	seen := map[string]string{f.householdVersion(f.id): "start"}
	check := func(what string) {
		t.Helper()
		token := f.householdVersion(f.id)
		if before, ok := seen[token]; ok {
			t.Errorf("%s: the token is the one of %q", what, before)
		}
		seen[token] = what
	}

	for _, c := range []struct {
		field string
		value any
	}{
		{"name", "Neu"}, {"payerId", f.ole}, {"shareAddress", true}, {"shareBank", true}, {"memberIds", []string{f.payer, f.ole, f.ida, f.max}},
	} {
		body := f.openDialog(role, f.id)
		body[c.field] = c.value
		body["confirmedIbanMemberIds"] = []string{f.payer, f.ida, f.max}
		saved := f.must(role, http.MethodPut, path, body)["versionToken"]
		if now := f.householdVersion(f.id); saved != now {
			t.Errorf("%s: save answered token %v, loading %s", c.field, saved, now)
		}
		check(c.field)
	}

	// As the synchronization writes them.
	f.exec(`UPDATE households SET name = 'Hopper' WHERE id = ?`, f.id)
	check("name from another device")
	f.exec(`UPDATE households SET payer_member_id = ? WHERE id = ?`, f.ida, f.id)
	check("payer from another device")
	f.exec(`UPDATE households SET payer_member_id = NULL WHERE id = ?`, f.id)
	check("payer removed on another device")
	f.exec(`UPDATE households SET share_address = 0 WHERE id = ?`, f.id)
	check("shared address from another device")
	f.exec(`UPDATE households SET share_bank = 0 WHERE id = ?`, f.id)
	check("shared bank details from another device")
	f.exec(`UPDATE household_members SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE member_id = ?`, f.max)
	check("member removed on another device")
	f.must(role, http.MethodDelete, "/api/v2/members/"+f.ida, nil)
	check("member deleted")
	f.exec(`UPDATE members SET deleted_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, f.payer)
	check("member deleted on another device")

	created := f.must(role, http.MethodPost, "/api/v2/households", household("Neu", f.max, false, f.max, f.eva))
	if got := f.householdVersion(created["id"].(string)); created["versionToken"] != got {
		t.Errorf("create answered token %v, loading %s", created["versionToken"], got)
	}
}

// Changes of the members themselves, a save without changes and another order
// of the members do not change the token, and it says nothing about the bank
// details.
func TestHouseholdVersionTokenIsStable(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), true)
	token := f.householdVersion(f.id)

	f.exec(`UPDATE members SET last_name = 'A' || number, exit_date = '2020-01-01' WHERE id = ?`, f.ida)
	f.exec(`UPDATE member_bank_details SET iban = ?`, changedIBAN)
	f.exec(`UPDATE households SET updated_at = '2027-01-01T00:00:00.000Z'`)
	f.exec(`UPDATE household_members SET updated_at = '2027-01-01T00:00:00.000Z'`)
	if got := f.householdVersion(f.id); got != token {
		t.Error("the token changed without a change of the household")
	}
	for _, role := range allAppRoles {
		if got := f.loadHousehold(role, f.id)["versionToken"]; got != token {
			t.Errorf("%s gets token %v, want %s", role, got, token)
		}
	}

	body := f.openDialog(openapi.SECRETARY, f.id)
	slices.Reverse(body["memberIds"].([]string))
	banks, mandates := f.banks(), f.mandates()
	f.clearOutbox()
	if got := f.must(openapi.SECRETARY, http.MethodPut, "/api/v2/households/"+f.id, body)["versionToken"]; got != token {
		t.Errorf("a save without changes answered token %v, want %s", got, token)
	}
	f.checkBanks("saved without changes", banks, mandates, nil)
}
