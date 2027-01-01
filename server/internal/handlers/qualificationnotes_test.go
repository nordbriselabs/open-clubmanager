package handlers

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// notesAPI has a type "Clearance" that allows notes with four of them: two of
// Ada, one replaced by the other, one of Bea, who left the club, and one of
// Cleo, whose member row was deleted. All of them contain the word "secret".
// Further qualifications of it have no note, an empty one, or are deleted.
type notesAPI struct {
	*memberBankAPI
	typ, path string
	ada       string
	otherNote string   // qualification of another type with a note
	withNotes []string // in the order of the members
}

// noteRemoved is what the sync gets for a qualification whose note is removed.
var noteRemoved = jsonObject{"note": nil}

func newNotesAPI(t *testing.T) *notesAPI {
	t.Helper()
	b := newDonorTypeAPI(t)
	b.router.(chi.Router).Get(qualTypesPath+"/{id}/notes", func(w http.ResponseWriter, r *http.Request) {
		auth.Middleware(testJWTSecret)(http.HandlerFunc(b.api.ListQualificationNotes)).ServeHTTP(w, r)
	})
	n := &notesAPI{memberBankAPI: b}
	n.typ = n.newType("Clearance")
	n.path = qualTypesPath + "/" + n.typ
	other := n.newType("Trainer")
	n.ada, _ = b.member(1, "Ada")
	bea, _ := b.member(2, "Bea")
	cleo, _ := b.member(3, "Cleo")
	n.withNotes = []string{
		n.qualification(n.ada, n.typ, "2014-05-06", "secret 1"),
		n.qualification(n.ada, n.typ, "2024-05-06", "secret 2"),
		n.qualification(bea, n.typ, "2023-01-02", "secret 3"),
		n.qualification(cleo, n.typ, "2022-01-02", "secret 4"),
	}
	n.qualification(bea, n.typ, "2022-01-02", nil)
	n.qualification(bea, n.typ, "2021-01-02", "")
	deleted := n.qualification(n.ada, n.typ, "2020-01-02", "secret of a deleted one")
	n.otherNote = n.qualification(n.ada, other, "2024-05-06", "secret of another type")
	b.exec(`UPDATE member_qualifications SET deleted_at = '2024-06-07T00:00:00.000Z' WHERE id = ?`, deleted)
	b.exec(`UPDATE members SET exit_date = '2023-12-31T00:00:00.000Z' WHERE id = ?`, bea)
	b.exec(`UPDATE members SET deleted_at = '2024-06-07T00:00:00.000Z' WHERE id = ?`, cleo)
	b.clearOutbox()
	return n
}

func (n *notesAPI) newType(name string) string {
	n.t.Helper()
	return n.must(openapi.ADMIN, http.MethodPost, qualTypesPath, jsonObject{"name": name, "validityMonths": 48})["id"].(string)
}

func (n *notesAPI) qualification(member, typ, issued string, note any) string {
	n.t.Helper()
	return n.must(openapi.ADMIN, http.MethodPost, "/api/v2/members/"+member+"/qualifications",
		jsonObject{"typeId": typ, "issuedDate": issued, "note": note})["id"].(string)
}

// notes returns the version and the lines "member number, date, note" that the
// dialog gets.
func (n *notesAPI) notes() (version string, lines []string) {
	n.t.Helper()
	out := n.must(openapi.SECRETARY, http.MethodGet, n.path+"/notes", nil)
	lines = []string{}
	for _, e := range out["notes"].([]any) {
		e := e.(jsonObject)
		m := e["member"].(jsonObject)
		lines = append(lines, fmt.Sprintf("%v %v, %v, %v", m["firstName"], m["number"], e["issuedDate"], e["note"]))
	}
	return out["version"].(string), lines
}

// stored returns every type and qualification with all columns.
func (n *notesAPI) stored() string {
	n.t.Helper()
	var out []string
	for _, table := range []string{"qualification_types", "member_qualifications"} {
		rows, err := n.conn.Query(`SELECT id FROM ` + table + ` ORDER BY id`)
		if err != nil {
			n.t.Fatal(err)
		}
		var ids []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				n.t.Fatal(err)
			}
			ids = append(ids, id)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			n.t.Fatal(err)
		}
		for _, id := range ids {
			out = append(out, n.storedRow(table, id))
		}
	}
	return strings.Join(out, "\n")
}

// refused sends an update that must be refused with status and code. Nothing of
// it is saved, and the answer contains no note.
func (n *notesAPI) refused(body jsonObject, status int, code string) {
	n.t.Helper()
	n.clearOutbox()
	before := n.stored()
	rec := n.send(openapi.ADMIN, http.MethodPut, n.path, body)
	if got := errorCode(n.t, rec.Body.String()); rec.Code != status || got != code {
		n.t.Errorf("%v: %d %s, want %d %s", body, rec.Code, rec.Body, status, code)
	}
	if strings.Contains(rec.Body.String(), "secret") {
		n.t.Errorf("%v: the answer contains a note: %s", body, rec.Body)
	}
	if after := n.stored(); after != before {
		n.t.Errorf("%v: stored\n%s\nwant\n%s", body, after, before)
	}
	n.wantChanges(fmt.Sprint(body))
}

// storedNotes returns the number of notes the list of types reports, nil for none.
func (n *notesAPI) storedNotes() any {
	n.t.Helper()
	var list []jsonObject
	if err := json.Unmarshal(n.send(openapi.ADMIN, http.MethodGet, qualTypesPath, nil).Body.Bytes(), &list); err != nil {
		n.t.Fatal(err)
	}
	i := slices.IndexFunc(list, func(t jsonObject) bool { return t["id"] == n.typ })
	return list[i]["storedNotes"]
}

// All notes of a type are listed, also those the overview does not show.
func TestQualificationNotesOfAType(t *testing.T) {
	n := newNotesAPI(t)
	want := []string{"Ada 1, 2014-05-06, secret 1", "Ada 1, 2024-05-06, secret 2", "Bea 2, 2023-01-02, secret 3", "Cleo 3, 2022-01-02, secret 4"}
	if _, got := n.notes(); !slices.Equal(got, want) {
		t.Errorf("notes = %q, want %q", got, want)
	}
	if got := n.storedNotes(); got != nil {
		t.Errorf("stored notes of a type that allows them = %v, want none reported", got)
	}
	if rec := n.send(openapi.ADMIN, http.MethodGet, qualTypesPath+"/unknown/notes", nil); rec.Code != http.StatusNotFound {
		t.Errorf("unknown type: %d, want 404", rec.Code)
	}

	// Values another device stored that cannot be read do not hide a note.
	n.exec(`UPDATE member_qualifications SET issued_date = 'soon', note = 17 WHERE id = ?`, n.withNotes[0])
	n.exec(`UPDATE members SET number = 'one' WHERE id = ?`, n.ada)
	if _, got := n.notes(); !slices.Contains(got, "Ada 0, <nil>, 17") || len(got) != len(want) {
		t.Errorf("notes with unreadable values = %q", got)
	}
}

// A type with notes does not become "inspection date only" before somebody
// decided about the notes.
func TestInspectionOnlyNeedsDecisionAboutNotes(t *testing.T) {
	n := newNotesAPI(t)
	n.refused(jsonObject{"inspectionOnly": true}, http.StatusConflict, codeQualificationNotesUndecided)
	n.refused(jsonObject{"inspectionOnly": true, "name": "Certificate", "validityMonths": 60}, http.StatusConflict, codeQualificationNotesUndecided)

	version, _ := n.notes()
	for _, body := range []jsonObject{
		{"existingNotes": nil}, {"existingNotes": ""}, {"existingNotes": "drop"}, {"existingNotes": "remove"},
		{"existingNotes": "remove", "notesVersion": ""}, {"existingNotes": "remove", "notesVersion": nil},
		{"existingNotes": "remove", "notesVersion": version, "inspectionOnly": false},
	} {
		if _, set := body["inspectionOnly"]; !set {
			body["inspectionOnly"] = true
		}
		n.refused(body, http.StatusBadRequest, "")
	}

	// Other fields and types without notes need no decision.
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"name": "Certificate", "validityMonths": 60, "inspectionOnly": false})
	free := n.newType("First aid")
	n.qualification(n.ada, free, "2024-05-06", nil)
	n.must(openapi.ADMIN, http.MethodPut, qualTypesPath+"/"+free, jsonObject{"inspectionOnly": true})
}

// Keeping the notes changes only the type. They stay reported and can be
// removed later; changing the type otherwise never asks again.
func TestInspectionOnlyKeepsNotes(t *testing.T) {
	n := newNotesAPI(t)
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"inspectionOnly": true, "existingNotes": "keep"})
	n.wantChanges("keep", jsonObject{"inspection_only": 1.0})
	if got := n.storedNotes(); got != 4.0 {
		t.Errorf("stored notes = %v, want 4", got)
	}
	n.clearOutbox()
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"name": "Certificate", "validityMonths": 60, "inspectionOnly": true})
	n.wantChanges("other fields", jsonObject{"name": "Certificate", "validity_months": 60.0})

	n.clearOutbox()
	version, _ := n.notes()
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"existingNotes": "remove", "notesVersion": version})
	n.wantChanges("remove later", noteRemoved, noteRemoved, noteRemoved, noteRemoved)
	if got := n.storedNotes(); got != nil {
		t.Errorf("stored notes after removing them = %v, want none", got)
	}
}

// Removing changes the type and only the notes of it; the qualifications stay.
func TestInspectionOnlyRemovesNotes(t *testing.T) {
	n := newNotesAPI(t)
	version, _ := n.notes()
	const rest = `SELECT COUNT(*) FROM member_qualifications WHERE deleted_at IS NULL AND expiry_date IS NOT NULL`
	before := countIn(t, n.conn, rest)
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"name": "Certificate", "inspectionOnly": true, "existingNotes": "remove", "notesVersion": version})
	n.wantChanges("remove", jsonObject{"name": "Certificate", "inspection_only": 1.0}, noteRemoved, noteRemoved, noteRemoved, noteRemoved)
	for _, id := range n.withNotes {
		if row := n.storedRow("member_qualifications", id); strings.Contains(row, "secret") {
			t.Errorf("the note is still stored: %s", row)
		}
	}
	if row := n.storedRow("member_qualifications", n.otherNote); !strings.Contains(row, "secret of another type") {
		t.Errorf("the note of another type is gone: %s", row)
	}
	if after := countIn(t, n.conn, rest); after != before {
		t.Errorf("%d qualifications, want %d", after, before)
	}
	if _, lines := n.notes(); len(lines) != 0 {
		t.Errorf("notes after removing them = %q", lines)
	}
}

// Only the notes that were shown are removed.
func TestInspectionOnlyRemovesOnlyShownNotes(t *testing.T) {
	remove := func(version string) jsonObject {
		return jsonObject{"inspectionOnly": true, "name": "Certificate", "existingNotes": "remove", "notesVersion": version}
	}
	for what, change := range map[string]string{
		"new note":     `UPDATE member_qualifications SET note = 'secret 5' WHERE note IS NULL`,
		"changed note": `UPDATE member_qualifications SET note = 'secret 5' WHERE note = 'secret 1'`,
		"moved note":   `UPDATE member_qualifications SET note = CASE note WHEN 'secret 1' THEN 'secret 2' ELSE 'secret 1' END WHERE note IN ('secret 1', 'secret 2')`,
	} {
		t.Run(what, func(t *testing.T) {
			n := newNotesAPI(t)
			version, _ := n.notes()
			n.exec(change)
			n.refused(remove(version), http.StatusConflict, codeQualificationNotesChanged)
			version, _ = n.notes()
			n.must(openapi.ADMIN, http.MethodPut, n.path, remove(version))
		})
	}
	t.Run("while the request waits", func(t *testing.T) {
		n := newNotesAPI(t)
		version, _ := n.notes()
		rec := n.putDuring(`UPDATE member_qualifications SET note = 'secret 5' WHERE note IS NULL`, n.path, remove(version))
		if rec.Code != http.StatusConflict || errorCode(t, rec.Body.String()) != codeQualificationNotesChanged {
			t.Errorf("%d %s, want 409", rec.Code, rec.Body)
		}
		if _, lines := n.notes(); len(lines) != 5 {
			t.Errorf("notes = %q, want all 5", lines)
		}
		n.wantChanges("refused")
	})
	t.Run("type allows notes again", func(t *testing.T) {
		n := newNotesAPI(t)
		version, _ := n.notes()
		n.refused(jsonObject{"existingNotes": "remove", "notesVersion": version}, http.StatusConflict, codeQualificationNotesChanged)
	})
}

// If a note cannot be removed, the type and the other notes stay as they were,
// and no note gets into the log.
func TestInspectionOnlyRemoveFails(t *testing.T) {
	n := newNotesAPI(t)
	version, _ := n.notes()
	n.exec(`CREATE TRIGGER broken BEFORE UPDATE OF note ON member_qualifications WHEN OLD.note = 'secret 3' BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	var logged bytes.Buffer
	old := log.Writer()
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(old) })
	n.refused(jsonObject{"name": "Certificate", "inspectionOnly": true, "existingNotes": "remove", "notesVersion": version}, http.StatusInternalServerError, "")
	if !strings.Contains(logged.String(), "broken") || strings.Contains(logged.String(), "secret") {
		t.Errorf("log = %q, want the error without a note", logged.String())
	}
}

// Only who may change qualifications sees the notes and decides about them.
func TestQualificationNotesAccess(t *testing.T) {
	n := newNotesAPI(t)
	version, _ := n.notes()
	for _, role := range allAppRoles {
		want := http.StatusForbidden
		if role == openapi.ADMIN || role == openapi.SECRETARY {
			want = http.StatusOK
		}
		if rec := n.send(role, http.MethodGet, n.path+"/notes", nil); rec.Code != want {
			t.Errorf("%s reads the notes: %d, want %d", role, rec.Code, want)
		}
		if want == http.StatusOK {
			continue
		}
		rec := n.send(role, http.MethodPut, n.path, jsonObject{"inspectionOnly": true, "existingNotes": "remove", "notesVersion": version})
		if rec.Code != want {
			t.Errorf("%s removes the notes: %d, want %d", role, rec.Code, want)
		}
	}
	n.wantChanges("refused")
}

// An inspectionOnly of another device that cannot be read counts as yes: its
// notes are reported and can be removed without replacing the value.
func TestNotesOfTypeWithUnreadableInspectionOnly(t *testing.T) {
	n := newNotesAPI(t)
	n.exec(`UPDATE qualification_types SET inspection_only = 'maybe' WHERE id = ?`, n.typ)
	if got := n.storedNotes(); got != 4.0 {
		t.Errorf("stored notes = %v, want 4", got)
	}
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"inspectionOnly": true})
	n.wantChanges("no decision needed")
	version, _ := n.notes()
	n.must(openapi.ADMIN, http.MethodPut, n.path, jsonObject{"existingNotes": "remove", "notesVersion": version})
	n.wantChanges("remove", noteRemoved, noteRemoved, noteRemoved, noteRemoved)
}

// A sync never removes a note: neither the switch of another device nor a note
// that arrives after it, not even when other notes were removed meanwhile. Both
// devices report what is left.
func TestInspectionOnlyAcrossDevices(t *testing.T) {
	p := newBoardPair(t)
	devices := map[string]*boardDevice{"admin": p.admin, "other": p.other}
	for _, d := range devices {
		r := d.h.(chi.Router)
		r.Group(func(r chi.Router) {
			r.Use(auth.Middleware("test-secret"))
			r.Get(qualTypesPath, d.api.ListQualificationTypes)
			r.Post(qualTypesPath, d.api.CreateQualificationType)
			r.Put(qualTypesPath+"/{id}", d.api.UpdateQualificationType)
			r.Get(qualTypesPath+"/{id}/notes", d.api.ListQualificationNotes)
			r.Post("/api/v2/members/{id}/qualifications", d.api.CreateQualification)
		})
	}
	id := func(raw []byte) string {
		t.Helper()
		var out struct{ ID string }
		if err := json.Unmarshal(raw, &out); err != nil {
			t.Fatal(err)
		}
		return out.ID
	}
	member := id(p.admin.must(http.StatusCreated, http.MethodPost, "members", jsonObject{"number": 1, "firstName": "Ada", "lastName": "Test"}))
	typ := id(p.admin.must(http.StatusCreated, http.MethodPost, "qualification-types", jsonObject{"name": "Clearance"}))
	addNote := func(d *boardDevice, issued, note string) {
		t.Helper()
		d.must(http.StatusCreated, http.MethodPost, "members/"+member+"/qualifications", jsonObject{"typeId": typ, "issuedDate": issued, "note": note})
	}
	want := func(what string, notes int) {
		t.Helper()
		for name, d := range devices {
			if got := d.count(`SELECT COUNT(*) FROM member_qualifications WHERE note IS NOT NULL`); got != notes {
				t.Errorf("%s: %s has %d notes, want %d", what, name, got, notes)
			}
			var types []struct {
				InspectionOnly bool
				StoredNotes    int
			}
			if err := json.Unmarshal(d.must(http.StatusOK, http.MethodGet, "qualification-types", nil), &types); err != nil {
				t.Fatal(err)
			}
			if len(types) != 1 || !types[0].InspectionOnly || types[0].StoredNotes != notes {
				t.Errorf("%s: %s lists %+v, want %d notes of an inspection-only type", what, name, types, notes)
			}
		}
	}

	addNote(p.admin, "2019-05-06", "first")
	addNote(p.admin, "2024-05-06", "second")
	p.sync()
	p.other.must(http.StatusOK, http.MethodPut, "qualification-types/"+typ, jsonObject{"inspectionOnly": true, "existingNotes": "keep"})
	addNote(p.admin, "2025-05-06", "written before the switch arrived")
	p.sync()
	want("switched", 3)

	// Another switch back and forth on one device, with a note on the other.
	p.admin.must(http.StatusOK, http.MethodPut, "qualification-types/"+typ, jsonObject{"inspectionOnly": false})
	p.sync()
	addNote(p.admin, "2026-05-06", "unsent while the others are removed")
	var shown struct{ Version string }
	if err := json.Unmarshal(p.other.must(http.StatusOK, http.MethodGet, "qualification-types/"+typ+"/notes", nil), &shown); err != nil {
		t.Fatal(err)
	}
	p.other.must(http.StatusOK, http.MethodPut, "qualification-types/"+typ, jsonObject{"inspectionOnly": true, "existingNotes": "remove", "notesVersion": shown.Version})
	p.sync()
	want("removed on the other device", 1)
}
