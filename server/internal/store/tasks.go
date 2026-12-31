package store

import (
	"context"
	"database/sql"
	"maps"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Task statuses.
const (
	TaskOpen       = "open"
	TaskInProgress = "in_progress"
	TaskDone       = "done"
)

// Task recurrences.
const (
	RecurNone    = "none"
	RecurWeekly  = "weekly"
	RecurMonthly = "monthly"
	RecurYearly  = "yearly"
)

// Task is a to-do of the board.
type Task struct {
	ID             string
	Title          string
	Description    *string
	DueDate        *time.Time
	Status         string
	Recurrence     string
	AssigneeMember *MemberRef
	AssigneeRole   *NamedEntity
	LinkedMember   *MemberRef
	LinkedEvent    *EventLink
	// LinkedInventoryItem is the inventory item the task belongs to.
	LinkedInventoryItem *InventoryLink
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// EventLink is the event a task is linked to. Removed is set when the event
// was deleted (the task keeps the link) or is not on this device; Title,
// StartsAt and AllDay are then empty, so deleted content does not reappear.
type EventLink struct {
	ID       string
	Title    string
	StartsAt *time.Time
	AllDay   bool
	Removed  bool
}

// InventoryLink is the inventory item a task is linked to. Removed is set
// when the item was deleted (the task keeps the link) or is not on this
// device (not synced yet, or the device lacks the scope inventory); Name is
// then empty, so deleted content does not reappear.
type InventoryLink struct {
	ID      string
	Name    string
	Removed bool
}

// TaskInput is the writable part of a task.
type TaskInput struct {
	Title            string
	Description      *string
	DueDate          *time.Time
	Status           string
	Recurrence       string
	AssigneeMemberID *string
	AssigneeRoleID   *string
	LinkedMemberID   *string
	LinkedEventID    *string
	// LinkedInventoryItemID is the inventory item the task belongs to.
	LinkedInventoryItemID *string
}

// Task list filters.
const (
	TaskFilterAll     = "all"
	TaskFilterMine    = "mine"
	TaskFilterOverdue = "overdue"
	TaskFilterDone    = "done"
)

const taskSelect = `SELECT t.id, t.title, t.description, t.due_date, t.status, t.recurrence, t.created_at, t.updated_at,
       am.id, am.number, am.first_name, am.last_name, r.id, r.name, lm.id, lm.number, lm.first_name, lm.last_name,
       t.linked_event_id, e.id, e.title, e.starts_at, e.all_day, t.linked_inventory_id, ii.id, ii.name
FROM tasks t
LEFT JOIN members am ON am.id = t.assignee_member_id AND am.deleted_at IS NULL
LEFT JOIN roles r ON r.id = t.assignee_role_id AND r.deleted_at IS NULL
LEFT JOIN members lm ON lm.id = t.linked_member_id AND lm.deleted_at IS NULL
LEFT JOIN events e ON e.id = t.linked_event_id AND e.deleted_at IS NULL
LEFT JOIN inventory_items ii ON ii.id = t.linked_inventory_id AND ii.deleted_at IS NULL
WHERE t.deleted_at IS NULL`

const taskOrder = ` ORDER BY (t.status = 'done'), t.due_date IS NULL, t.due_date, t.title`

func scanTask(r scanner) (Task, error) {
	var t Task
	var desc, due sql.NullString
	var created, updated string
	var amID, lmID, roleID, roleName sql.NullString
	var amNum, lmNum sql.NullInt64
	var amFirst, amLast, lmFirst, lmLast sql.NullString
	var linkedEvent, evID, evTitle, evStart sql.NullString
	var evAllDay sql.NullBool
	var linkedItem, itemID, itemName sql.NullString
	err := r.Scan(&t.ID, &t.Title, &desc, &due, &t.Status, &t.Recurrence, &created, &updated,
		&amID, &amNum, &amFirst, &amLast, &roleID, &roleName, &lmID, &lmNum, &lmFirst, &lmLast,
		&linkedEvent, &evID, &evTitle, &evStart, &evAllDay, &linkedItem, &itemID, &itemName)
	if err != nil {
		return t, mapErr(err)
	}
	if linkedEvent.Valid && linkedEvent.String != "" {
		t.LinkedEvent = &EventLink{
			ID: linkedEvent.String, Title: evTitle.String, StartsAt: nullTime(evStart), AllDay: evAllDay.Bool,
			Removed: !evID.Valid,
		}
	}
	if linkedItem.Valid && linkedItem.String != "" {
		t.LinkedInventoryItem = &InventoryLink{ID: linkedItem.String, Name: itemName.String, Removed: !itemID.Valid}
	}
	t.Description, t.DueDate = nullStr(desc), nullTime(due)
	t.CreatedAt, t.UpdatedAt = parseTime(created), parseTime(updated)
	if amID.Valid {
		t.AssigneeMember = &MemberRef{ID: amID.String, Number: int(amNum.Int64), FirstName: amFirst.String, LastName: amLast.String}
	}
	if roleID.Valid {
		t.AssigneeRole = &NamedEntity{ID: roleID.String, Name: roleName.String}
	}
	if lmID.Valid {
		t.LinkedMember = &MemberRef{ID: lmID.String, Number: int(lmNum.Int64), FirstName: lmFirst.String, LastName: lmLast.String}
	}
	return t, nil
}

// GetTask returns a live task.
func (s *Store) GetTask(ctx context.Context, id string) (Task, error) {
	return scanTask(s.db.QueryRowContext(ctx, taskSelect+` AND t.id = ?`, id))
}

// ListTasks returns tasks matching the filter: "mine" are open tasks assigned
// to the member whose e-mail is email or to one of that member's roles;
// "overdue" are open tasks due before today; "done" are finished ones.
// Open tasks come first, ordered by due date (undated last).
func (s *Store) ListTasks(ctx context.Context, filter, email string, now time.Time) ([]Task, error) {
	all, err := s.queryTasks(ctx, taskSelect+taskOrder)
	if err != nil {
		return nil, err
	}

	var myMember string
	myRoles := map[string]bool{}
	if filter == TaskFilterMine && email != "" {
		err := s.db.QueryRowContext(ctx, `SELECT member_id FROM member_contacts c JOIN members m ON m.id = c.member_id
			WHERE c.deleted_at IS NULL AND m.deleted_at IS NULL AND lower(c.email) = lower(?)`, email).Scan(&myMember)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
		if myMember != "" {
			rrows, err := s.db.QueryContext(ctx, `SELECT role_id FROM member_roles WHERE member_id = ? AND deleted_at IS NULL`, myMember)
			if err != nil {
				return nil, err
			}
			defer rrows.Close()
			for rrows.Next() {
				var id string
				if err := rrows.Scan(&id); err != nil {
					return nil, err
				}
				myRoles[id] = true
			}
		}
	}
	return filterTasks(all, filter, myMember, myRoles, now), nil
}

// ListEventTasks returns the live tasks linked to the event with the given
// id, finished ones included, in the order of ListTasks.
func (s *Store) ListEventTasks(ctx context.Context, eventID string) ([]Task, error) {
	return s.queryTasks(ctx, taskSelect+` AND t.linked_event_id = ?`+taskOrder, eventID)
}

// ListInventoryItemTasks returns the live tasks linked to the inventory item
// with the given id, finished ones included, in the order of ListTasks.
func (s *Store) ListInventoryItemTasks(ctx context.Context, itemID string) ([]Task, error) {
	return s.queryTasks(ctx, taskSelect+` AND t.linked_inventory_id = ?`+taskOrder, itemID)
}

func (s *Store) queryTasks(ctx context.Context, query string, args ...any) ([]Task, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	all := []Task{}
	for rows.Next() {
		t, err := scanTask(rows)
		if err != nil {
			return nil, err
		}
		all = append(all, t)
	}
	return all, rows.Err()
}

func filterTasks(all []Task, filter, myMember string, myRoles map[string]bool, now time.Time) []Task {
	today := dateOnly(now)
	result := []Task{}
	for _, t := range all {
		keep := true
		switch filter {
		case TaskFilterMine:
			keep = t.Status != TaskDone && myMember != "" &&
				((t.AssigneeMember != nil && t.AssigneeMember.ID == myMember) || (t.AssigneeRole != nil && myRoles[t.AssigneeRole.ID]))
		case TaskFilterOverdue:
			keep = t.Status != TaskDone && t.DueDate != nil && dateOnly(*t.DueDate).Before(today)
		case TaskFilterDone:
			keep = t.Status == TaskDone
		}
		if keep {
			result = append(result, t)
		}
	}
	return result
}

func taskColumns(in TaskInput) row {
	return row{
		"title": in.Title, "description": strArg(in.Description), "due_date": timeArg(in.DueDate),
		"status": in.Status, "recurrence": in.Recurrence,
		"assignee_member_id": strArg(in.AssigneeMemberID), "assignee_role_id": strArg(in.AssigneeRoleID),
		"linked_member_id": strArg(in.LinkedMemberID), "linked_event_id": strArg(in.LinkedEventID),
		"linked_inventory_id": strArg(in.LinkedInventoryItemID),
	}
}

// requireRefs checks the references of a task. stored is the task as it is now
// (empty for a new task): keeping a reference is allowed even when its target
// has been deleted since, so the task stays editable; a new one must name a
// live row.
func requireRefs(w *writer, in, stored TaskInput) error {
	for _, ref := range []struct {
		table      string
		id, stored *string
	}{
		{"members", in.AssigneeMemberID, stored.AssigneeMemberID},
		{"members", in.LinkedMemberID, stored.LinkedMemberID},
		{"events", in.LinkedEventID, stored.LinkedEventID},
		{"inventory_items", in.LinkedInventoryItemID, stored.LinkedInventoryItemID},
		{"roles", in.AssigneeRoleID, stored.AssigneeRoleID},
	} {
		if ref.id == nil || (ref.stored != nil && *ref.id == *ref.stored) {
			continue
		}
		live, err := isLive(w, ref.table, *ref.id)
		if err != nil {
			return err
		}
		if !live {
			return ErrInvalidReference
		}
	}
	return nil
}

// isLive reports whether table has a row with the id that is not deleted.
func isLive(w *writer, table, id string) (bool, error) {
	var one int
	err := w.QueryRowContext(w.ctx, `SELECT 1 FROM `+table+` WHERE id = ? AND deleted_at IS NULL`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return false, nil
	}
	return err == nil, err
}

// CreateTask inserts a task.
func (s *Store) CreateTask(ctx context.Context, in TaskInput) (Task, error) {
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := requireRefs(w, in, TaskInput{}); err != nil {
			return err
		}
		values := taskColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("tasks", values)
	})
	if err != nil {
		return Task{}, err
	}
	return s.GetTask(ctx, id)
}

// UpdateTask changes a live task. change gets the stored fields, read in the
// transaction that writes them, so a field it leaves alone keeps its value; it
// must not use the store. If it returns an error, nothing is saved. A due date
// that cannot be read is nil for change and stays unless it sets a new one.
//
// Finishing a recurring task that has a due date creates the next occurrence
// from the changed fields, unless the stored task was already done. Only
// changed fields are written, so concurrent edits of different fields (or a
// status change next to an edit of the title) merge in sync.
func (s *Store) UpdateTask(ctx context.Context, id string, change func(in *TaskInput) error) (Task, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := storedTask(w, id)
		if err != nil {
			return err
		}
		in := stored
		if err := change(&in); err != nil {
			return err
		}
		if err := requireRefs(w, in, stored); err != nil {
			return err
		}
		// Only what change changed: an unreadable date or one stored in
		// another form is not written back.
		before, set := taskColumns(stored), taskColumns(in)
		maps.DeleteFunc(set, func(col string, v any) bool { return v == before[col] })
		if err := affected(w.update("tasks", `id = ? AND deleted_at IS NULL`, []any{id}, set)); err != nil {
			return err
		}
		if next := nextOccurrence(in, stored.Status); next != nil {
			if err := dropDeletedPeople(w, next); err != nil {
				return err
			}
			values := taskColumns(*next)
			values["id"], values["created_at"] = db.NewID(), db.Now()
			return w.insert("tasks", values)
		}
		return nil
	})
	if err != nil {
		return Task{}, err
	}
	return s.GetTask(ctx, id)
}

// storedTask returns the writable fields of a live task as they are stored:
// unlike in a Task, references to deleted rows are included.
func storedTask(w *writer, id string) (TaskInput, error) {
	var in TaskInput
	var description, due, assigneeMember, assigneeRole, member, event, item sql.NullString
	err := w.QueryRowContext(w.ctx, `SELECT title, description, due_date, status, recurrence, assignee_member_id, assignee_role_id,
		linked_member_id, linked_event_id, linked_inventory_id FROM tasks WHERE id = ? AND deleted_at IS NULL`, id).
		Scan(&in.Title, &description, &due, &in.Status, &in.Recurrence, &assigneeMember, &assigneeRole, &member, &event, &item)
	if err != nil {
		return in, mapErr(err)
	}
	ref := func(id sql.NullString) *string {
		if id.String == "" {
			return nil
		}
		return &id.String
	}
	in.Description, in.DueDate = nullStr(description), nullTime(due)
	in.AssigneeMemberID, in.AssigneeRoleID, in.LinkedMemberID = ref(assigneeMember), ref(assigneeRole), ref(member)
	in.LinkedEventID, in.LinkedInventoryItemID = ref(event), ref(item)
	return in, nil
}

// dropDeletedPeople removes the members and the role from a new task that are
// deleted. The finished task may still name them, but nobody sees that, and a
// row must not name an erased member anew (refuseErasedMember). Links to a
// deleted event or item are shown as removed and stay.
func dropDeletedPeople(w *writer, in *TaskInput) error {
	for _, ref := range []struct {
		table string
		id    **string
	}{
		{"members", &in.AssigneeMemberID}, {"roles", &in.AssigneeRoleID}, {"members", &in.LinkedMemberID},
	} {
		if *ref.id == nil {
			continue
		}
		live, err := isLive(w, ref.table, **ref.id)
		if err != nil {
			return err
		}
		if !live {
			*ref.id = nil
		}
	}
	return nil
}

// nextOccurrence returns the follow-up of a recurring task that has just been
// finished, or nil, also when its due date would be after the year 9999.
func nextOccurrence(in TaskInput, prevStatus string) *TaskInput {
	if in.Status != TaskDone || prevStatus == TaskDone || in.DueDate == nil {
		return nil
	}
	var due time.Time
	switch in.Recurrence {
	case RecurWeekly:
		due = in.DueDate.AddDate(0, 0, 7)
	case RecurMonthly:
		due = addMonthClamped(*in.DueDate, 1)
	case RecurYearly:
		due = addMonthClamped(*in.DueDate, 12)
	default:
		return nil
	}
	if !readableYear(due) {
		return nil
	}
	next := in
	next.Status, next.DueDate = TaskOpen, &due
	return &next
}

// addMonthClamped adds months, keeping the day within the target month
// (31 January + 1 month = 28/29 February).
func addMonthClamped(t time.Time, months int) time.Time {
	first := time.Date(t.Year(), t.Month(), 1, t.Hour(), t.Minute(), t.Second(), 0, t.Location()).AddDate(0, months, 0)
	last := first.AddDate(0, 1, -1).Day()
	day := t.Day()
	if day > last {
		day = last
	}
	return time.Date(first.Year(), first.Month(), day, t.Hour(), t.Minute(), t.Second(), 0, t.Location())
}

// DeleteTask tombstones a task.
func (s *Store) DeleteTask(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(w.update("tasks", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()}))
	})
}

// ValidTaskStatus reports whether s is a task status.
func ValidTaskStatus(s string) bool {
	return s == TaskOpen || s == TaskInProgress || s == TaskDone
}

// ValidRecurrence reports whether s is a task recurrence.
func ValidRecurrence(s string) bool {
	return strings.Contains(" none weekly monthly yearly ", " "+s+" ") && s != ""
}
