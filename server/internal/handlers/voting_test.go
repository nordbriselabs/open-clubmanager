package handlers

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

// addVoters creates members numbered 1 to 6 around the day of the test
// assembly (20 March 2026, minimum age 16 by default).
func (at *assemblyTest) addVoters() {
	at.t.Helper()
	for _, body := range []string{
		// Turns 16 on the day: may vote. Contact and bank data never reach the roll.
		`{"number":1,"firstName":"Tag","lastName":"Genau","birthday":"2010-03-20T00:00:00Z","email":"tag@example.org",` +
			`"iban":"DE02120300000000202051","accountHolder":"Tag Genau"}`,
		// Turns 16 a day later: may not vote.
		`{"number":2,"firstName":"Einen","lastName":"Tagzuspät","birthday":"2010-03-21T00:00:00Z"}`,
		// Joins on the day: member that day.
		`{"number":3,"firstName":"Neu","lastName":"Eintritt","birthday":"1980-01-01T00:00:00Z","entryDate":"2026-03-20T00:00:00Z"}`,
		// Left the day before: no member any more.
		`{"number":4,"firstName":"Alt","lastName":"Austritt","birthday":"1980-01-01T00:00:00Z","entryDate":"2000-01-01T00:00:00Z",` +
			`"exitDate":"2026-03-19T00:00:00Z"}`,
		// Leaves on the day: still a member that day.
		`{"number":5,"firstName":"Letzter","lastName":"Tag","birthday":"1980-01-01T00:00:00Z","entryDate":"2000-01-01T00:00:00Z",` +
			`"exitDate":"2026-03-20T00:00:00Z"}`,
		// No birthday: listed on its own.
		`{"number":6,"firstName":"Ohne","lastName":"Datum"}`,
	} {
		if rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/members", body); rec.Code != http.StatusCreated {
			at.t.Fatalf("create member: %d %s", rec.Code, rec.Body)
		}
	}
}

func rollNumbers(list []votingRollEntryJSON) []int {
	out := make([]int, len(list))
	for i, e := range list {
		out[i] = e.Number
	}
	return out
}

func TestVotingRollEndpoint(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	at.addVoters()
	path := "/api/v2/assemblies/" + id + "/voting-roll"

	// Every role that may read members.core gets the roll.
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		rec := at.call(role, http.MethodGet, path, "")
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", role, rec.Code, rec.Body)
		}
		var roll votingRollJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &roll); err != nil {
			t.Fatal(err)
		}
		if roll.Date != "2026-03-20" || roll.MinAge != 16 || roll.Underage != 1 ||
			!equalInts(rollNumbers(roll.Eligible), []int{3, 1, 5}) || !equalInts(rollNumbers(roll.WithoutBirthday), []int{6}) {
			t.Errorf("%s: roll = %+v", role, roll)
		}
		for _, leak := range []string{"example.org", "DE02", "birthday", "2010-03-20"} {
			if strings.Contains(rec.Body.String(), leak) {
				t.Errorf("%s: roll contains %q", role, leak)
			}
		}
	}

	// A higher minimum age changes the roll.
	if rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/assemblies/"+id, `{"votingMinAge":18}`); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"votingMinAge":18`) || !strings.Contains(rec.Body.String(), `"noticeDays":14`) {
		t.Fatalf("set minimum age: %d %s", rec.Code, rec.Body)
	}
	var roll votingRollJSON
	rec := at.call(openapi.READONLY, http.MethodGet, path, "")
	if err := json.Unmarshal(rec.Body.Bytes(), &roll); err != nil || roll.MinAge != 18 || !equalInts(rollNumbers(roll.Eligible), []int{3, 5}) {
		t.Errorf("roll at 18 = %+v, %v", roll, err)
	}

	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/missing/voting-roll", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
	meeting := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1))
	meetingID := between(meeting.Body.String(), `"id":"`, `"`)
	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/"+meetingID+"/voting-roll", ""); rec.Code != http.StatusNotFound {
		t.Errorf("roll of a meeting: %d, want 404", rec.Code)
	}
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestVotingRollDownload(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	at.addVoters()
	path := "/api/v2/assemblies/" + id + "/voting-roll/download"

	rec := at.call(openapi.TRAINER, http.MethodGet, path+"?format=csv", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("csv: %d %s", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="voting-roll-2026-03-20.csv"` {
		t.Errorf("Content-Disposition = %q", got)
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") {
		t.Errorf("headers = %v", rec.Header())
	}
	body := rec.Body.String()
	for _, want := range []string{"No.,Last name,First name,Right to vote,Signature", "1,Genau,Tag,yes,", "6,Datum,Ohne,check: no birthday,"} {
		if !strings.Contains(body, want) {
			t.Errorf("CSV lacks %q:\n%s", want, body)
		}
	}
	for _, leak := range []string{"example.org", "DE02", "Tagzuspät", "Austritt"} {
		if strings.Contains(body, leak) {
			t.Errorf("CSV contains %q", leak)
		}
	}

	book := readXLSXResponse(t, at.call(openapi.TRAINER, http.MethodGet, path+"?format=xlsx", ""), "voting-roll-2026-03-20.xlsx")
	if book.Sheet != "Voting roll" || len(book.Rows) < 2 {
		t.Fatalf("book = %+v", book)
	}
	if got, want := book.Rows[0], []string{"s:No.", "s:Last name", "s:First name", "s:Right to vote", "s:Signature"}; !slices.Equal(got, want) {
		t.Errorf("header = %v", got)
	}
	rows := fmt.Sprint(book.Rows)
	for _, want := range []string{"[i:1 s:Genau s:Tag s:yes]", "[i:6 s:Datum s:Ohne s:check: no birthday]"} {
		if !strings.Contains(rows, want) {
			t.Errorf("XLSX lacks %s:\n%s", want, rows)
		}
	}
	for _, leak := range []string{"example.org", "DE02", "Tagzuspät", "Austritt"} {
		if strings.Contains(rows, leak) {
			t.Errorf("XLSX contains %q", leak)
		}
	}

	req := at.call(openapi.ADMIN, http.MethodGet, path+"?format=pdf", "")
	if req.Code != http.StatusOK || !strings.HasPrefix(req.Body.String(), "%PDF") ||
		req.Header().Get("Content-Type") != "application/pdf" {
		t.Errorf("pdf: %d %v", req.Code, req.Header())
	}
	checkPlainPDF(t, "voting roll", req.Body.String())
	saveTestTemplate(t, store.New(at.conn))
	styled := at.call(openapi.ADMIN, http.MethodGet, path+"?format=pdf", "")
	if styled.Code != http.StatusOK {
		t.Fatalf("pdf with template: %d", styled.Code)
	}
	checkTemplatePDF(t, "voting roll", styled.Body.String(), tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
	if _, err := at.conn.Exec(`DELETE FROM print_template`); err != nil {
		t.Fatal(err)
	}

	for name, p := range map[string]string{
		"no format":      path,
		"unknown format": path + "?format=ods",
	} {
		if rec := at.call(openapi.ADMIN, http.MethodGet, p, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/missing/voting-roll/download?format=pdf", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
}

func TestVotingMinAgeUpdate(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	base := "/api/v2/assemblies/" + id

	if rec := at.call(openapi.ADMIN, http.MethodGet, base, ""); !strings.Contains(rec.Body.String(), `"votingMinAge":16`) {
		t.Errorf("default minimum age: %s", rec.Body)
	}
	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		if rec := at.call(role, http.MethodPut, base, `{"votingMinAge":18}`); rec.Code != http.StatusForbidden {
			t.Errorf("%s sets the minimum age: %d, want 403", role, rec.Code)
		}
	}
	for name, body := range map[string]string{
		"negative":         `{"votingMinAge":-1}`,
		"too high":         `{"votingMinAge":101}`,
		"not a number":     `{"votingMinAge":"18"}`,
		"invalid notice":   `{"votingMinAge":18,"noticeDays":400}`,
		"nothing to set":   `{}`,
		"null minimum age": `{"votingMinAge":null}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPut, base, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodGet, base, ""); !strings.Contains(rec.Body.String(), `"votingMinAge":16`) ||
		!strings.Contains(rec.Body.String(), `"noticeDays":14`) {
		t.Errorf("refused requests changed the assembly: %s", rec.Body)
	}
	rec := at.call(openapi.ADMIN, http.MethodPut, base, `{"votingMinAge":0,"noticeDays":21}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"votingMinAge":0`) || !strings.Contains(rec.Body.String(), `"noticeDays":21`) {
		t.Errorf("set both: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/assemblies/missing", `{"votingMinAge":18}`); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}

	lockClub(t, at.conn)
	if rec := at.call(openapi.ADMIN, http.MethodPut, base, `{"votingMinAge":18}`); rec.Code != http.StatusForbidden {
		t.Errorf("without write permission: %d, want 403", rec.Code)
	}
	if n := countRows(t, at.conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops written without permission", n)
	}
}
