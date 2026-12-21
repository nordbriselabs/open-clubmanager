package handlers

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// electionTest is an assembly with an agenda item, the role Kassenwart held
// by Otto, and the members Erika and Max.
type electionTest struct {
	*assemblyTest
	eventID, itemID, roleID string
	otto, erika, max        string
}

func newElectionTest(t *testing.T) electionTest {
	t.Helper()
	at := newAssemblyTest(t)
	et := electionTest{assemblyTest: at, eventID: at.createAssembly()}
	et.itemID = at.agendaItem(et.eventID, "Wahlen")
	rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/roles", `{"name":"Kassenwart"}`)
	if rec.Code != http.StatusCreated && rec.Code != http.StatusOK {
		t.Fatalf("create role: %d %s", rec.Code, rec.Body)
	}
	et.roleID = between(rec.Body.String(), `"id":"`, `"`)
	for i, name := range []string{"Otto", "Erika", "Max"} {
		rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/members",
			`{"number":`+strconv.Itoa(i+1)+`,"firstName":"`+name+`","lastName":"Test"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create member: %d %s", rec.Code, rec.Body)
		}
		id := between(rec.Body.String(), `"id":"`, `"`)
		switch name {
		case "Otto":
			et.otto = id
		case "Erika":
			et.erika = id
		default:
			et.max = id
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/roles/"+et.roleID+"/members", `{"memberIds":["`+et.otto+`"]}`); rec.Code != http.StatusOK {
		t.Fatalf("assign role: %d %s", rec.Code, rec.Body)
	}
	return et
}

func (et electionTest) electionBody(memberID, outcome string) string {
	return `{"text":"Wahl Kassenwart","votesYes":30,"votesNo":2,"votesAbstain":1,"outcome":"` + outcome +
		`","election":{"roleId":"` + et.roleID + `","memberId":"` + memberID + `"}}`
}

func (et electionTest) createElection(memberID, outcome string) resolutionJSON {
	et.t.Helper()
	rec := et.call(openapi.SECRETARY, http.MethodPost, "/api/v2/assemblies/"+et.eventID+"/agenda-items/"+et.itemID+"/resolutions",
		et.electionBody(memberID, outcome))
	if rec.Code != http.StatusCreated {
		et.t.Fatalf("create election: %d %s", rec.Code, rec.Body)
	}
	var res resolutionJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		et.t.Fatal(err)
	}
	return res
}

func (et electionTest) holders() []string {
	et.t.Helper()
	rows, err := et.conn.Query(`SELECT member_id FROM member_roles WHERE role_id = ? AND deleted_at IS NULL ORDER BY member_id`, et.roleID)
	if err != nil {
		et.t.Fatal(err)
	}
	defer rows.Close()
	ids := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			et.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func sortedIDs(ids ...string) []string {
	out := slices.Clone(ids)
	slices.Sort(out)
	return out
}

// A resolution is marked as an election with role and member; it reads back
// with their names. An update without the field keeps it, null clears it.
func TestResolutionElectionEndpoints(t *testing.T) {
	et := newElectionTest(t)
	res := et.createElection(et.erika, "adopted")
	e := res.Election
	if e == nil || e.RoleID != et.roleID || e.RoleName != "Kassenwart" || e.MemberID != et.erika || e.MemberFirstName != "Erika" ||
		e.MemberLastName != "Test" || e.RoleRemoved || e.MemberRemoved || e.Held {
		t.Fatalf("election = %+v", e)
	}
	if got := et.holders(); !slices.Equal(got, []string{et.otto}) {
		t.Errorf("marking an election changed the holders: %v", got)
	}

	base := "/api/v2/assemblies/" + et.eventID
	for name, body := range map[string]string{
		"unknown member": et.electionBody("missing", "adopted"),
		"no member":      `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted","election":{"roleId":"` + et.roleID + `"}}`,
		"unknown role":   `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted","election":{"roleId":"missing","memberId":"` + et.erika + `"}}`,
		"unknown field":  `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted","election":{"roleId":"` + et.roleID + `","memberId":"` + et.erika + `","appRole":"ADMIN"}}`,
		"not an object":  `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted","election":"Kassenwart"}`,
	} {
		if rec := et.call(openapi.SECRETARY, http.MethodPost, base+"/agenda-items/"+et.itemID+"/resolutions", body); rec.Code != http.StatusBadRequest {
			t.Errorf("create %s: %d, want 400", name, rec.Code)
		}
		if rec := et.call(openapi.SECRETARY, http.MethodPut, base+"/resolutions/"+res.ID, body); rec.Code != http.StatusBadRequest {
			t.Errorf("update %s: %d, want 400", name, rec.Code)
		}
	}

	path := base + "/resolutions/" + res.ID
	rec := et.call(openapi.SECRETARY, http.MethodPut, path, resolutionBody(30, 2, 1, "adopted"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"memberId":"`+et.erika+`"`) {
		t.Errorf("update without election field: %d %s", rec.Code, rec.Body)
	}
	cleared := strings.TrimSuffix(resolutionBody(30, 2, 1, "adopted"), "}") + `,"election":null}`
	rec = et.call(openapi.SECRETARY, http.MethodPut, path, cleared)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"election":null`) {
		t.Errorf("update clearing the election: %d %s", rec.Code, rec.Body)
	}
}

// Taking an election over needs the explicit confirmation; previous holders
// stay unless their removal is asked for. Nothing but member_roles changes.
func TestApplyElectionEndpoint(t *testing.T) {
	et := newElectionTest(t)
	res := et.createElection(et.erika, "adopted")
	apply := "/api/v2/assemblies/" + et.eventID + "/resolutions/" + res.ID + "/apply-election"

	users := countRows(t, et.conn, "users")
	for name, body := range map[string]string{
		"empty":         `{}`,
		"not confirmed": `{"confirm":false,"removePreviousHolders":true}`,
		"invalid json":  `{`,
		"unknown field": `{"confirm":true,"appRole":"ADMIN"}`,
	} {
		rec := et.call(openapi.SECRETARY, http.MethodPost, apply, body)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
		if name == "not confirmed" && errorCode(t, rec.Body.String()) != "CONFIRMATION_REQUIRED" {
			t.Errorf("%s: code %s", name, rec.Body)
		}
	}
	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		if rec := et.call(role, http.MethodPost, apply, `{"confirm":true}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s applies: %d, want 403", role, rec.Code)
		}
	}
	if got := et.holders(); !slices.Equal(got, []string{et.otto}) {
		t.Fatalf("refused requests changed the holders: %v", got)
	}

	rec := et.call(openapi.SECRETARY, http.MethodPost, apply, `{"confirm":true}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("apply: %d %s", rec.Code, rec.Body)
	}
	var out electionResultJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.RoleID != et.roleID || out.MemberID != et.erika || out.AlreadyHeld || out.RemovedMemberIDs == nil || len(out.RemovedMemberIDs) != 0 {
		t.Errorf("result = %s", rec.Body)
	}
	if got := et.holders(); !slices.Equal(got, sortedIDs(et.otto, et.erika)) {
		t.Errorf("holders = %v, want Otto and Erika", got)
	}
	if list := et.resolutions(openapi.READONLY, et.eventID); len(list.Resolutions) != 1 || !list.Resolutions[0].Election.Held {
		t.Errorf("list after apply = %+v", list.Resolutions)
	}

	rec = et.call(openapi.ADMIN, http.MethodPost, apply, `{"confirm":true,"removePreviousHolders":true}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removedMemberIds":["`+et.otto+`"]`) ||
		!strings.Contains(rec.Body.String(), `"alreadyHeld":true`) {
		t.Errorf("apply removing previous holders: %d %s", rec.Code, rec.Body)
	}
	if got := et.holders(); !slices.Equal(got, []string{et.erika}) {
		t.Errorf("holders = %v, want only Erika", got)
	}
	if n := countRows(t, et.conn, "users"); n != users {
		t.Errorf("users changed: %d -> %d", users, n)
	}
}

// Refusals: no election, not adopted, member gone, unknown resolution.
func TestApplyElectionRefusals(t *testing.T) {
	et := newElectionTest(t)
	base := "/api/v2/assemblies/" + et.eventID + "/resolutions/"
	rejected := et.createElection(et.erika, "rejected")
	forMax := et.createElection(et.max, "adopted")
	rec := et.call(openapi.SECRETARY, http.MethodPost, "/api/v2/assemblies/"+et.eventID+"/agenda-items/"+et.itemID+"/resolutions",
		resolutionBody(1, 0, 0, "adopted"))
	plain := between(rec.Body.String(), `"id":"`, `"`)
	if rec := et.call(openapi.ADMIN, http.MethodDelete, "/api/v2/members/"+et.max, ""); rec.Code != http.StatusNoContent && rec.Code != http.StatusOK {
		t.Fatalf("delete member: %d %s", rec.Code, rec.Body)
	}
	for _, c := range []struct {
		name, id string
		status   int
		code     string
	}{
		{"no election", plain, http.StatusConflict, "NOT_AN_ELECTION"},
		{"rejected", rejected.ID, http.StatusConflict, "ELECTION_NOT_ADOPTED"},
		{"member deleted", forMax.ID, http.StatusConflict, "ELECTION_TARGET_GONE"},
		{"unknown", "missing", http.StatusNotFound, ""},
	} {
		rec := et.call(openapi.SECRETARY, http.MethodPost, base+c.id+"/apply-election", `{"confirm":true,"removePreviousHolders":true}`)
		if rec.Code != c.status || (c.code != "" && errorCode(t, rec.Body.String()) != c.code) {
			t.Errorf("%s: %d %s, want %d %s", c.name, rec.Code, rec.Body, c.status, c.code)
		}
	}
	if got := et.holders(); !slices.Equal(got, []string{et.otto}) {
		t.Errorf("refused applies changed the holders: %v", got)
	}
}

// Without write permission on members.core in the club, even an
// administrator gets 403 and nothing is written.
func TestApplyElectionNeedsScope(t *testing.T) {
	et := newElectionTest(t)
	res := et.createElection(et.erika, "adopted")
	lockClub(t, et.conn)
	rec := et.call(openapi.ADMIN, http.MethodPost, "/api/v2/assemblies/"+et.eventID+"/resolutions/"+res.ID+"/apply-election",
		`{"confirm":true,"removePreviousHolders":true}`)
	if rec.Code != http.StatusForbidden {
		t.Errorf("apply without permission: %d, want 403", rec.Code)
	}
	if n := countRows(t, et.conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops written without permission", n)
	}
	if got := et.holders(); !slices.Equal(got, []string{et.otto}) {
		t.Errorf("holders = %v", got)
	}
}
