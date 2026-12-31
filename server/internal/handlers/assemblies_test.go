package handlers

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

type assemblyTest struct {
	t      *testing.T
	conn   *sql.DB
	router http.Handler
}

// newAssemblyTest serves the generated routes as in main (JWT and
// ScopeGuard) and the assembly routes behind the JWT middleware.
func newAssemblyTest(t *testing.T) *assemblyTest {
	t.Helper()
	conn, err := dbpkg.Open(context.Background(), filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	t.Setenv("SERVER_CONFIG_FILE", filepath.Join(t.TempDir(), "config.json"))

	const secret = "test-secret"
	api := New(&config.Config{JWTSecret: secret}, conn)
	router := chi.NewRouter()
	openapi.HandlerWithOptions(api, openapi.ChiServerOptions{BaseURL: "/api/v2", BaseRouter: router,
		Middlewares: []openapi.MiddlewareFunc{api.ScopeGuard, auth.Middleware(secret)}})
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(secret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get("/api/v2/assemblies", wrap(api.ListAssemblies))
	router.Get("/api/v2/assemblies/{eventId}", wrap(api.GetAssembly))
	router.Put("/api/v2/assemblies/{eventId}", wrap(api.UpdateAssembly))
	router.Post("/api/v2/assemblies/{eventId}/agenda-items", wrap(api.CreateAgendaItem))
	router.Put("/api/v2/assemblies/{eventId}/agenda-items/{itemId}", wrap(api.UpdateAgendaItem))
	router.Delete("/api/v2/assemblies/{eventId}/agenda-items/{itemId}", wrap(api.DeleteAgendaItem))
	router.Put("/api/v2/assemblies/{eventId}/agenda-order", wrap(api.ReorderAgenda))
	router.Get("/api/v2/assemblies/{eventId}/voting-roll", wrap(api.GetVotingRoll))
	router.Get("/api/v2/assemblies/{eventId}/voting-roll/download", wrap(api.DownloadVotingRoll))
	router.Get("/api/v2/assemblies/{eventId}/invitation", wrap(api.AssemblyInvitation))
	router.Get("/api/v2/assemblies/{eventId}/minutes", wrap(api.AssemblyMinutes))
	router.Get("/api/v2/assemblies/{eventId}/resolutions", wrap(api.ListResolutions))
	router.Post("/api/v2/assemblies/{eventId}/agenda-items/{itemId}/resolutions", wrap(api.CreateResolution))
	router.Put("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}", wrap(api.UpdateResolution))
	router.Delete("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}", wrap(api.DeleteResolution))
	router.Post("/api/v2/assemblies/{eventId}/resolutions/{resolutionId}/apply-election", wrap(api.ApplyElection))
	router.Get("/api/v2/assemblies/{eventId}/quorum", wrap(api.GetQuorum))
	router.Put("/api/v2/attendance/sheet", wrap(api.SetAttendance))
	return &assemblyTest{t: t, conn: conn, router: router}
}

func (at *assemblyTest) call(role openapi.AppRole, method, path, body string) *httptest.ResponseRecorder {
	at.t.Helper()
	token, err := auth.NewToken("user@example.org", role, "test-secret")
	if err != nil {
		at.t.Fatal(err)
	}
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	at.router.ServeHTTP(rec, req)
	return rec
}

const assemblyEventBody = `{"title":"Jahreshauptversammlung","category":"assembly","start":"2026-03-20T18:00:00Z",
	"end":"2026-03-20T20:00:00Z","timeZone":"Europe/Berlin","location":"Vereinsheim"}`

func (at *assemblyTest) createAssembly() string {
	at.t.Helper()
	rec := at.call(openapi.SECRETARY, http.MethodPost, "/api/v2/events", assemblyEventBody)
	if rec.Code != http.StatusCreated {
		at.t.Fatalf("create assembly event: %d %s", rec.Code, rec.Body)
	}
	return between(rec.Body.String(), `"id":"`, `"`)
}

// Only administrators and secretaries may create, change or delete an
// assembly event; an assembly never recurs.
func TestAssemblyEventRights(t *testing.T) {
	at := newAssemblyTest(t)
	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.READONLY, openapi.TRAINER} {
		if rec := at.call(role, http.MethodPost, "/api/v2/events", assemblyEventBody); rec.Code != http.StatusForbidden {
			t.Errorf("%s may create an assembly: %d", role, rec.Code)
		}
	}
	if n := countRows(t, at.conn, "events"); n != 0 {
		t.Errorf("%d events written by refused requests", n)
	}
	recurring := strings.Replace(assemblyEventBody, `"location"`, `"recurrence":"weekly","location"`, 1)
	if rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", recurring); rec.Code != http.StatusBadRequest {
		t.Errorf("recurring assembly: %d, want 400", rec.Code)
	}

	id := at.createAssembly()
	meeting := strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1)
	// The treasurer may edit events, but not an assembly, nor turn one into
	// another category or delete it.
	if rec := at.call(openapi.TREASURER, http.MethodPut, "/api/v2/events/"+id, meeting); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer may change an assembly: %d", rec.Code)
	}
	if rec := at.call(openapi.TREASURER, http.MethodDelete, "/api/v2/events/"+id, ""); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer may delete an assembly: %d", rec.Code)
	}
	if rec := at.call(openapi.TREASURER, http.MethodPost, "/api/v2/events/"+id+"/exceptions", `{"date":"2026-03-20"}`); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer may exclude an assembly: %d", rec.Code)
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/events/"+id, recurring); rec.Code != http.StatusBadRequest {
		t.Errorf("assembly made recurring: %d, want 400", rec.Code)
	}

	// A meeting the treasurer may change, but not turn into an assembly.
	rec := at.call(openapi.TREASURER, http.MethodPost, "/api/v2/events", meeting)
	if rec.Code != http.StatusCreated {
		t.Fatalf("treasurer creates meeting: %d %s", rec.Code, rec.Body)
	}
	meetingID := between(rec.Body.String(), `"id":"`, `"`)
	if rec := at.call(openapi.TREASURER, http.MethodPut, "/api/v2/events/"+meetingID, assemblyEventBody); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer may turn a meeting into an assembly: %d", rec.Code)
	}
	if rec := at.call(openapi.TREASURER, http.MethodPut, "/api/v2/events/"+meetingID, meeting); rec.Code != http.StatusOK {
		t.Errorf("treasurer saves meeting: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.TREASURER, http.MethodDelete, "/api/v2/events/"+meetingID, ""); rec.Code != http.StatusNoContent {
		t.Errorf("treasurer deletes meeting: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/events/"+id, assemblyEventBody); rec.Code != http.StatusOK {
		t.Errorf("secretary saves assembly: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.ADMIN, http.MethodDelete, "/api/v2/events/"+id, ""); rec.Code != http.StatusNoContent {
		t.Errorf("admin deletes assembly: %d %s", rec.Code, rec.Body)
	}
}

func TestAssemblyAgendaEndpoints(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	base := "/api/v2/assemblies/" + id

	// Every role that may read members.core sees the assembly.
	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		rec := at.call(role, http.MethodGet, "/api/v2/assemblies", "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"eventId":"`+id+`"`) {
			t.Errorf("%s lists: %d %s", role, rec.Code, rec.Body)
		}
		rec = at.call(role, http.MethodGet, base, "")
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"noticeDays":14`) ||
			!strings.Contains(rec.Body.String(), `"agenda":[]`) || !strings.Contains(rec.Body.String(), `"location":"Vereinsheim"`) {
			t.Errorf("%s gets: %d %s", role, rec.Code, rec.Body)
		}
	}
	if rec := at.call(openapi.ADMIN, http.MethodGet, "/api/v2/assemblies/missing", ""); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}

	// Only administrators and secretaries write.
	for _, role := range []openapi.AppRole{openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		for _, req := range []struct{ method, path, body string }{
			{http.MethodPut, base, `{"noticeDays":21}`},
			{http.MethodPost, base + "/agenda-items", `{"title":"Begrüßung"}`},
		} {
			if rec := at.call(role, req.method, req.path, req.body); rec.Code != http.StatusForbidden {
				t.Errorf("%s %s %s: %d, want 403", role, req.method, req.path, rec.Code)
			}
		}
	}

	for name, body := range map[string]string{
		"invalid json":  `{`,
		"no title":      `{"title":"  "}`,
		"long title":    `{"title":"` + strings.Repeat("x", 201) + `"}`,
		"long text":     `{"title":"x","description":"` + strings.Repeat("x", 5001) + `"}`,
		"unknown field": `{"title":"x","position":3}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPost, base+"/agenda-items", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	for name, body := range map[string]string{
		"invalid json": `{`,
		"negative":     `{"noticeDays":-1}`,
		"too long":     `{"noticeDays":366}`,
		"missing":      `{}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPut, base, body); rec.Code != http.StatusBadRequest {
			t.Errorf("notice days %s: %d, want 400", name, rec.Code)
		}
	}
	if n := countRows(t, at.conn, "assembly_agenda_items"); n != 0 {
		t.Errorf("%d agenda items written by refused requests", n)
	}

	rec := at.call(openapi.SECRETARY, http.MethodPut, base, `{"noticeDays":21}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"noticeDays":21`) {
		t.Errorf("set notice days: %d %s", rec.Code, rec.Body)
	}

	var ids []string
	for _, title := range []string{"Begrüßung", "Berichte", "Wahlen"} {
		rec := at.call(openapi.ADMIN, http.MethodPost, base+"/agenda-items", `{"title":" `+title+` ","description":"Text"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("create item: %d %s", rec.Code, rec.Body)
		}
		var item agendaItemJSON
		if err := json.Unmarshal(rec.Body.Bytes(), &item); err != nil {
			t.Fatal(err)
		}
		if item.Title != title || item.Description == nil || *item.Description != "Text" || item.Position != len(ids)+1 {
			t.Errorf("created item = %+v", item)
		}
		ids = append(ids, item.ID)
	}

	rec = at.call(openapi.SECRETARY, http.MethodPut, base+"/agenda-items/"+ids[1], `{"title":"Berichte des Vorstands"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"title":"Berichte des Vorstands"`) ||
		!strings.Contains(rec.Body.String(), `"description":"Text"`) {
		t.Errorf("update item: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.TREASURER, http.MethodPut, base+"/agenda-items/"+ids[1], `{"title":"x"}`); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer updates item: %d", rec.Code)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPut, base+"/agenda-items/missing", `{"title":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("update unknown item: %d", rec.Code)
	}

	order := `{"itemIds":["` + ids[2] + `","` + ids[0] + `","` + ids[1] + `"]}`
	if rec := at.call(openapi.TREASURER, http.MethodPut, base+"/agenda-order", order); rec.Code != http.StatusForbidden {
		t.Errorf("treasurer reorders: %d", rec.Code)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPut, base+"/agenda-order", `{"itemIds":["`+ids[0]+`"]}`); rec.Code != http.StatusConflict ||
		!strings.Contains(rec.Body.String(), "AGENDA_CHANGED") {
		t.Errorf("stale reorder: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodPut, base+"/agenda-order", `{"itemIds":"x"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("malformed reorder: %d", rec.Code)
	}
	rec = at.call(openapi.SECRETARY, http.MethodPut, base+"/agenda-order", order)
	var got assemblyJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); rec.Code != http.StatusOK || err != nil {
		t.Fatalf("reorder: %d %s", rec.Code, rec.Body)
	}
	if len(got.Agenda) != 3 || got.Agenda[0].ID != ids[2] || got.Agenda[1].ID != ids[0] || got.Agenda[2].ID != ids[1] {
		t.Errorf("order after reorder: %+v", got.Agenda)
	}

	if rec := at.call(openapi.READONLY, http.MethodDelete, base+"/agenda-items/"+ids[0], ""); rec.Code != http.StatusForbidden {
		t.Errorf("read-only deletes item: %d", rec.Code)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodDelete, base+"/agenda-items/"+ids[0], ""); rec.Code != http.StatusNoContent {
		t.Errorf("delete item: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.SECRETARY, http.MethodDelete, base+"/agenda-items/"+ids[0], ""); rec.Code != http.StatusNotFound {
		t.Errorf("delete item twice: %d", rec.Code)
	}

	// The agenda of an event that is no assembly cannot be written.
	rec = at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1))
	meetingID := between(rec.Body.String(), `"id":"`, `"`)
	if rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/assemblies/"+meetingID+"/agenda-items", `{"title":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("agenda of a meeting: %d, want 404", rec.Code)
	}
}

// Agenda limits count characters like the UI (maxLength), not bytes:
// umlauts take two bytes each in UTF-8.
func TestAgendaLimitsCountCharacters(t *testing.T) {
	at := newAssemblyTest(t)
	items := "/api/v2/assemblies/" + at.createAssembly() + "/agenda-items"
	for name, body := range map[string]string{
		"title over limit": `{"title":"` + strings.Repeat("ä", 201) + `"}`,
		"text over limit":  `{"title":"x","description":"` + strings.Repeat("ü", 5001) + `"}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPost, items, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", name, rec.Code)
		}
	}
	if n := countRows(t, at.conn, "assembly_agenda_items"); n != 0 {
		t.Errorf("%d agenda items written by refused requests", n)
	}
	for name, body := range map[string]string{
		"title at limit": `{"title":"` + strings.Repeat("ä", 200) + `"}`,
		"text at limit":  `{"title":"x","description":"` + strings.Repeat("ü", 5000) + `"}`,
	} {
		if rec := at.call(openapi.SECRETARY, http.MethodPost, items, body); rec.Code != http.StatusCreated {
			t.Errorf("%s: %d %s, want 201", name, rec.Code, rec.Body)
		}
	}
}

// Without write permission on members.core in the club, even an
// administrator gets 403 and nothing is written.
func TestAssemblyWritesNeedScope(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	lockClub(t, at.conn)
	base := "/api/v2/assemblies/" + id
	for _, req := range []struct{ method, path, body string }{
		{http.MethodPut, base, `{"noticeDays":21}`},
		{http.MethodPost, base + "/agenda-items", `{"title":"Begrüßung"}`},
		{http.MethodPut, base + "/agenda-order", `{"itemIds":[]}`},
		{http.MethodPut, base + "/agenda-items/x", `{"title":"x"}`},
		{http.MethodDelete, base + "/agenda-items/x", ""},
	} {
		if rec := at.call(openapi.ADMIN, req.method, req.path, req.body); rec.Code != http.StatusForbidden {
			t.Errorf("%s %s: %d, want 403", req.method, req.path, rec.Code)
		}
	}
	if n := countRows(t, at.conn, "sync_outbox"); n != 0 {
		t.Errorf("%d ops written without permission", n)
	}
}

func (at *assemblyTest) invitation(role openapi.AppRole, eventID, lang string) *httptest.ResponseRecorder {
	at.t.Helper()
	token, err := auth.NewToken("user@example.org", role, "test-secret")
	if err != nil {
		at.t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, "/api/v2/assemblies/"+eventID+"/invitation", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if lang != "" {
		req.Header.Set("Accept-Language", lang)
	}
	rec := httptest.NewRecorder()
	at.router.ServeHTTP(rec, req)
	return rec
}

// Every role that may read the assembly gets the invitation as PDF in its
// language, headed by the club name and never cached.
func TestAssemblyInvitation(t *testing.T) {
	at := newAssemblyTest(t)
	id := at.createAssembly()
	if rec := at.call(openapi.ADMIN, http.MethodPost, "/api/v2/assemblies/"+id+"/agenda-items", `{"title":"Wahlen"}`); rec.Code != http.StatusCreated {
		t.Fatalf("create item: %d %s", rec.Code, rec.Body)
	}

	// Without a club name for printouts the invitation would have no sender.
	rec := at.invitation(openapi.ADMIN, id, "de")
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CLUB_NAME_MISSING") {
		t.Fatalf("without club name: %d %s", rec.Code, rec.Body)
	}
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"TV Musterstadt e.V."}`); rec.Code != http.StatusOK {
		t.Fatalf("set club name: %d %s", rec.Code, rec.Body)
	}

	for _, role := range []openapi.AppRole{openapi.ADMIN, openapi.SECRETARY, openapi.TREASURER, openapi.TRAINER, openapi.READONLY} {
		rec := at.invitation(role, id, "de-DE,de;q=0.9")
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
		if got := rec.Header().Get("Content-Disposition"); got != `attachment; filename="invitation-2026-03-20.pdf"` {
			t.Errorf("Content-Disposition = %q", got)
		}
		for _, want := range []string{"(TV Musterstadt e.V.) Tj", "Einladung zur Mitgliederversammlung", "(TOP 1) Tj", "(Wahlen) Tj", "Uhrzeit: 19:00 Uhr"} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: PDF lacks %q", role, want)
			}
		}
	}
	if body := at.invitation(openapi.READONLY, id, "en").Body.String(); !strings.Contains(body, "Invitation to the general meeting") {
		t.Error("no English invitation")
	}
	if body := at.invitation(openapi.READONLY, id, "fr").Body.String(); !strings.Contains(body, "Ordre du jour") {
		t.Error("no French invitation")
	}

	// Without a template the invitation is plain; with one it carries all of
	// it, and the template's club name replaces the one of printClubName.
	checkPlainPDF(t, "invitation", at.invitation(openapi.ADMIN, id, "de").Body.String())
	saveTestTemplate(t, store.New(at.conn))
	styled := at.invitation(openapi.ADMIN, id, "de").Body.String()
	checkTemplatePDF(t, "invitation", styled, tplClubName, tplFooter, tplLogo, tplAccent, tplFont)
	if strings.Contains(styled, "Musterstadt") || !strings.Contains(styled, "(Seite 1 von 1) Tj") {
		t.Error("invitation with template: config club name printed or page number missing")
	}
	// A template without a club name leaves the invitation without sender,
	// even though printClubName is set.
	if _, err := at.conn.Exec(`UPDATE print_template SET club_name = ''`); err != nil {
		t.Fatal(err)
	}
	if rec := at.invitation(openapi.ADMIN, id, "de"); rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "CLUB_NAME_MISSING") {
		t.Errorf("template without club name: %d %s", rec.Code, rec.Body)
	}

	if rec := at.invitation(openapi.ADMIN, "missing", "de"); rec.Code != http.StatusNotFound {
		t.Errorf("unknown assembly: %d", rec.Code)
	}
	rec = at.call(openapi.ADMIN, http.MethodPost, "/api/v2/events", strings.Replace(assemblyEventBody, `"assembly"`, `"meeting"`, 1))
	if rec := at.invitation(openapi.ADMIN, between(rec.Body.String(), `"id":"`, `"`), "de"); rec.Code != http.StatusNotFound {
		t.Errorf("invitation to a meeting: %d, want 404", rec.Code)
	}
}

// A device that may not read members.core gets 403, a broken database 500;
// neither gets a PDF.
func TestAssemblyInvitationErrors(t *testing.T) {
	locked := newAssemblyTest(t)
	lockedID := locked.createAssembly()
	lockClub(t, locked.conn)
	if rec := locked.invitation(openapi.ADMIN, lockedID, "de"); rec.Code != http.StatusForbidden || strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("without read permission: %d", rec.Code)
	}

	at := newAssemblyTest(t)
	id := at.createAssembly()
	if rec := at.call(openapi.ADMIN, http.MethodPut, "/api/v2/preferences/app/printClubName", `{"value":"TV Musterstadt e.V."}`); rec.Code != http.StatusOK {
		t.Fatalf("set club name: %d %s", rec.Code, rec.Body)
	}
	// Loading the agenda fails.
	if _, err := at.conn.Exec(`DROP TABLE assembly_agenda_items`); err != nil {
		t.Fatal(err)
	}
	if rec := at.invitation(openapi.ADMIN, id, "de"); rec.Code != http.StatusInternalServerError || strings.HasPrefix(rec.Body.String(), "%PDF") {
		t.Errorf("broken database: %d %s", rec.Code, rec.Body)
	}
}

// List and detail tell when the period of notice can no longer be kept.
func TestAssemblyNoticeInJSON(t *testing.T) {
	at := newAssemblyTest(t)
	past := at.createAssembly() // 20 March 2026, in the past
	rec := at.call(openapi.READONLY, http.MethodGet, "/api/v2/assemblies/"+past, "")
	if !strings.Contains(rec.Body.String(), `"invitationDeadline":"2026-03-06"`) || !strings.Contains(rec.Body.String(), `"noticeShort":false`) {
		t.Errorf("past assembly: %s", rec.Body)
	}

	soon := time.Now().AddDate(0, 0, 3).UTC().Format(time.RFC3339)
	body := `{"title":"Außerordentliche MV","category":"assembly","start":"` + soon + `","end":"` + soon + `","timeZone":"UTC"}`
	rec = at.call(openapi.SECRETARY, http.MethodPost, "/api/v2/events", body)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	soonID := between(rec.Body.String(), `"id":"`, `"`)
	var list []assemblyJSON
	rec = at.call(openapi.READONLY, http.MethodGet, "/api/v2/assemblies", "")
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil || len(list) != 2 {
		t.Fatalf("list: %v %s", err, rec.Body)
	}
	for _, a := range list {
		if want := a.EventID == soonID; a.NoticeShort != want {
			t.Errorf("%s: noticeShort = %v, want %v", a.Title, a.NoticeShort, want)
		}
	}
	// Without a period of notice it is never short.
	if rec := at.call(openapi.SECRETARY, http.MethodPut, "/api/v2/assemblies/"+soonID, `{"noticeDays":0}`); !strings.Contains(rec.Body.String(), `"noticeShort":false`) {
		t.Errorf("no notice: %s", rec.Body)
	}
}
