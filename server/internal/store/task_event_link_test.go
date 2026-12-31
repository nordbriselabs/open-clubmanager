package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newLinkTestEvent(t *testing.T, s *Store, title string) Event {
	t.Helper()
	start := time.Date(2026, 7, 4, 14, 0, 0, 0, time.UTC)
	ev, err := s.CreateEvent(context.Background(), EventInput{
		Title: title, Category: "festival", Start: start, End: start.Add(8 * time.Hour), TimeZone: "UTC", Recurrence: "none",
	})
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

// A task can be linked to an event, the link shows the event, it can be
// changed and released again, and the event lists its tasks.
func TestTaskLinkedEvent(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	fest := newLinkTestEvent(t, s, "Sommerfest")
	meeting := newLinkTestEvent(t, s, "Versammlung")

	in := TaskInput{Title: "Zelt bestellen", Status: TaskOpen, Recurrence: RecurNone, LinkedEventID: &fest.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if l := task.LinkedEvent; l == nil || l.ID != fest.ID || l.Title != "Sommerfest" || l.Removed || l.StartsAt == nil || !l.StartsAt.Equal(fest.Start) {
		t.Fatalf("linked event after create: %+v", l)
	}
	other, err := s.CreateTask(ctx, TaskInput{Title: "Ohne Termin", Status: TaskOpen, Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	if other.LinkedEvent != nil {
		t.Errorf("task without link: %+v", other.LinkedEvent)
	}

	list, err := s.ListEventTasks(ctx, fest.ID)
	if err != nil || len(list) != 1 || list[0].ID != task.ID {
		t.Fatalf("tasks of the event: %+v, %v", list, err)
	}

	in.LinkedEventID = &meeting.ID
	if task, err = s.UpdateTask(ctx, task.ID, replaceTask(in)); err != nil || task.LinkedEvent == nil || task.LinkedEvent.ID != meeting.ID {
		t.Fatalf("relink: %+v, %v", task.LinkedEvent, err)
	}
	if list, _ := s.ListEventTasks(ctx, fest.ID); len(list) != 0 {
		t.Errorf("old event still lists the task: %+v", list)
	}

	in.LinkedEventID = nil
	if task, err = s.UpdateTask(ctx, task.ID, replaceTask(in)); err != nil || task.LinkedEvent != nil {
		t.Fatalf("release: %+v, %v", task.LinkedEvent, err)
	}
	if list, _ := s.ListEventTasks(ctx, meeting.ID); len(list) != 0 {
		t.Errorf("released task still listed: %+v", list)
	}
}

// A link must name a live event: unknown and deleted events are refused and
// nothing is written.
func TestTaskLinkedEventInvalid(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	gone := newLinkTestEvent(t, s, "Abgesagt")
	if err := s.DeleteEvent(ctx, gone.ID, false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"no-such-event", gone.ID} {
		_, err := s.CreateTask(ctx, TaskInput{Title: "X", Status: TaskOpen, Recurrence: RecurNone, LinkedEventID: &id})
		if !errors.Is(err, ErrInvalidReference) {
			t.Errorf("create with event %q: %v, want ErrInvalidReference", id, err)
		}
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM tasks`).Scan(&n); err != nil || n != 0 {
		t.Errorf("tasks written: %d, %v", n, err)
	}

	task, err := s.CreateTask(ctx, TaskInput{Title: "Y", Status: TaskOpen, Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	bad := "no-such-event"
	if _, err := s.UpdateTask(ctx, task.ID, replaceTask(TaskInput{Title: "Y2", Status: TaskOpen, Recurrence: RecurNone, LinkedEventID: &bad})); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("update with unknown event: %v, want ErrInvalidReference", err)
	}
	if got, _ := s.GetTask(ctx, task.ID); got.Title != "Y" || got.LinkedEvent != nil {
		t.Errorf("task changed by a refused update: %+v", got)
	}
}

// Deleting the event keeps the task and its link, shown as removed without the
// title and start of the deleted event; the task
// can still be edited without losing the link, and the link can be released.
func TestTaskLinkedEventDeleted(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	fest := newLinkTestEvent(t, s, "Sommerfest")
	in := TaskInput{Title: "Zelt bestellen", Status: TaskOpen, Recurrence: RecurNone, LinkedEventID: &fest.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteEvent(ctx, fest.ID, false); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("task gone with its event: %v", err)
	}
	// Deleted content does not reappear: only the id and the removed mark
	// are left, no title and no start.
	if l := got.LinkedEvent; l == nil || l.ID != fest.ID || !l.Removed || l.Title != "" || l.StartsAt != nil || l.AllDay {
		t.Fatalf("link to deleted event: %+v", l)
	}
	list, err := s.ListTasks(ctx, TaskFilterAll, "", time.Now())
	if err != nil || len(list) != 1 {
		t.Fatalf("task list: %+v, %v", list, err)
	}
	if l := list[0].LinkedEvent; l == nil || !l.Removed || l.Title != "" || l.StartsAt != nil {
		t.Fatalf("task list shows the deleted event: %+v", l)
	}

	// Changing the status keeps the (removed) link as it is.
	in.Status = TaskDone
	if got, err = s.UpdateTask(ctx, task.ID, replaceTask(in)); err != nil || got.Status != TaskDone || got.LinkedEvent == nil || !got.LinkedEvent.Removed {
		t.Fatalf("update with unchanged removed link: %+v, %v", got, err)
	}
	in.LinkedEventID = nil
	if got, err = s.UpdateTask(ctx, task.ID, replaceTask(in)); err != nil || got.LinkedEvent != nil {
		t.Fatalf("release removed link: %+v, %v", got, err)
	}
	// Once released, the deleted event cannot be linked again.
	in.LinkedEventID = &fest.ID
	if _, err := s.UpdateTask(ctx, task.ID, replaceTask(in)); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("relink deleted event: %v, want ErrInvalidReference", err)
	}
}

// A link to an event this device does not have (it came through sync before
// the event did) is shown as removed, without a title.
func TestTaskLinkedEventUnknown(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	task, err := s.CreateTask(ctx, TaskInput{Title: "Z", Status: TaskOpen, Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE tasks SET linked_event_id = 'elsewhere' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if l := got.LinkedEvent; l == nil || l.ID != "elsewhere" || !l.Removed || l.Title != "" || l.StartsAt != nil {
		t.Errorf("link to unknown event: %+v", l)
	}
}

// Finishing a recurring linked task creates the follow-up task with the same
// event link.
func TestTaskLinkedEventRecurring(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	training := newLinkTestEvent(t, s, "Training")
	due := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	in := TaskInput{Title: "Halle buchen", Status: TaskOpen, Recurrence: RecurWeekly, DueDate: &due, LinkedEventID: &training.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Status = TaskDone
	if _, err := s.UpdateTask(ctx, task.ID, replaceTask(in)); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListEventTasks(ctx, training.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("tasks of the event after finishing: %+v, %v", list, err)
	}
	var next *Task
	for i := range list {
		if list[i].ID != task.ID {
			next = &list[i]
		}
	}
	if next == nil || next.Status != TaskOpen || next.DueDate == nil || !next.DueDate.Equal(due.AddDate(0, 0, 7)) {
		t.Fatalf("follow-up task: %+v", next)
	}
	if l := next.LinkedEvent; l == nil || l.ID != training.ID || l.Removed {
		t.Errorf("follow-up link: %+v", l)
	}
}
