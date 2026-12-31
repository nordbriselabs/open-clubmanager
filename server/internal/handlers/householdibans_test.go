package handlers

import (
	"encoding/json"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// householdSave is a request that would replace different IBANs of ole and ida
// (switch on) or eva (create).
type householdSave struct {
	method, path string
	body         jsonObject
	affected     []any    // as the answer lists them
	ids          []string // of affected
}

func householdSaves(f *bankFamily) map[string]householdSave {
	switchOn := household("Hopper", f.payer, true, f.payer, f.ole, f.ida)
	switchOn["expectedVersionToken"] = f.householdVersion(f.id)
	return map[string]householdSave{
		"switch on": {http.MethodPut, "/api/v2/households/" + f.id, switchOn, []any{
			jsonObject{"id": f.ida, "number": 3.0, "firstName": "Ida", "lastName": "Hopper"},
			jsonObject{"id": f.ole, "number": 2.0, "firstName": "Ole", "lastName": "Hopper"},
		}, []string{f.ida, f.ole}},
		"create": {http.MethodPost, "/api/v2/households", household("Neu", f.max, true, f.max, f.eva), []any{
			jsonObject{"id": f.eva, "number": 5.0, "firstName": "Eva", "lastName": "Hopper"},
		}, []string{f.eva}},
	}
}

// refusedSave checks that s is answered with status and code and that it left
// everything as it was, and returns the answer.
func (f *bankFamily) refusedSave(role openapi.AppRole, s householdSave, status int, code string) string {
	f.t.Helper()
	before := f.everything()
	rec := f.send(role, s.method, s.path, s.body)
	if rec.Code != status || errorCode(f.t, rec.Body.String()) != code {
		f.t.Errorf("%d %s, want %d %s", rec.Code, rec.Body, status, code)
	}
	if after := f.everything(); !reflect.DeepEqual(after, before) {
		f.t.Errorf("the refused save changed the data:\n%v\nwant\n%v", after, before)
	}
	return rec.Body.String()
}

// Saving a household that would replace different IBANs names the members to
// administrators and treasurers, and goes on once they are confirmed (#882).
func TestHouseholdIBANReplacementAnswer(t *testing.T) {
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.TREASURER} {
		for _, name := range []string{"switch on", "create"} {
			t.Run(string(role)+"/"+name, func(t *testing.T) {
				f := newBankFamily(newHouseholdAPI(t), false)
				save := householdSaves(f)[name]
				logged := captureLog(t)

				body := f.refusedSave(role, save, http.StatusConflict, "IBAN_REPLACEMENT_UNCONFIRMED")
				var answer jsonObject
				if err := json.Unmarshal([]byte(body), &answer); err != nil {
					t.Fatal(err)
				}
				if !reflect.DeepEqual(answer["replacedIbanMembers"], save.affected) {
					t.Errorf("replacedIbanMembers = %v, want %v", answer["replacedIbanMembers"], save.affected)
				}
				for _, id := range save.ids {
					body = strings.ReplaceAll(body, id, "")
				}
				checkNoIBAN(t, "the answer", body)

				if len(save.ids) > 1 {
					save.body["confirmedIbanMemberIds"] = save.ids[:1]
					f.refusedSave(role, save, http.StatusConflict, "IBAN_REPLACEMENT_UNCONFIRMED")
				}
				save.body["confirmedIbanMemberIds"] = save.ids
				payer := save.body["payerId"].(string)
				f.must(role, save.method, save.path, save.body)
				want := f.load(role, payer)["iban"]
				for _, id := range save.ids {
					if got := f.load(role, id)["iban"]; got != want {
						t.Errorf("IBAN after the confirmed save = %v, want %v", got, want)
					}
				}
				if logged.Len() != 0 {
					t.Errorf("logged: %s", logged)
				}
			})
		}
	}
}

// Without the right to bank data nobody learns who has a different IBAN: the
// save is refused as before, whatever it confirms (#882).
func TestHouseholdIBANReplacementTellsNothingWithoutBankRight(t *testing.T) {
	for _, c := range []struct {
		name string
		role openapi.AppRole
		api  func(*testing.T) *memberBankAPI
		code string
	}{
		{"secretary", openapi.SECRETARY, newHouseholdAPI, "BANK_DATA_FORBIDDEN"},
		{"trainer", openapi.TRAINER, newHouseholdAPI, "FORBIDDEN"},
		{"read-only account", openapi.READONLY, newHouseholdAPI, "FORBIDDEN"},
		{"treasurer, device without bank data", openapi.TREASURER, newHouseholdAPIWithoutBank, "READ_ONLY_AREA"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newBankFamily(c.api(t), false)
			for name, save := range householdSaves(f) {
				for _, confirmed := range [][]string{nil, save.ids} {
					save.body["confirmedIbanMemberIds"] = confirmed
					body := f.refusedSave(c.role, save, http.StatusForbidden, c.code)
					for _, text := range append([]string{"replacedIbanMembers", "Ole", "Ida", "Eva"}, save.ids...) {
						if strings.Contains(body, text) {
							t.Errorf("%s: the answer contains %s: %s", name, text, body)
						}
					}
				}
			}
		})
	}
}

// An outdated state comes before the question (#882).
func TestHouseholdChangedComesBeforeIBANReplacement(t *testing.T) {
	f := newBankFamily(newHouseholdAPI(t), false)
	stale := householdSaves(f)["switch on"]
	f.update(openapi.TREASURER, household("Hopper-Kite", f.payer, false, f.payer, f.ole, f.ida))
	body := f.refusedSave(openapi.TREASURER, stale, http.StatusConflict, "HOUSEHOLD_CHANGED")
	if strings.Contains(body, "replacedIbanMembers") {
		t.Errorf("the answer names members: %s", body)
	}
}
