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

// Tasks linked to an inventory item: the link is set, shown with the item's
// name, listed at the item, kept by an update that does not name it,
// released with null or "", refused for unknown items and shown as removed
// once the item is deleted.
func TestTaskInventoryLink(t *testing.T) {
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
		ID      string `json:"id"`
		Name    string `json:"name"`
		Removed bool   `json:"removed"`
	}
	type task struct {
		ID                  string `json:"id"`
		Title               string `json:"title"`
		LinkedInventoryItem *link  `json:"linkedInventoryItem"`
	}
	decode := func(rec *httptest.ResponseRecorder, out any) {
		t.Helper()
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			t.Fatalf("decode %s: %v", rec.Body, err)
		}
	}

	rec := call(http.MethodPost, "/api/v2/inventory/items", `{"name":"Zelt","category":"Fest","quantity":1,"location":"Lager"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create item: %d %s", rec.Code, rec.Body)
	}
	var item openapi.InventoryItem
	decode(rec, &item)

	if rec := call(http.MethodPost, "/api/v2/tasks", `{"title":"X","linkedInventoryItemId":"no-such-item"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("unknown item: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := call(http.MethodPost, "/api/v2/tasks", `{"title":"X","linkedInventoryItemId":42}`); rec.Code != http.StatusBadRequest {
		t.Errorf("item id of the wrong type: %d %s, want 400", rec.Code, rec.Body)
	}
	if all := call(http.MethodGet, "/api/v2/tasks", "").Body.String(); strings.Contains(all, `"X"`) {
		t.Errorf("refused task was written: %s", all)
	}

	rec = call(http.MethodPost, "/api/v2/tasks", `{"title":"Zelt prüfen","linkedInventoryItemId":"`+item.Id+`"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create linked task: %d %s", rec.Code, rec.Body)
	}
	var created task
	decode(rec, &created)
	if l := created.LinkedInventoryItem; l == nil || l.ID != item.Id || l.Name != "Zelt" || l.Removed {
		t.Fatalf("linked item: %+v", l)
	}
	for _, body := range []string{`{"title":"Ohne","linkedInventoryItemId":""}`, `{"title":"Ohne","linkedInventoryItemId":null}`, `{"title":"Ohne"}`} {
		if rec := call(http.MethodPost, "/api/v2/tasks", body); rec.Code != http.StatusCreated || strings.Contains(rec.Body.String(), "linkedInventoryItem") {
			t.Errorf("create %s: %d %s", body, rec.Code, rec.Body)
		}
	}

	var ofItem []task
	decode(call(http.MethodGet, "/api/v2/tasks?inventoryItemId="+item.Id, ""), &ofItem)
	if len(ofItem) != 1 || ofItem[0].ID != created.ID {
		t.Errorf("tasks of the item: %+v", ofItem)
	}
	for _, q := range []string{"inventoryItemId=" + item.Id + "&filter=mine", "inventoryItemId=" + item.Id + "&eventId=e1"} {
		if rec := call(http.MethodGet, "/api/v2/tasks?"+q, ""); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d, want 400", q, rec.Code)
		}
	}

	// An update that does not name the field (an older client) keeps the link.
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt flicken","status":"in_progress"}`)
	var kept task
	decode(rec, &kept)
	if rec.Code != http.StatusOK || kept.Title != "Zelt flicken" || kept.LinkedInventoryItem == nil || kept.LinkedInventoryItem.ID != item.Id {
		t.Fatalf("update without the field: %d %s", rec.Code, rec.Body)
	}

	// Deleting the item keeps the task; the link is shown as removed,
	// without the deleted item's name, and an edit that keeps it is accepted.
	if rec := call(http.MethodDelete, "/api/v2/inventory/items/"+item.Id, ""); rec.Code != http.StatusOK {
		t.Fatalf("delete item: %d %s", rec.Code, rec.Body)
	}
	var all []task
	decode(call(http.MethodGet, "/api/v2/tasks", ""), &all)
	var after *task
	for i := range all {
		if all[i].ID == created.ID {
			after = &all[i]
		}
	}
	if after == nil || after.LinkedInventoryItem == nil || !after.LinkedInventoryItem.Removed || after.LinkedInventoryItem.ID != item.Id ||
		after.LinkedInventoryItem.Name != "" {
		t.Fatalf("task after its item was deleted (no name of the deleted item): %+v", after)
	}
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt flicken","status":"done","linkedInventoryItemId":"`+item.Id+`"}`)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"removed":true`) {
		t.Errorf("edit keeping the removed link: %d %s", rec.Code, rec.Body)
	}
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt flicken","status":"done","linkedInventoryItemId":null}`)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "linkedInventoryItem") {
		t.Errorf("release link: %d %s", rec.Code, rec.Body)
	}
	rec = call(http.MethodPut, "/api/v2/tasks/"+created.ID, `{"title":"Zelt flicken","status":"done","linkedInventoryItemId":"`+item.Id+`"}`)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("relink the deleted item: %d %s, want 400", rec.Code, rec.Body)
	}
	if rec := call(http.MethodPut, "/api/v2/tasks/no-such-task", `{"title":"Y","linkedInventoryItemId":"x"}`); rec.Code != http.StatusNotFound {
		t.Errorf("update of an unknown task: %d %s, want 404", rec.Code, rec.Body)
	}
}
