package handlers

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/nordbriselabs/open-clubmanager/server/internal/auth"
	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/openapi"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
)

type taskJSON struct {
	ID             string           `json:"id"`
	Title          string           `json:"title"`
	Description    *string          `json:"description,omitempty"`
	DueDate        *string          `json:"dueDate,omitempty"`
	Status         string           `json:"status"`
	Recurrence     string           `json:"recurrence"`
	AssigneeMember *honorMemberJSON `json:"assigneeMember,omitempty"`
	AssigneeRole   *taskRoleJSON    `json:"assigneeRole,omitempty"`
	LinkedMember   *honorMemberJSON `json:"linkedMember,omitempty"`
	LinkedEvent    *taskEventJSON   `json:"linkedEvent,omitempty"`
	// LinkedInventoryItem is the inventory item the task belongs to.
	LinkedInventoryItem *taskInventoryJSON `json:"linkedInventoryItem,omitempty"`
	Overdue             bool               `json:"overdue"`
}

// taskInventoryJSON is the inventory item a task is linked to. removed: the
// item was deleted or is not on this device; the name is then left out.
type taskInventoryJSON struct {
	ID      string `json:"id"`
	Name    string `json:"name,omitempty"`
	Removed bool   `json:"removed"`
}

// optional is a JSON field that tells "not sent" (Set false) from null or a
// value (Set true; Value nil for null).
type optional[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON is only called for a field that is present, also for null.
func (o *optional[T]) UnmarshalJSON(b []byte) error {
	o.Set = true
	return json.Unmarshal(b, &o.Value)
}

// taskEventJSON is the event a task is linked to. removed: the event was
// deleted or is not on this device; title and start are then left out.
type taskEventJSON struct {
	ID       string  `json:"id"`
	Title    string  `json:"title,omitempty"`
	StartsAt *string `json:"startsAt,omitempty"`
	AllDay   bool    `json:"allDay"`
	Removed  bool    `json:"removed"`
}

type taskRoleJSON struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// taskRequest creates or changes a task: a missing field keeps the value the
// task has, null clears an optional field and releases a link.
type taskRequest struct {
	Title                 optional[string] `json:"title"`
	Description           optional[string] `json:"description"`
	DueDate               optional[string] `json:"dueDate"`
	Status                optional[string] `json:"status"`
	Recurrence            optional[string] `json:"recurrence"`
	AssigneeMemberID      optional[string] `json:"assigneeMemberId"`
	AssigneeRoleID        optional[string] `json:"assigneeRoleId"`
	LinkedMemberID        optional[string] `json:"linkedMemberId"`
	LinkedEventID         optional[string] `json:"linkedEventId"`
	LinkedInventoryItemID optional[string] `json:"linkedInventoryItemId"`
}

// apply changes the fields of the request in the task and checks the result.
// A stored value of another device that would be refused here does not block
// changing the others, so only what the request touches is checked.
func (req taskRequest) apply(in *store.TaskInput) error {
	finishing := in.Status != store.TaskDone
	setText(&in.Title, req.Title)
	setText(&in.Status, req.Status)
	setText(&in.Recurrence, req.Recurrence)
	finishing = finishing && in.Status == store.TaskDone
	if req.Description.Set {
		in.Description = req.Description.Value
	}
	if req.DueDate.Set {
		in.DueDate = nil
		if v := req.DueDate.Value; v != nil && *v != "" {
			d, err := time.Parse(dateLayout, *v)
			if err != nil {
				return settingsError("dueDate must be a date (YYYY-MM-DD)")
			}
			in.DueDate = &d
		}
	}
	for _, ref := range []struct {
		id   **string
		sent optional[string]
	}{
		{&in.AssigneeMemberID, req.AssigneeMemberID}, {&in.AssigneeRoleID, req.AssigneeRoleID}, {&in.LinkedMemberID, req.LinkedMemberID},
		{&in.LinkedEventID, req.LinkedEventID}, {&in.LinkedInventoryItemID, req.LinkedInventoryItemID},
	} {
		if ref.sent.Set {
			*ref.id = ref.sent.Value
			if ref.sent.Value != nil && *ref.sent.Value == "" {
				*ref.id = nil
			}
		}
	}
	switch {
	case req.Title.Set && (in.Title == "" || len(in.Title) > 200):
		return settingsError("title is required (at most 200 characters)")
	case req.Description.Value != nil && len(*req.Description.Value) > 4000:
		return settingsError("description is too long")
	case req.Status.Set && !store.ValidTaskStatus(in.Status):
		return settingsError("status must be open, in_progress or done")
	// Finishing a task whose next occurrence cannot be computed would end the
	// series without a word.
	case (req.Recurrence.Set || finishing) && !store.ValidRecurrence(in.Recurrence):
		return settingsError("recurrence must be none, weekly, monthly or yearly")
	case (req.Recurrence.Set || req.DueDate.Set || finishing) && in.Recurrence != store.RecurNone && in.DueDate == nil:
		return settingsError("recurring tasks need a due date")
	// Not checked when finishing: the follow-up task then keeps both.
	case (req.AssigneeMemberID.Set || req.AssigneeRoleID.Set) && in.AssigneeMemberID != nil && in.AssigneeRoleID != nil:
		return settingsError("a task is assigned to a member or a role, not both")
	}
	return nil
}

func toTaskJSON(t store.Task, now time.Time) taskJSON {
	j := taskJSON{ID: t.ID, Title: t.Title, Description: t.Description, Status: t.Status, Recurrence: t.Recurrence}
	if t.DueDate != nil {
		d := t.DueDate.Format(dateLayout)
		j.DueDate = &d
		today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC)
		j.Overdue = t.Status != store.TaskDone && t.DueDate.Before(today)
	}
	if t.AssigneeMember != nil {
		m := memberRefJSON(*t.AssigneeMember)
		j.AssigneeMember = &m
	}
	if t.AssigneeRole != nil {
		j.AssigneeRole = &taskRoleJSON{ID: t.AssigneeRole.ID, Name: t.AssigneeRole.Name}
	}
	if t.LinkedMember != nil {
		m := memberRefJSON(*t.LinkedMember)
		j.LinkedMember = &m
	}
	if e := t.LinkedEvent; e != nil {
		j.LinkedEvent = &taskEventJSON{ID: e.ID, Title: e.Title, AllDay: e.AllDay, Removed: e.Removed}
		if e.StartsAt != nil {
			s := e.StartsAt.UTC().Format(time.RFC3339)
			j.LinkedEvent.StartsAt = &s
		}
	}
	if it := t.LinkedInventoryItem; it != nil {
		j.LinkedInventoryItem = &taskInventoryJSON{ID: it.ID, Name: it.Name, Removed: it.Removed}
	}
	return j
}

// taskAccess checks read access, or for writes the board roles (data
// editors, see canEditData) on a device that may change member data.
func (a *API) taskAccess(w http.ResponseWriter, r *http.Request, write bool) bool {
	claims, ok := auth.ClaimsFromContext(r.Context())
	allowed := ok
	if write {
		allowed = ok && canEditData(claims.AppRole) && a.collab.CanWrite(r.Context(), db.ScopeMembersCore)
	} else {
		allowed = ok && a.collab.CanRead(r.Context(), db.ScopeMembersCore)
	}
	if !allowed {
		code := "FORBIDDEN"
		writeJSON(w, http.StatusForbidden, openapi.ErrorResponse{Code: &code, Error: "your role may not access tasks"})
	}
	return allowed
}

// ListTasks: GET /api/v2/tasks?filter=all|mine|overdue|done, or
// GET /api/v2/tasks?eventId=… for all tasks linked to an event, or
// GET /api/v2/tasks?inventoryItemId=… for all tasks linked to an item.
func (a *API) ListTasks(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.taskAccess(w, r, false) {
		return
	}
	filter := r.URL.Query().Get("filter")
	switch filter {
	case "":
		filter = store.TaskFilterAll
	case store.TaskFilterAll, store.TaskFilterMine, store.TaskFilterOverdue, store.TaskFilterDone:
	default:
		badRequest(w, "filter must be all, mine, overdue or done")
		return
	}
	eventID := r.URL.Query().Get("eventId")
	itemID := r.URL.Query().Get("inventoryItemId")
	if (eventID != "" || itemID != "") && filter != store.TaskFilterAll {
		badRequest(w, "eventId and inventoryItemId cannot be combined with a filter")
		return
	}
	if eventID != "" && itemID != "" {
		badRequest(w, "eventId cannot be combined with inventoryItemId")
		return
	}
	now := time.Now().UTC()
	claims, _ := auth.ClaimsFromContext(r.Context())
	var list []store.Task
	var err error
	switch {
	case eventID != "":
		list, err = st.ListEventTasks(r.Context(), eventID)
	case itemID != "":
		list, err = st.ListInventoryItemTasks(r.Context(), itemID)
	default:
		list, err = st.ListTasks(r.Context(), filter, claims.Email, now)
	}
	if err != nil {
		writeStoreError(w, err, "", "failed to list tasks")
		return
	}
	out := make([]taskJSON, 0, len(list))
	for _, t := range list {
		out = append(out, toTaskJSON(t, now))
	}
	writeJSON(w, http.StatusOK, out)
}

func decodeTask(w http.ResponseWriter, r *http.Request) (taskRequest, bool) {
	var req taskRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&req); err != nil {
		badRequest(w, "invalid request body")
		return req, false
	}
	return req, true
}

// CreateTask: POST /api/v2/tasks.
func (a *API) CreateTask(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.taskAccess(w, r, true) {
		return
	}
	req, ok := decodeTask(w, r)
	if !ok {
		return
	}
	// A new task needs a title; without a status it is open, without a
	// recurrence it is a single one.
	req.Title.Set = true
	req.Status.Set = trimText(req.Status.Value) != ""
	req.Recurrence.Set = trimText(req.Recurrence.Value) != ""
	in := store.TaskInput{Status: store.TaskOpen, Recurrence: store.RecurNone}
	if err := req.apply(&in); err != nil {
		writeSettingsError(w, err, "failed to create task")
		return
	}
	t, err := st.CreateTask(r.Context(), in)
	if err != nil {
		writeStoreError(w, err, "", "failed to create task")
		return
	}
	st.Audit(r.Context(), "CREATE", "Task", t.ID, currentUserID(r))
	writeJSON(w, http.StatusCreated, toTaskJSON(t, time.Now().UTC()))
}

// UpdateTask: PUT /api/v2/tasks/{id} changes the fields of the request
// (taskRequest) and answers the stored task.
func (a *API) UpdateTask(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.taskAccess(w, r, true) {
		return
	}
	req, ok := decodeTask(w, r)
	if !ok {
		return
	}
	id := chi.URLParam(r, "id")
	t, err := st.UpdateTask(r.Context(), id, req.apply)
	var invalid settingsError
	if errors.As(err, &invalid) {
		badRequest(w, invalid.Error())
		return
	}
	if err != nil {
		writeStoreError(w, err, "task not found", "failed to update task")
		return
	}
	st.Audit(r.Context(), "UPDATE", "Task", id, currentUserID(r))
	writeJSON(w, http.StatusOK, toTaskJSON(t, time.Now().UTC()))
}

// DeleteTask: DELETE /api/v2/tasks/{id}.
func (a *API) DeleteTask(w http.ResponseWriter, r *http.Request) {
	st, ok := a.requireStore(w)
	if !ok || !a.taskAccess(w, r, true) {
		return
	}
	id := chi.URLParam(r, "id")
	if err := st.DeleteTask(r.Context(), id); err != nil {
		writeStoreError(w, err, "task not found", "failed to delete task")
		return
	}
	st.Audit(r.Context(), "DELETE", "Task", id, currentUserID(r))
	w.WriteHeader(http.StatusNoContent)
}
