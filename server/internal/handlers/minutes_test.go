package handlers

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

func (at *assemblyTest) minutes(role openapi.AppRole, eventID, lang string) *httptest.ResponseRecorder {
	at.t.Helper()
	token, err := auth.NewToken("user@example.org", role, "test-secret")
	if err != nil {
		at.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v2/assemblies/"+eventID+"/minutes", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	rec := httptest.NewRecorder()
	at.router.ServeHTTP(rec, req)
	return rec
}

func (at *assemblyTest) setClubName() {
	at.t.Helper()
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"TV Musterstadt e.V."}`); rec.Code != http.StatusOK {
		at.t.Fatalf("set club name: %d %s", rec.Code, rec.Body)
	}
}

// Every role that may read the assembly gets the minutes as PDF in its
// language: attendance and quorum as counted for GET .../quorum, the
// resolutions under their agenda items, headed by the club name and never
// cached.
func TestAssemblyMinutes(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	// Entitled to vote: 1, 3, 5. Under age: 2. Left before: 4. No birthday: 6.
	at.addVoters()
	if rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/assemblies/"+id, `{"quorumKind":"count","quorumValue":2}`); rec.Code != http.StatusOK {
		t.Fatalf("set quorum: %d %s", rec.Code, rec.Body)
	}
	at.agendaItem(id, "Begrüßung")
	item := at.agendaItem(id, "Entlastung")
	if rec := at.call(openapi.SECRETARY, http.MethodPost, "/api/v2/assemblies/"+id+"/agenda-items/"+item+"/resolutions",
		resolutionBody(2, 0, 1, "adopted")); rec.Code != http.StatusCreated {
		t.Fatalf("create resolution: %d %s", rec.Code, rec.Body)
	}
	at.record(id, `"present"`, 1, 2, 3, 6)

	// Without a club name for printouts the minutes would name no club.
	if rec := at.minutes(openapi.ADMIN, id, "de"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CLUB_NAME_MISSING") {
		t.Fatalf("without club name: %d %s", rec.Code, rec.Body)
	}
	at.setClubName()

	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		rec := at.minutes(role, id, "de-DE,de;q=0.9")
		body := rec.Body.String()
		if rec.Code != http.StatusOK || !strings.HasPrefix(body, "%PDF-") {
			t.Fatalf("%s: %d %s", role, rec.Code, body)
		}
		if got := rec.Header().Get("Content-Type"); got != "application/pdf" {
			t.Errorf("Content-Type = %q", got)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("Cache-Control = %q", got)
		}
		if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="minutes-2026-03-20.pdf"` {
			t.Errorf("Content-Disposition = %q", got)
		}
		for _, want := range []string{
			"(TV Musterstadt e.V.) Tj", "Protokoll der Mitgliederversammlung", "(Jahreshauptversammlung) Tj",
			"(Uhrzeit: 19:00 Uhr) Tj", "(Ort: Vereinsheim) Tj", "(Stimmberechtigte Mitglieder: 3) Tj", "(Anwesend: 4) Tj",
			"(davon stimmberechtigt: 2) Tj", "Stimmrecht pr", "(Erforderlich: 2 anwesende Stimmberechtigte) Tj",
			"Die Versammlung ist beschlussf", "(TOP 1) Tj", "(TOP 2) Tj", "(Entlastung) Tj", "Kein Beschluss.",
			"(Der Vorstand wird entlastet.) Tj", "(Ja: 2, Nein: 0, Enthaltungen: 1) Tj", "(Ergebnis: angenommen) Tj",
			"(Versammlungsleitung) Tj",
		} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: PDF lacks %q", role, want)
			}
		}
	}
	if body := at.minutes(openapi.READONLY, id, "en").Body.String(); !strings.Contains(body, "Minutes of the general meeting") {
		t.Error("no English minutes")
	}
	if body := at.minutes(openapi.READONLY, id, "fr").Body.String(); !strings.Contains(body, "Secr") || !strings.Contains(body, "(Point 2) Tj") {
		t.Error("no French minutes")
	}

	// With a template the minutes carry all of it.
	saveTestTemplate(t, store.New(at.conn))
	styled := at.minutes(openapi.ADMIN, id, "de").Body.String()
	checkTemplatePDF(t, "minutes", styled, tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
	if strings.Contains(styled, "Musterstadt") {
		t.Error("minutes with template: config club name printed")
	}

	if rec := at.minutes(openapi.ADMIN, "missing", "de"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
	rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1))
	if rec := at.minutes(openapi.ADMIN, between(rec.Body.String(), `"id":"`, `"`), "de"); rec.Code != http.StatusNotFound {
		t.Errorf("minutes of a meeting: %d, want 404", rec.Code)
	}
}

// A device that may not read members.core gets 403; a failing read of the
// agenda, the attendance or the resolutions 500. None of them gets a PDF.
func TestAssemblyMinutesErrors(t *testing.T) {
	locked := newAssemblyTest(t)
	lockedID := locked.createAssembly()
	lockClub(t, locked.conn)
	if rec := locked.minutes(openapi.ADMIN, lockedID, "de"); rec.Code != http.StatusForbidden || strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("without read permission: %d", rec.Code)
	}

	for _, table := range []string{"assembly_agenda_items", "event_attendance", "assembly_resolutions"} {
		at := newAssemblyTest(t)
		id := at.createAssembly()
		at.setClubName()
		if _, err := at.conn.Exec(`DROP TABLE ` + table); err != nil {
			t.Fatal(err)
		}
		if rec := at.minutes(openapi.ADMIN, id, "de"); rec.Code != http.StatusInternalServerError || strings.HasPrefix(rec.Body.String(), "%PDF") {
			t.Errorf("without %s: %d %s", table, rec.Code, rec.Body)
		}
	}
}
