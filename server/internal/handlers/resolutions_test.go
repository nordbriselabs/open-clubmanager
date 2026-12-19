package handlers

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func (at *assemblyTest) agendaItem(eventID, title string) string {
	at.t.Helper()
	rec := at.call(openapi.SECRETARY, http.MethodPost, "/api/v2/assemblies/"+eventID+"/agenda-items", `{"title":"`+title+`"}`)
	if rec.Code != http.StatusCreated {
		at.t.Fatalf("create agenda item: %d %s", rec.Code, rec.Body)
	}
	return between(rec.Body.String(), `"id":"`, `"`)
}

func (at *assemblyTest) resolutions(role openapi.AppRole, eventID string) resolutionListJSON {
	at.t.Helper()
	rec := at.call(role, http.MethodGet, "/api/v2/assemblies/"+eventID+"/resolutions", "")
	if rec.Code != http.StatusOK {
		at.t.Fatalf("%s lists resolutions: %d %s", role, rec.Code, rec.Body)
	}
	var out resolutionListJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		at.t.Fatal(err)
	}
	return out
}

func resolutionBody(yes, no, abstain int, outcome string) string {
	return `{"text":"Der Vorstand wird entlastet.","votesYes":` + strconv.Itoa(yes) + `,"votesNo":` + strconv.Itoa(no) +
		`,"votesAbstain":` + strconv.Itoa(abstain) + `,"outcome":"` + outcome + `"}`
}

// Every role that may read the assembly sees its resolutions; only
// administrators and secretaries write them. The outcome is suggested by
// simple majority and stored as the user confirmed it.
func TestResolutionEndpoints(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	item := at.agendaItem(id, "Entlastung")
	base := "/api/v2/assemblies/" + id
	create := base + "/agenda-items/" + item + "/resolutions"

	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		if got := at.resolutions(role, id); got.EventID != id || len(got.Resolutions) != 0 || got.PresentCount != nil {
			t.Errorf("%s lists %+v", role, got)
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/missing/resolutions", ""); rec.Code != http.StatusNotFound {
		t.Errorf("resolutions of an unknown assembly: %d", rec.Code)
	}

	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		if rec := at.call(role, http.MethodPost, create, resolutionBody(1, 0, 0, "adopted")); rec.Code != http.StatusForbidden {
			t.Errorf("%s creates: %d, want 403", role, rec.Code)
		}
	}
	for name, body := range map[string]string{
		"invalid json":     `{`,
		"no text":          `{"text":" ","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted"}`,
		"long text":        `{"text":"` + strings.Repeat("ä", 5001) + `","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted"}`,
		"negative yes":     resolutionBody(-1, 0, 0, "adopted"),
		"negative no":      resolutionBody(0, -1, 0, "adopted"),
		"negative abstain": resolutionBody(0, 0, -1, "adopted"),
		"too many":         resolutionBody(store.MaxVotes+1, 0, 0, "adopted"),
		"fraction":         `{"text":"x","votesYes":1.5,"votesNo":0,"votesAbstain":0,"outcome":"adopted"}`,
		"missing votes":    `{"text":"x","votesYes":1,"outcome":"adopted"}`,
		"missing outcome":  `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0}`,
		"unknown outcome":  resolutionBody(1, 0, 0, "postponed"),
		"unknown field":    `{"text":"x","votesYes":1,"votesNo":0,"votesAbstain":0,"outcome":"adopted","secret":true}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPost, create, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPost, base+"/agenda-items/missing/resolutions", resolutionBody(1, 0, 0, "adopted")); rec.Code != http.StatusNotFound {
		t.Errorf("resolution on an unknown item: %d", rec.Code)
	}
	if n := countRows(t, at.conn, "assembly_resolutions"); n != 0 {
		t.Errorf("%d resolutions written by refused requests", n)
	}

	// A tie suggests rejected; the user may still record it as adopted.
	rec := at.call(openapi.SECRETARY, http.MethodPost, create, resolutionBody(5, 5, 3, "adopted"))
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	var res resolutionJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if res.AgendaItemID != item || res.VotesYes != 5 || res.VotesNo != 5 || res.VotesAbstain != 3 || res.Outcome != "adopted" ||
		res.SuggestedOutcome != "rejected" || res.ExceedsPresent {
		t.Errorf("created = %+v", res)
	}

	path := base + "/resolutions/" + res.ID
	if rec := at.call(openapi.TREASURER, http.MethodPut, path, resolutionBody(6, 5, 3, "adopted")); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer updates: %d", rec.Code)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPut, path, resolutionBody(-6, 5, 3, "adopted")); rec.Code != http.StatusBadRequest {
		t.Errorf("negative update: %d", rec.Code)
	}
	rec = at.call(openapi.ADMIN, http.MethodPut, path, resolutionBody(6, 5, 3, "adopted"))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"suggestedOutcome":"adopted"`) ||
		!strings.Contains(rec.Body.String(), `"votesYes":6`) {
		t.Errorf("update: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, base+"/resolutions/missing", resolutionBody(1, 0, 0, "adopted")); rec.Code != http.StatusNotFound {
		t.Errorf("update unknown: %d", rec.Code)
	}

	list := at.resolutions(openapi.READONLY, id)
	if len(list.Resolutions) != 1 || list.Resolutions[0].ID != res.ID || list.Resolutions[0].VotesYes != 6 {
		t.Errorf("list = %+v", list)
	}

	if rec := at.call(openapi.READONLY, http.MethodDelete, path, ""); rec.Code != http.StatusForbidden {
		t.Errorf("read-only deletes: %d", rec.Code)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodDelete, path, ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodDelete, path, ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete twice: %d", rec.Code)
	}
}

// With attendance recorded, more votes than members entitled to vote present
// are flagged; the votes are still saved. Present members without a vote
// (under age, no longer members) or without birthday do not count, as for
// the quorum.
func TestResolutionVotesExceedPresent(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	item := at.agendaItem(id, "Satzung")
	create := "/api/v2/assemblies/" + id + "/agenda-items/" + item + "/resolutions"
	// Entitled to vote: 1, 3, 5. Under age: 2. Left before: 4. No birthday: 6.
	at.addVoters()

	// Only members without a vote are present: the count is 0, not null, and
	// every vote is flagged.
	at.record(id, `"present"`, 2, 4, 6)
	if got := at.resolutions(openapi.READONLY, id); got.PresentCount == nil || *got.PresentCount != 0 {
		t.Errorf("present voters without a vote present = %v, want 0", got.PresentCount)
	}
	at.record(id, `"present"`, 1, 3, 5)
	if got := at.resolutions(openapi.READONLY, id); got.PresentCount == nil || *got.PresentCount != 3 {
		t.Errorf("present voters = %v, want 3 of 6 present", got.PresentCount)
	}
	if q := at.quorum(openapi.READONLY, id); q.PresentEligible != 3 {
		t.Errorf("quorum counts %d present voters, resolutions 3", q.PresentEligible)
	}
	for _, c := range []struct {
		yes, no, abstain int
		exceeds          bool
	}{
		{2, 1, 0, false},
		{2, 1, 1, true},
		{0, 0, 4, true},
	} {
		rec := at.call(openapi.SECRETARY, http.MethodPost, create, resolutionBody(c.yes, c.no, c.abstain, "adopted"))
		var res resolutionJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &res); rec.Code != http.StatusCreated || err != nil {
			t.Fatalf("create: %d %s", rec.Code, rec.Body)
		}
		if res.ExceedsPresent != c.exceeds {
			t.Errorf("%d/%d/%d: exceedsPresent %v, want %v", c.yes, c.no, c.abstain, res.ExceedsPresent, c.exceeds)
		}
	}
	list := at.resolutions(openapi.ADMIN, id)
	if len(list.Resolutions) != 3 || list.Resolutions[0].ExceedsPresent || !list.Resolutions[1].ExceedsPresent || !list.Resolutions[2].ExceedsPresent {
		t.Errorf("list = %+v", list.Resolutions)
	}
}

// Without write permission on members.core in the club, even an
// administrator gets 403 and nothing is written.
func TestResolutionWritesNeedScope(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	item := at.agendaItem(id, "TOP")
	lockClub(t, at.conn)
	before := countRows(t, at.conn, "sync_outbox")
	base := "/api/v2/assemblies/" + id
	for _, req := range []struct{ method, path, body string }{
		{http.MethodPost, base + "/agenda-items/" + item + "/resolutions", resolutionBody(1, 0, 0, "adopted")},
		{http.MethodPut, base + "/resolutions/x", resolutionBody(1, 0, 0, "adopted")},
		{http.MethodDelete, base + "/resolutions/x", ""},
	} {
		if rec := at.call(openapi.ADMIN, req.method, req.path, req.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", req.method, req.path, rec.Code)
		}
	}
	if n := countRows(t, at.conn, "sync_outbox"); n != before {
		t.Errorf("%d ops written without permission", n-before)
	}
}
