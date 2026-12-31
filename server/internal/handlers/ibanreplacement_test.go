package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

const enteredIBAN = "NO9386011117947"

// checkNoIBAN checks that text contains no IBAN of the family, also no part of
// one that would tell it apart from the others.
func checkNoIBAN(t *testing.T, what, text string) {
	t.Helper()
	for _, iban := range append([]string{enteredIBAN}, familyIBANs...) {
		for _, part := range []string{iban, iban[:6], iban[len(iban)-4:]} {
			if strings.Contains(text, part) {
				t.Errorf("%s contains %s of an IBAN: %s", what, part, text)
			}
		}
	}
}

// A save that would replace different IBANs in the household names the members
// to administrators and treasurers, and goes on once they are confirmed (#881).
func TestIBANReplacementAnswer(t *testing.T) {
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.TREASURER} {
		for name, iban := range map[string]any{"changed": enteredIBAN, "cleared": nil} {
			t.Run(string(role)+"/"+name, func(t *testing.T) {
				f := newBankFamily(newHouseholdAPI(t), true)
				logged := captureLog(t)
				member := f.load(role, f.ole)
				member["iban"] = iban
				f.refused("not confirmed", role, f.ole, member, http.StatusConflict, "IBAN_REPLACEMENT_UNCONFIRMED")

				rec := f.send(role, http.MethodPut, "/api/v2/members/"+f.ole, member)
				var answer jsonObject
				if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
					t.Fatal(err)
				}
				want := []any{
					jsonObject{"id": f.payer, "number": 1.0, "firstName": "Grace", "lastName": "Hopper"},
					jsonObject{"id": f.ida, "number": 3.0, "firstName": "Ida", "lastName": "Hopper"},
				}
				if !reflect.DeepEqual(answer["replacedIbanMembers"], want) {
					t.Errorf("replacedIbanMembers = %v, want %v", answer["replacedIbanMembers"], want)
				}
				checkNoIBAN(t, "the answer", strings.NewReplacer(f.payer, "", f.ida, "").Replace(rec.Body.String()))
				if logged.Len() != 0 {
					t.Errorf("logged: %s", logged)
				}

				member["confirmedIbanMemberIds"] = []string{f.payer}
				f.refused("one confirmed", role, f.ole, member, http.StatusConflict, "IBAN_REPLACEMENT_UNCONFIRMED")
				member["confirmedIbanMemberIds"] = []string{f.payer, f.ida}
				f.must(role, http.MethodPut, "/api/v2/members/"+f.ole, member)
				for _, id := range []string{f.payer, f.ole, f.ida} {
					if got := f.load(role, id)["iban"]; got != iban {
						t.Errorf("IBAN after the confirmed save = %v, want %v", got, iban)
					}
				}
				if logged.Len() != 0 {
					t.Errorf("logged: %s", logged)
				}
			})
		}
	}
}

// Without the right to bank data nobody learns who has a different IBAN: a
// change is refused as before, and a save without one asks nothing (#881).
func TestIBANReplacementTellsNothingWithoutBankRight(t *testing.T) {
	check := func(t *testing.T, f *bankFamily, role openapi.AppRole, status int, code string) {
		t.Helper()
		member := f.load(role, f.ole)
		member["iban"], member["confirmedIbanMemberIds"] = enteredIBAN, []string{f.payer, f.ida}
		f.refused("with a confirmation", role, f.ole, member, status, code)
		delete(member, "confirmedIbanMemberIds")
		f.refused("without a confirmation", role, f.ole, member, status, code)
		rec := f.send(role, http.MethodPut, "/api/v2/members/"+f.ole, member)
		for _, text := range []string{"replacedIbanMembers", "Grace", "Ida", f.payer, f.ida} {
			if strings.Contains(rec.Body.String(), text) {
				t.Errorf("the answer contains %s: %s", text, rec.Body)
			}
		}

		// Clearing it is no change for a login that never got the field.
		for _, value := range []any{nil, ""} {
			banks := f.banks()
			member := f.load(role, f.ole)
			member["iban"] = value
			f.must(role, http.MethodPut, "/api/v2/members/"+f.ole, member)
			if after := f.banks(); !reflect.DeepEqual(after, banks) {
				t.Errorf("bank details = %v, want %v", after, banks)
			}
		}
	}
	t.Run("account", func(t *testing.T) {
		check(t, newBankFamily(newHouseholdAPI(t), true), openapi.SECRETARY, http.StatusForbidden, "BANK_DATA_FORBIDDEN")
	})
	t.Run("device", func(t *testing.T) {
		check(t, newBankFamilyOnDevice(t), openapi.TREASURER, http.StatusForbidden, "READ_ONLY_AREA")
	})
}

// newBankFamilyOnDevice is a bankFamily on a device that may write members, but
// not bank data. The bank details are in its database anyway, as after a change
// of its role.
func newBankFamilyOnDevice(t *testing.T) *bankFamily {
	t.Helper()
	return newBankFamily(newHouseholdAPIWithoutBank(t), true)
}

// An outdated state comes before the question: what the treasurer sees is not
// what would be replaced (#881).
func TestMemberChangedComesBeforeIBANReplacement(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), true)
	stale := f.load(openapi.TREASURER, f.ole)
	comment := "changed"
	iban := familyIBANs[1]
	if _, err := f.api.store().UpdateMember(context.Background(), f.ole, store.MemberInput{Number: 2, FirstName: "Ole",
		LastName: "Hopper", Comment: &comment, Bank: store.MemberBank{IBAN: &iban}}); err != nil {
		t.Fatal(err)
	}
	stale["iban"] = enteredIBAN
	f.refused("stale save", openapi.TREASURER, f.ole, stale, http.StatusConflict, "MEMBER_CHANGED")
}
