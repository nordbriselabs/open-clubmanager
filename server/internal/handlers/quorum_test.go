package handlers

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// memberID returns the id of the test member with the given number.
func (at *assemblyTest) memberID(number int) string {
	at.t.Helper()
	var id string
	if err := at.conn.QueryRow(`SELECT id FROM members WHERE number = ? AND deleted_at IS NULL`, number).Scan(&id); err != nil {
		at.t.Fatal(err)
	}
	return id
}

// record sets the attendance of the members with the given numbers at the
// test assembly (20 March 2026) through the attendance endpoint.
func (at *assemblyTest) record(eventID, status string, numbers ...int) {
	at.t.Helper()
	entries := make([]string, len(numbers))
	for i, n := range numbers {
		entries[i] = `{"memberId":"` + at.memberID(n) + `","status":` + status + `}`
	}
	body := `{"eventId":"` + eventID + `","date":"2026-03-20","entries":[` + strings.Join(entries, ",") + `]}`
	if rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/attendance/sheet", body); rec.Code != http.StatusOK {
		at.t.Fatalf("record attendance: %d %s", rec.Code, rec.Body)
	}
}

func (at *assemblyTest) quorum(role openapi.AppRole, eventID string) quorumJSON {
	at.t.Helper()
	rec := at.call(role, http.MethodGet, "/api/v2/assemblies/"+eventID+"/quorum", "")
	if rec.Code != http.StatusOK {
		at.t.Fatalf("%s: quorum %d %s", role, rec.Code, rec.Body)
	}
	var q quorumJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &q); err != nil {
		at.t.Fatal(err)
	}
	return q
}

// The quorum follows the recorded attendance at once and counts only
// present members entitled to vote.
func TestQuorumEndpoint(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	// Entitled to vote: 1, 3, 5. Under age: 2. Left before: 4. No birthday: 6.
	at.addVoters()

	// Without a quorum the meeting always has one; every role may read it.
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		q := at.quorum(role, id)
		if q != (quorumJSON{EventID: id, Date: "2026-03-20", QuorumKind: "none", QuorumValue: 0, Eligible: 3, Required: 0, Quorate: true}) {
			t.Errorf("%s: quorum = %+v", role, q)
		}
	}

	rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/assemblies/"+id, `{"quorumKind":"percent","quorumValue":50}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"quorumKind":"percent"`) ||
		!strings.Contains(rec.Body.String(), `"quorumValue":50`) || !strings.Contains(rec.Body.String(), `"votingMinAge":16`) {
		t.Fatalf("set quorum: %d %s", rec.Code, rec.Body)
	}
	// 50 % of 3 rounds up to 2.
	if q := at.quorum(openapi.READONLY, id); q.Required != 2 || q.Quorate || q.PresentEligible != 0 {
		t.Errorf("nobody present: %+v", q)
	}

	// One voter, the member under age, the one without birthday and the one
	// who left are present: one voter is not enough.
	at.record(id, `"present"`, 1, 2, 4, 6)
	q := at.quorum(openapi.ADMIN, id)
	if q.PresentEligible != 1 || q.PresentWithoutBirthday != 1 || q.PresentWithoutVote != 2 || q.Quorate {
		t.Errorf("one voter present: %+v", q)
	}
	at.record(id, `"present"`, 3)
	if q := at.quorum(openapi.ADMIN, id); q.PresentEligible != 2 || !q.Quorate {
		t.Errorf("two voters present: %+v", q)
	}
	// Excused or cleared does not count as present.
	at.record(id, `"excused"`, 3)
	if q := at.quorum(openapi.ADMIN, id); q.PresentEligible != 1 || q.Quorate {
		t.Errorf("after excusing one: %+v", q)
	}
	at.record(id, `null`, 1)
	if q := at.quorum(openapi.ADMIN, id); q.PresentEligible != 0 || q.Quorate {
		t.Errorf("after clearing one: %+v", q)
	}

	// A count above the number of voters is never reached.
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/assemblies/"+id, `{"quorumKind":"count","quorumValue":4}`); rec.Code != http.StatusOK {
		t.Fatalf("set count: %d %s", rec.Code, rec.Body)
	}
	at.record(id, `"present"`, 1, 3, 5)
	if q := at.quorum(openapi.ADMIN, id); q.QuorumKind != "count" || q.Required != 4 || q.PresentEligible != 3 || q.Quorate {
		t.Errorf("count 4 with 3 voters: %+v", q)
	}
	// A higher minimum age takes voters off the count.
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/assemblies/"+id, `{"quorumKind":"count","quorumValue":2,"votingMinAge":18}`); rec.Code != http.StatusOK {
		t.Fatalf("set count and age: %d %s", rec.Code, rec.Body)
	}
	if q := at.quorum(openapi.ADMIN, id); q.Eligible != 2 || q.PresentEligible != 2 || q.PresentWithoutVote != 3 || !q.Quorate {
		t.Errorf("at 18: %+v", q)
	}
	// Back to no quorum; the value may be left out.
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/assemblies/"+id, `{"quorumKind":"none"}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"quorumKind":"none","quorumValue":0`) {
		t.Errorf("set none: %d %s", rec.Code, rec.Body)
	}

	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/missing/quorum", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
	meeting := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1))
	meetingID := between(meeting.Body.String(), `"id":"`, `"`)
	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/"+meetingID+"/quorum", ""); rec.Code != http.StatusNotFound {
		t.Errorf("quorum of a meeting: %d, want 404", rec.Code)
	}
	// The answer holds counts only, no names.
	if rec := at.call(openapi.READONLY, http.MethodGet, "/api/v2/assemblies/"+id+"/quorum", ""); strings.Contains(rec.Body.String(), "Genau") {
		t.Errorf("quorum contains names: %s", rec.Body)
	}
}

func TestQuorumUpdateErrors(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	base := "/api/v2/assemblies/" + id

	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		if rec := at.call(role, http.MethodPut, base, `{"quorumKind":"count","quorumValue":5}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s sets the quorum: %d, want 403", role, rec.Code)
		}
	}
	for name, body := range map[string]string{
		"unknown kind":         `{"quorumKind":"half","quorumValue":50}`,
		"value without kind":   `{"quorumValue":50}`,
		"percent without":      `{"quorumKind":"percent"}`,
		"count without":        `{"quorumKind":"count"}`,
		"percent 0":            `{"quorumKind":"percent","quorumValue":0}`,
		"percent 101":          `{"quorumKind":"percent","quorumValue":101}`,
		"percent negative":     `{"quorumKind":"percent","quorumValue":-10}`,
		"count 0":              `{"quorumKind":"count","quorumValue":0}`,
		"count too high":       `{"quorumKind":"count","quorumValue":100001}`,
		"none with a value":    `{"quorumKind":"none","quorumValue":5}`,
		"value as text":        `{"quorumKind":"count","quorumValue":"5"}`,
		"fraction":             `{"quorumKind":"percent","quorumValue":50.5}`,
		"null kind":            `{"quorumKind":null,"quorumValue":5}`,
		"valid with bad other": `{"quorumKind":"count","quorumValue":5,"votingMinAge":-1}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPut, base, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s, want 400", name, rec.Code, rec.Body)
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodGet, base, ""); !strings.Contains(rec.Body.String(), `"quorumKind":"none","quorumValue":0`) {
		t.Errorf("refused requests changed the assembly: %s", rec.Body)
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/assemblies/missing", `{"quorumKind":"count","quorumValue":5}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
	// Limits are inclusive.
	for _, body := range []string{`{"quorumKind":"percent","quorumValue":1}`, `{"quorumKind":"percent","quorumValue":100}`,
		`{"quorumKind":"count","quorumValue":1}`, `{"quorumKind":"count","quorumValue":100000}`} {
		if rec := at.call(openapi.ADMIN, http.MethodPut, base, body); rec.Code != http.StatusOK {
			t.Errorf("%s: %d %s", body, rec.Code, rec.Body)
		}
	}

	lockClub(t, at.conn)
	if rec := at.call(openapi.ADMIN, http.MethodPut, base, `{"quorumKind":"count","quorumValue":3}`); rec.Code != http.StatusForbidden {
		t.Errorf("without write permission: %d, want 403", rec.Code)
	}
}
