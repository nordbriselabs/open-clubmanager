package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/config"
	dbpkg "github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

// Tasks linked to an event: the link is set, shown with the event's title,
// listed at the event, released, refused for unknown events and shown as
// removed once the event is deleted.
func TestTaskEventLink(t *testing.T) {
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
	router.Get("/api/v2/tasks", wrap(api.ListTasks))
	router.Post("/api/v2/tasks", wrap(api.CreateTask))
	router.Put("/api/v2/tasks/{id}", wrap(api.UpdateTask))
	router.Delete("/api/v2/tasks/{id}", wrap(api.DeleteTask))

	call := func(method, path, body string) *httptest.ResponseRecorder {
		token, err := auth.NewToken("x@example.org", openapi.ADMIN, secret)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	type link struct {
		ID       string  `json:"id"`
		Title    string  `json:"title"`
		StartsAt *string `json:"startsAt"`
		AllDay   bool    `json:"allDay"`
		Removed  bool    `json:"removed"`
	}
	type task struct {
		ID          string `json:"id"`
		Title       string `json:"title"`
		LinkedEvent *link  `json:"linkedEvent"`
	}
	decode := func(rec *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body, err)
		}
	}

	rec := call(http.MethodPost, "/api/v2/events", `{"title":"Sommerfest","category":"festival","start":"2026-07-04T14:00:00Z","end":"2026-07-04T22:00:00Z","allDay":false,"timeZone":"UTC","recurrence":"none"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create event: %d %s", rec.Code, rec.Body)
	}
	var ev openapi.Event
	decode(rec, &ev)

	if rec := call(http.MethodPost, "/api/v2/tasks", `{"title":"X","linkedEventId":"no-such-event"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown event: %d %s, want 400", rec.Code, rec.Body)
	}
	if all := call(http.MethodGet, "/api/v2/tasks", "").Body.String(); strings.Contains(all, `"X"`) {
		t.Errorf("refused task was written: %s", all)
	}

	rec = call(http.MethodPost, "/api/v2/tasks", `{"title":"Zelt bestellen","linkedEventId":"`+ev.Id+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create linked task: %d %s", rec.Code, rec.Body)
	}
	var created task
	decode(rec, &created)
	if l := created.LinkedEvent; l == nil || l.ID != ev.Id || l.Title != "Sommerfest" || l.Removed || l.StartsAt == nil || *l.StartsAt != "2026-07-04T14:00:00Z" {
		t.Fatalf("linked event: %+v", l)
	}
	if rec := call(http.MethodPost, "/api/v2/tasks", `{"title":"Ohne Termin","linkedEventId":""}`); rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "linkedEvent") {
		t.Errorf("empty link: %d %s", rec.Code, rec.Body)
	}

	var ofEvent []task
	decode(call(http.MethodGet, "/api/v2/tasks?eventId="+ev.Id, ""), &ofEvent)
	if len(ofEvent) != 1 || ofEvent[0].ID != created.ID {
		t.Errorf("tasks of the event: %+v", ofEvent)
	}
	if rec := call(http.MethodGet, "/api/v2/tasks?eventId="+ev.Id+"&filter=mine", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("eventId with filter: %d, want 400", rec.Code)
	}

	// Deleting the event keeps the task; the link is shown as removed,
	// without the deleted event's title and start, and an edit that keeps
	// it is accepted.
	if rec := call(http.MethodDelete, "/api/v2/events/"+ev.Id, ""); rec.Code != http.StatusNoContent {
		t.Fatalf("delete event: %d %s", rec.Code, rec.Body)
	}
	var all []task
	decode(call(http.MethodGet, "/api/v2/tasks", ""), &all)
	var kept *task
	for i := range all {
		if all[i].ID == created.ID {
			kept = &all[i]
		}
	}
	if kept == nil || kept.LinkedEvent == nil || !kept.LinkedEvent.Removed || kept.LinkedEvent.ID != ev.Id ||
		kept.LinkedEvent.Title != "" || kept.LinkedEvent.StartsAt != nil {
		t.Fatalf("task after its event was deleted (no title or start of the deleted event): %+v", kept)
	}
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt bestellen","status":"done","linkedEventId":"`+ev.Id+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":true`) {
		t.Errorf("edit keeping the removed link: %d %s", rec.Code, rec.Body)
	}
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt bestellen","status":"done","linkedEventId":null}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "linkedEvent") {
		t.Errorf("release link: %d %s", rec.Code, rec.Body)
	}
}
