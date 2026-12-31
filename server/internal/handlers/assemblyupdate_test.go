package handlers

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// assemblyUpdateTest is an assembly with one agenda item and one resolution on
// it, the election of Erika as Kassenwart. Every field has a value.
type assemblyUpdateTest struct {
	*memberBankAPI
	et                 electionTest
	items, itemID      string
	resolutions, resID string
}

func newAssemblyUpdateTest(t *testing.T) assemblyUpdateTest {
	t.Helper()
	et := newElectionTest(t)
	b := &memberBankAPI{t: t, conn: et.conn, router: et.router}
	base := "/api/v2/assemblies/" + et.eventID
	ut := assemblyUpdateTest{memberBankAPI: b, et: et, items: base + "/agenda-items", itemID: et.itemID,
		resolutions: base + "/resolutions", resID: et.createElection(et.erika, "adopted").ID}
	b.must(openapi.ADMIN, http.MethodPut, ut.items+"/"+ut.itemID, jsonObject{"title": "Wahlen", "description": "Vorstand"})
	b.clearOutbox()
	return ut
}

func (ut assemblyUpdateTest) electionOf(member string) jsonObject {
	return jsonObject{"roleId": ut.et.roleID, "memberId": member}
}

// The dialogs send only the fields that were changed. Each one is accepted on
// its own and is the only one that changes and is recorded for the sync. An
// update without any field changes nothing.
func TestAssemblyUpdateOfASingleField(t *testing.T) {
	const admin = openapi.ADMIN
	ut := newAssemblyUpdateTest(t)
	type change struct {
		field    string
		value    any
		recorded jsonObject
	}
	for _, tc := range []struct {
		table, path, id string
		full            jsonObject
		changes         []change
	}{
		{"assembly_agenda_items", ut.items, ut.itemID, jsonObject{"title": "Wahlen", "description": "Vorstand"}, []change{
			{"title", "Neuwahlen", jsonObject{"title": "Neuwahlen"}},
			{"description", "Kassenwart", jsonObject{"description": "Kassenwart"}},
			{"description", nil, jsonObject{"description": nil}},
		}},
		{"assembly_resolutions", ut.resolutions, ut.resID, jsonObject{"text": "Wahl", "votesYes": 30, "votesNo": 2, "votesAbstain": 1,
			"outcome": "adopted", "election": ut.electionOf(ut.et.erika)}, []change{
			{"text", "Wahl Kassenwartin", jsonObject{"text": "Wahl Kassenwartin"}},
			{"votesYes", 31.0, jsonObject{"votes_yes": 31.0}},
			{"votesNo", 0.0, jsonObject{"votes_no": 0.0}},
			{"votesAbstain", 4.0, jsonObject{"votes_abstain": 4.0}},
			{"outcome", "rejected", jsonObject{"outcome": "rejected"}},
			{"election", ut.electionOf(ut.et.max), jsonObject{"election_member_id": ut.et.max}},
			{"election", nil, jsonObject{"election_role_id": nil, "election_member_id": nil}},
		}},
	} {
		path := tc.path + "/" + tc.id
		for _, c := range tc.changes {
			want := ut.must(admin, http.MethodPut, path, tc.full)
			ut.clearOutbox()
			got := ut.must(admin, http.MethodPut, path, jsonObject{c.field: c.value})
			ut.wantChanges(c.field, c.recorded)
			if e, ok := c.value.(jsonObject); ok {
				if stored, _ := got[c.field].(map[string]any); stored["memberId"] != e["memberId"] || stored["roleId"] != e["roleId"] {
					t.Errorf("%s = %v, want %v", c.field, got[c.field], e)
				}
			} else if got[c.field] != c.value {
				t.Errorf("%s = %v, want %v", c.field, got[c.field], c.value)
			}
			delete(want, c.field)
			delete(got, c.field)
			if !reflect.DeepEqual(got, want) {
				t.Errorf("%s = %v: the other fields are %v, want %v", c.field, c.value, got, want)
			}
			ut.emptyUpdateChangesNothing(c.field, tc.table, tc.path, tc.id)
		}
	}
}

// Nothing of a refused update is saved, and null clears no mandatory field.
func TestAssemblyUpdateRefused(t *testing.T) {
	ut := newAssemblyUpdateTest(t)
	for _, tc := range []struct {
		table, path, id string
		bodies          []jsonObject
	}{
		{"assembly_agenda_items", ut.items, ut.itemID, []jsonObject{
			{"description": "x", "title": nil},
			{"description": "x", "title": " "},
			{"title": "x", "description": strings.Repeat("ü", 5001)},
			{"title": "x", "position": 7},
		}},
		{"assembly_resolutions", ut.resolutions, ut.resID, []jsonObject{
			{"votesYes": 5, "text": nil},
			{"votesYes": 5, "text": " "},
			{"votesYes": 5, "text": strings.Repeat("ä", 5001)},
			{"text": "x", "votesYes": nil},
			{"text": "x", "votesNo": -1},
			{"text": "x", "votesAbstain": 1.5},
			{"text": "x", "outcome": nil},
			{"text": "x", "outcome": "postponed"},
			{"text": "x", "election": ut.electionOf("missing")},
			{"text": "x", "agendaItemId": ut.itemID},
		}},
	} {
		stored := ut.storedRow(tc.table, tc.id)
		for _, body := range tc.bodies {
			if rec := ut.send(openapi.SECRETARY, http.MethodPut, tc.path+"/"+tc.id, body); rec.Code != http.StatusBadRequest {
				t.Errorf("%.80v: %d %s, want 400", body, rec.Code, rec.Body)
			}
		}
		if got := ut.storedRow(tc.table, tc.id); got != stored {
			t.Errorf("row is %s, want %s", got, stored)
		}
		if rec := ut.send(openapi.SECRETARY, http.MethodPut, tc.path+"/missing", jsonObject{}); rec.Code != http.StatusNotFound {
			t.Errorf("%s/missing: %d, want 404", tc.path, rec.Code)
		}
	}
	ut.wantChanges("refused")
}

// A change that arrives while the request runs is kept.
func TestAssemblyUpdateKeepsConcurrentChanges(t *testing.T) {
	ut := newAssemblyUpdateTest(t)
	rec := ut.putDuring(`UPDATE assembly_resolutions SET votes_yes = 3, votes_no = 9, votes_abstain = 0, outcome = 'rejected', election_member_id = 'elsewhere'`,
		ut.resolutions+"/"+ut.resID, jsonObject{"text": "Wahl"})
	for _, want := range []string{`"text":"Wahl"`, `"votesYes":3`, `"votesNo":9`, `"votesAbstain":0`, `"outcome":"rejected"`, `"memberId":"elsewhere"`} {
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), want) {
			t.Errorf("resolution: %d %s, want %s", rec.Code, rec.Body, want)
		}
	}
	ut.wantChanges("resolution", jsonObject{"text": "Wahl"})

	ut.clearOutbox()
	rec = ut.putDuring(`UPDATE assembly_agenda_items SET description = 'Neu'`, ut.items+"/"+ut.itemID, jsonObject{"title": "Neuwahlen"})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"title":"Neuwahlen","description":"Neu"`) {
		t.Errorf("agenda item: %d %s", rec.Code, rec.Body)
	}
	ut.wantChanges("agenda item", jsonObject{"title": "Neuwahlen"})
}

// The election of a member deleted since stays as long as no one changes it;
// it is only refused as a new one.
func TestResolutionUpdateKeepsElectionOfDeletedMember(t *testing.T) {
	const admin = openapi.ADMIN
	ut := newAssemblyUpdateTest(t)
	path := ut.resolutions + "/" + ut.resID
	if rec := ut.send(admin, http.MethodDelete, "/api/v2/members/"+ut.et.erika, nil); rec.Code >= 300 {
		t.Fatalf("delete member: %d %s", rec.Code, rec.Body)
	}
	ut.clearOutbox()
	got := ut.must(admin, http.MethodPut, path, jsonObject{"text": "Wahl", "election": ut.electionOf(ut.et.erika)})
	if e, _ := got["election"].(map[string]any); e["memberId"] != ut.et.erika || e["memberRemoved"] != true {
		t.Errorf("election = %v", got["election"])
	}
	ut.wantChanges("text", jsonObject{"text": "Wahl"})
	ut.must(admin, http.MethodPut, path, jsonObject{"election": nil})
	if rec := ut.send(admin, http.MethodPut, path, jsonObject{"election": ut.electionOf(ut.et.erika)}); rec.Code != http.StatusBadRequest {
		t.Errorf("electing a deleted member: %d, want 400", rec.Code)
	}
}

// Values another device sent unchecked do not stop an update. They stay until
// their field is sent; then the new value replaces them, also when they were
// read as that value.
func TestAssemblyUpdateWithUnreadableValues(t *testing.T) {
	const admin = openapi.ADMIN
	ut := newAssemblyUpdateTest(t)
	path := ut.resolutions + "/" + ut.resID
	ut.exec(`UPDATE assembly_resolutions SET votes_yes = 'viele', votes_no = 2.5, votes_abstain = -1, outcome = 'vertagt', election_member_id = NULL`)
	ut.emptyUpdateChangesNothing("unreadable", "assembly_resolutions", ut.resolutions, ut.resID)
	for _, c := range []struct{ body, recorded jsonObject }{
		{jsonObject{"text": "Wahl"}, jsonObject{"text": "Wahl"}},
		{jsonObject{"votesAbstain": 0}, jsonObject{"votes_abstain": 0.0}},
		{jsonObject{"votesYes": 0, "votesNo": 0, "votesAbstain": 0, "outcome": "rejected"},
			jsonObject{"votes_yes": 0.0, "votes_no": 0.0, "outcome": "rejected"}},
		{jsonObject{"election": nil}, jsonObject{"election_role_id": nil}},
	} {
		ut.clearOutbox()
		ut.must(admin, http.MethodPut, path, c.body)
		ut.wantChanges("unreadable", c.recorded)
	}

	ut.exec(`UPDATE assembly_agenda_items SET position = 'vorn'`)
	ut.clearOutbox()
	ut.must(admin, http.MethodPut, ut.items+"/"+ut.itemID, jsonObject{"title": "Neuwahlen"})
	ut.wantChanges("agenda item", jsonObject{"title": "Neuwahlen"})
}
