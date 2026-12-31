package handlers

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
)

const tasksPath = "/api/v2/tasks"

// taskAPI serves one task, id, and two of everything a task can refer to.
type taskAPI struct {
	*memberBankAPI
	id, path                      string
	members, roles, events, items [2]string
}

// newTaskAPI creates a weekly task with a value in every field. A task cannot
// have a role next to its member.
func newTaskAPI(t *testing.T) *taskAPI {
	t.Helper()
	b := &taskAPI{memberBankAPI: newMemberBankAPI(t, true)}
	router := b.router.(chi.Router)
	wrap := func(h http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			auth.Middleware(testJWTSecret)(h).ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), openapi.BearerAuthScopes, []string{})))
		}
	}
	router.Get(tasksPath, wrap(b.api.ListTasks))
	router.Post(tasksPath, wrap(b.api.CreateTask))
	router.Put(tasksPath+"/{id}", wrap(b.api.UpdateTask))

	create := func(path string, body jsonObject) string {
		t.Helper()
		return b.must(openapi.ADMIN, http.MethodPost, path, body)["id"].(string)
	}
	for i, name := range []string{"Ada", "Grace"} {
		b.members[i], _ = b.member(i+1, name)
		b.roles[i] = create("/api/v2/roles", jsonObject{"name": "Role " + name})
		b.events[i] = create("/api/v2/events", jsonObject{"title": "Party " + name, "category": "festival", "start": "2024-07-04T14:00:00Z",
			"end": "2024-07-04T22:00:00Z", "allDay": false, "timeZone": "UTC", "recurrence": "none"})
		b.items[i] = create("/api/v2/inventory/items", jsonObject{"name": "Tent " + name, "category": "Camp", "quantity": 1, "location": "Shed"})
	}
	b.id = create(tasksPath, b.full())
	b.path = tasksPath + "/" + b.id
	b.clearOutbox()
	return b
}

// full is a request with a value in every field.
func (b *taskAPI) full() jsonObject {
	return jsonObject{"title": "Mow", "description": "Lawn", "dueDate": "2024-05-06", "status": "open", "recurrence": "weekly",
		"assigneeMemberId": b.members[0], "assigneeRoleId": nil, "linkedMemberId": b.members[0], "linkedEventId": b.events[0],
		"linkedInventoryItemId": b.items[0]}
}

// followUp is the record of the task that follows the one of full.
func (b *taskAPI) followUp() jsonObject {
	return jsonObject{"title": "Mow", "description": "Lawn", "due_date": "2024-05-13T00:00:00.000Z", "status": "open", "recurrence": "weekly",
		"assignee_member_id": b.members[0], "linked_member_id": b.members[0], "linked_event_id": b.events[0], "linked_inventory_id": b.items[0]}
}

// put sends an update that has to succeed and to record changes, a new task
// without its id and time of creation.
func (b *taskAPI) put(body jsonObject, changes ...map[string]any) {
	b.t.Helper()
	b.clearOutbox()
	b.recorded(body, b.send(openapi.ADMIN, http.MethodPut, b.path, body), changes...)
}

func (b *taskAPI) recorded(body jsonObject, rec *httptest.ResponseRecorder, changes ...map[string]any) {
	b.t.Helper()
	if rec.Code != http.StatusOK {
		b.t.Errorf("%v: %d %s, want 200", body, rec.Code, rec.Body)
	}
	got := b.changes()
	for _, set := range got {
		delete(set, "id")
		delete(set, "created_at")
	}
	if len(got) != len(changes) || (len(got) > 0 && !reflect.DeepEqual(got, changes)) {
		b.t.Errorf("%v: recorded changes = %v, want %v", body, got, changes)
	}
}

// refused sends an update that has to answer 400 with text and to save nothing.
func (b *taskAPI) refused(body jsonObject, text string) {
	b.t.Helper()
	b.clearOutbox()
	before := b.storedRow("tasks", b.id)
	if rec := b.send(openapi.ADMIN, http.MethodPut, b.path, body); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), text) {
		b.t.Errorf("%v: %d %s, want 400 with %q", body, rec.Code, rec.Body, text)
	}
	if after := b.storedRow("tasks", b.id); after != before {
		b.t.Errorf("%v: row is %s, want %s", body, after, before)
	}
	b.wantChanges(fmt.Sprint(body))
}

// Every field is accepted on its own and is the only one that changes and that
// is recorded for the sync. An update without any field changes nothing.
func TestTaskUpdateOfASingleField(t *testing.T) {
	b := newTaskAPI(t)
	base := b.full()
	base["recurrence"] = "none"
	b.emptyUpdateChangesNothing("every field set", "tasks", tasksPath, b.id)
	for _, tc := range []struct{ body, recorded jsonObject }{
		{jsonObject{"title": " Rake "}, jsonObject{"title": "Rake"}},
		{jsonObject{"description": "Leaves"}, jsonObject{"description": "Leaves"}},
		{jsonObject{"description": nil}, jsonObject{"description": nil}},
		{jsonObject{"dueDate": "2024-06-07"}, jsonObject{"due_date": "2024-06-07T00:00:00.000Z"}},
		{jsonObject{"dueDate": nil}, jsonObject{"due_date": nil}},
		{jsonObject{"dueDate": ""}, jsonObject{"due_date": nil}},
		{jsonObject{"status": "in_progress"}, jsonObject{"status": "in_progress"}},
		{jsonObject{"status": "done"}, jsonObject{"status": "done"}},
		{jsonObject{"recurrence": "monthly"}, jsonObject{"recurrence": "monthly"}},
		{jsonObject{"assigneeMemberId": b.members[1]}, jsonObject{"assignee_member_id": b.members[1]}},
		{jsonObject{"assigneeMemberId": nil}, jsonObject{"assignee_member_id": nil}},
		{jsonObject{"assigneeMemberId": nil, "assigneeRoleId": b.roles[0]}, jsonObject{"assignee_member_id": nil, "assignee_role_id": b.roles[0]}},
		{jsonObject{"linkedMemberId": b.members[1]}, jsonObject{"linked_member_id": b.members[1]}},
		{jsonObject{"linkedMemberId": nil}, jsonObject{"linked_member_id": nil}},
		{jsonObject{"linkedEventId": b.events[1]}, jsonObject{"linked_event_id": b.events[1]}},
		{jsonObject{"linkedEventId": nil}, jsonObject{"linked_event_id": nil}},
		{jsonObject{"linkedInventoryItemId": b.items[1]}, jsonObject{"linked_inventory_id": b.items[1]}},
		{jsonObject{"linkedInventoryItemId": ""}, jsonObject{"linked_inventory_id": nil}},
	} {
		b.must(openapi.ADMIN, http.MethodPut, b.path, base)
		b.put(tc.body, tc.recorded)
		b.emptyUpdateChangesNothing(fmt.Sprint(tc.body), "tasks", tasksPath, b.id)
	}

	// The role on its own, too.
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"assigneeMemberId": nil, "assigneeRoleId": b.roles[0]})
	b.put(jsonObject{"assigneeRoleId": b.roles[1]}, jsonObject{"assignee_role_id": b.roles[1]})
	b.put(jsonObject{"assigneeRoleId": nil}, jsonObject{"assignee_role_id": nil})
}

// The result of an update is checked as a whole, as it is when it is written.
func TestTaskUpdateRefusesInvalidValues(t *testing.T) {
	b := newTaskAPI(t)
	for _, tc := range []struct {
		field string
		value any
		text  string
	}{
		{"title", nil, "title is required"},
		{"title", " ", "title is required"},
		{"status", nil, "status must be"},
		{"status", "", "status must be"},
		{"status", "waiting", "status must be"},
		{"recurrence", nil, "recurrence must be"},
		{"recurrence", "daily", "recurrence must be"},
		{"dueDate", nil, "need a due date"},
		{"dueDate", "07.06.2024", "dueDate must be a date"},
		{"assigneeRoleId", b.roles[0], "not both"},
		{"assigneeMemberId", "unknown", "referenced record"},
		{"linkedMemberId", "unknown", "referenced record"},
		{"linkedEventId", "unknown", "referenced record"},
		{"linkedInventoryItemId", "unknown", "referenced record"},
	} {
		b.refused(jsonObject{"description": "Hedge", tc.field: tc.value}, tc.text)
	}
	b.refused(jsonObject{"assigneeMemberId": nil, "assigneeRoleId": "unknown"}, "referenced record")
	if rec := b.send(openapi.ADMIN, http.MethodPut, tasksPath+"/unknown", jsonObject{}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown task: %d %s, want 404", rec.Code, rec.Body)
	}

	// The due date is cleared while a request makes the task recurring.
	b.must(openapi.ADMIN, http.MethodPut, b.path, jsonObject{"recurrence": "none"})
	b.clearOutbox()
	if rec := b.putDuring(`UPDATE tasks SET due_date = NULL`, b.path, jsonObject{"recurrence": "weekly"}); rec.Code != http.StatusBadRequest {
		t.Errorf("recurrence without the date: %d %s, want 400", rec.Code, rec.Body)
	}
	b.wantChanges("recurrence without the date")
}

// A new task needs only a title. Without a status or recurrence, also sent
// empty, it is open and a single one.
func TestCreateTaskDefaults(t *testing.T) {
	b := newTaskAPI(t)
	for _, body := range []jsonObject{{"title": "Rake"}, {"title": "Rake", "status": nil, "recurrence": nil}, {"title": "Rake", "status": "", "recurrence": ""}} {
		if got := b.must(openapi.ADMIN, http.MethodPost, tasksPath, body); got["status"] != "open" || got["recurrence"] != "none" {
			t.Errorf("%v: %v, want an open single task", body, got)
		}
	}
	b.clearOutbox()
	for _, body := range []jsonObject{{}, {"title": ""}, {"title": "Rake", "recurrence": "weekly"},
		{"title": "Rake", "assigneeMemberId": b.members[0], "assigneeRoleId": b.roles[0]}} {
		if rec := b.send(openapi.ADMIN, http.MethodPost, tasksPath, body); rec.Code != http.StatusBadRequest {
			t.Errorf("%v: %d %s, want 400", body, rec.Code, rec.Body)
		}
	}
	b.wantChanges("refused")
}

// Finishing a recurring task with nothing but the status creates exactly one
// follow-up task with all its other fields. A finished task creates no more.
func TestFinishingATaskByItsStatus(t *testing.T) {
	b := newTaskAPI(t)
	done := jsonObject{"status": "done"}
	b.put(done, done, b.followUp())
	b.put(done)
	b.put(jsonObject{"title": "Rake"}, jsonObject{"title": "Rake"})
	b.put(jsonObject{"status": "done", "dueDate": "2024-06-07"}, jsonObject{"due_date": "2024-06-07T00:00:00.000Z"})

	// The follow-up has the fields of the same request.
	reopen := b.full()
	b.must(openapi.ADMIN, http.MethodPut, b.path, reopen)
	next := b.followUp()
	next["title"], next["due_date"] = "Rake", "2024-06-14T00:00:00.000Z"
	delete(next, "linked_event_id")
	b.put(jsonObject{"status": "done", "title": "Rake", "dueDate": "2024-06-07", "linkedEventId": nil},
		jsonObject{"status": "done", "title": "Rake", "due_date": "2024-06-07T00:00:00.000Z", "linked_event_id": nil}, next)

	b.must(openapi.ADMIN, http.MethodPut, b.path, reopen)
	b.put(jsonObject{"status": "done", "recurrence": "none"}, jsonObject{"status": "done", "recurrence": "none"})
}

// The worst case: the task is finished on another device while somebody
// finishes or renames it here. No second follow-up task arises, and the task
// does not open again. Any other change ends up in the follow-up task.
func TestTaskUpdateKeepsConcurrentChanges(t *testing.T) {
	b := newTaskAPI(t)
	during := func(change string, body jsonObject, changes ...map[string]any) {
		t.Helper()
		b.clearOutbox()
		b.recorded(body, b.putDuring(change, b.path, body), changes...)
	}
	done := jsonObject{"status": "done"}
	during(`UPDATE tasks SET status = 'done'`, done)
	b.exec(`UPDATE tasks SET status = 'open'`)
	during(`UPDATE tasks SET status = 'done'`, jsonObject{"title": "Mow"})
	if got := b.only(tasksPath); got["status"] != "done" {
		t.Errorf("task = %v, want it finished", got)
	}

	b.exec(`UPDATE tasks SET status = 'open'`)
	next := b.followUp()
	maps.Copy(next, jsonObject{"title": "Rake", "due_date": "2024-07-07T00:00:00.000Z", "recurrence": "monthly", "linked_member_id": b.members[1]})
	during(`UPDATE tasks SET title = 'Rake', due_date = '2024-06-07T00:00:00.000Z', recurrence = 'monthly', linked_member_id = '`+b.members[1]+`'`,
		done, done, next)
}

// What the task refers to can be deleted. The references stay until somebody
// releases them, and the task stays editable. The follow-up task keeps the
// event and the item, which show as removed; a deleted member or role is not
// responsible for a new task.
func TestTaskUpdateWithDeletedReferences(t *testing.T) {
	b := newTaskAPI(t)
	for _, table := range []string{"members", "roles", "events", "inventory_items"} {
		b.exec(`UPDATE ` + table + ` SET deleted_at = '2024-05-07T00:00:00.000Z'`)
	}
	b.put(jsonObject{"title": "Rake"}, jsonObject{"title": "Rake"})
	next := b.followUp()
	next["title"] = "Rake"
	delete(next, "assignee_member_id")
	delete(next, "linked_member_id")
	done := jsonObject{"status": "done"}
	b.put(done, done, next)

	b.exec(`UPDATE tasks SET status = 'open', assignee_member_id = NULL, assignee_role_id = ? WHERE id = ?`, b.roles[0], b.id)
	b.put(done, done, next)
	b.put(jsonObject{"assigneeRoleId": nil, "linkedMemberId": nil, "linkedEventId": nil, "linkedInventoryItemId": nil},
		jsonObject{"assignee_role_id": nil, "linked_member_id": nil, "linked_event_id": nil, "linked_inventory_id": nil})
}

// Two devices can assign a member and a role at the same time. Such a task can
// be finished like any other, and the follow-up task keeps both, so nobody who
// is responsible gets lost.
func TestFinishingATaskOfAMemberAndARole(t *testing.T) {
	b := newTaskAPI(t)
	b.exec(`UPDATE tasks SET assignee_role_id = ?`, b.roles[0])
	next := b.followUp()
	next["assignee_role_id"] = b.roles[0]
	done := jsonObject{"status": "done"}
	b.put(done, done, next)
}

// Values of another device that this version cannot read or would refuse stay
// until somebody enters new ones, and the other fields stay editable.
func TestTaskUpdateKeepsForeignValues(t *testing.T) {
	b := newTaskAPI(t)
	title := func(v string) {
		t.Helper()
		b.put(jsonObject{"title": v}, jsonObject{"title": v})
	}
	done := jsonObject{"status": "done"}

	// Without its date the next task is unknown: the series does not end silently.
	b.exec(`UPDATE tasks SET due_date = '31.12.2020'`)
	b.emptyUpdateChangesNothing("unreadable date", "tasks", tasksPath, b.id)
	title("Rake")
	b.refused(done, "need a due date")
	b.put(jsonObject{"recurrence": "none", "dueDate": nil}, jsonObject{"recurrence": "none"})
	if got := b.storedRow("tasks", b.id); !strings.Contains(got, `"31.12.2020"`) {
		t.Errorf("row is %s, want the unreadable date kept", got)
	}
	b.put(jsonObject{"recurrence": "weekly", "dueDate": "2024-05-06"}, jsonObject{"recurrence": "weekly", "due_date": "2024-05-06T00:00:00.000Z"})

	// A readable date in another form is not rewritten.
	b.exec(`UPDATE tasks SET due_date = '2024-05-06'`)
	title("Mow")

	b.exec(`UPDATE tasks SET recurrence = 'daily', status = 'waiting', title = ''`)
	b.put(jsonObject{"description": "Hedge"}, jsonObject{"description": "Hedge"})
	b.refused(done, "recurrence must be")
	title("Mow")
	b.put(jsonObject{"recurrence": "none", "status": "done"}, jsonObject{"recurrence": "none", "status": "done"})

	// Two devices can assign a member and a role at the same time.
	b.exec(`UPDATE tasks SET assignee_role_id = ?`, b.roles[0])
	title("Rake")
	b.refused(jsonObject{"assigneeMemberId": b.members[1]}, "not both")
	b.put(jsonObject{"assigneeRoleId": nil}, jsonObject{"assignee_role_id": nil})
}
