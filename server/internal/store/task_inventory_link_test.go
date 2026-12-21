package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func newLinkTestItem(t *testing.T, s *Store, name string) Item {
	t.Helper()
	it, err := s.CreateItem(context.Background(), ItemInput{Name: name, Category: "Fest", Quantity: 1, Location: "Lager"})
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// A task can be linked to an inventory item, the link shows the item's name,
// it can be changed and released again, and the item lists its tasks.
func TestTaskLinkedInventory(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	tent := newLinkTestItem(t, s, "Zelt")
	mower := newLinkTestItem(t, s, "Rasenmäher")

	in := TaskInput{Title: "Zelt prüfen", Status: TaskOpen, Recurrence: RecurNone, LinkedInventoryItemID: &tent.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if l := task.LinkedInventoryItem; l == nil || l.ID != tent.ID || l.Name != "Zelt" || l.Removed {
		t.Fatalf("linked item after create: %+v", l)
	}
	other, err := s.CreateTask(ctx, TaskInput{Title: "Ohne Gegenstand", Status: TaskOpen, Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	if other.LinkedInventoryItem != nil {
		t.Errorf("task without link: %+v", other.LinkedInventoryItem)
	}

	list, err := s.ListInventoryItemTasks(ctx, tent.ID)
	if err != nil || len(list) != 1 || list[0].ID != task.ID {
		t.Fatalf("tasks of the item: %+v, %v", list, err)
	}

	in.LinkedInventoryItemID = &mower.ID
	if task, err = s.UpdateTask(ctx, task.ID, in); err != nil || task.LinkedInventoryItem == nil || task.LinkedInventoryItem.ID != mower.ID {
		t.Fatalf("relink: %+v, %v", task.LinkedInventoryItem, err)
	}
	if list, _ := s.ListInventoryItemTasks(ctx, tent.ID); len(list) != 0 {
		t.Errorf("old item still lists the task: %+v", list)
	}

	in.LinkedInventoryItemID = nil
	if task, err = s.UpdateTask(ctx, task.ID, in); err != nil || task.LinkedInventoryItem != nil {
		t.Fatalf("release: %+v, %v", task.LinkedInventoryItem, err)
	}
	if list, _ := s.ListInventoryItemTasks(ctx, mower.ID); len(list) != 0 {
		t.Errorf("released task still listed: %+v", list)
	}
}

// KeepLinkedInventoryItem leaves the stored link as it is, whatever
// LinkedInventoryItemID says: clients that do not know the field do not
// release a link set on another device. On create it means no link.
func TestTaskLinkedInventoryKeep(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	tent := newLinkTestItem(t, s, "Zelt")
	task, err := s.CreateTask(ctx, TaskInput{Title: "Zelt prüfen", Status: TaskOpen, Recurrence: RecurNone, LinkedInventoryItemID: &tent.ID})
	if err != nil {
		t.Fatal(err)
	}
	got, err := s.UpdateTask(ctx, task.ID, TaskInput{Title: "Zelt flicken", Status: TaskInProgress, Recurrence: RecurNone, KeepLinkedInventoryItem: true})
	if err != nil || got.Title != "Zelt flicken" || got.LinkedInventoryItem == nil || got.LinkedInventoryItem.ID != tent.ID {
		t.Fatalf("update keeping the link: %+v, %v", got, err)
	}
	created, err := s.CreateTask(ctx, TaskInput{Title: "Neu", Status: TaskOpen, Recurrence: RecurNone,
		LinkedInventoryItemID: &tent.ID, KeepLinkedInventoryItem: true})
	if err != nil || created.LinkedInventoryItem != nil {
		t.Errorf("create with keep: %+v, %v", created.LinkedInventoryItem, err)
	}
}

// A link must name a live item: unknown and deleted items are refused and
// nothing is written.
func TestTaskLinkedInventoryInvalid(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	gone := newLinkTestItem(t, s, "Kaputt")
	if err := s.DeleteItem(ctx, gone.ID); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"no-such-item", gone.ID} {
		_, err := s.CreateTask(ctx, TaskInput{Title: "X", Status: TaskOpen, Recurrence: RecurNone, LinkedInventoryItemID: &id})
		if !errors.Is(err, ErrInvalidReference) {
			t.Errorf("create with item %q: %v, want ErrInvalidReference", id, err)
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
	bad := "no-such-item"
	if _, err := s.UpdateTask(ctx, task.ID, TaskInput{Title: "Y2", Status: TaskOpen, Recurrence: RecurNone, LinkedInventoryItemID: &bad}); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("update with unknown item: %v, want ErrInvalidReference", err)
	}
	if got, _ := s.GetTask(ctx, task.ID); got.Title != "Y" || got.LinkedInventoryItem != nil {
		t.Errorf("task changed by a refused update: %+v", got)
	}
}

// Deleting the item keeps the task and its link, shown as removed without the
// name of the deleted item; the task can still be edited without losing the
// link, and the link can be released but not set anew.
func TestTaskLinkedInventoryDeleted(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	tent := newLinkTestItem(t, s, "Zelt")
	in := TaskInput{Title: "Zelt prüfen", Status: TaskOpen, Recurrence: RecurNone, LinkedInventoryItemID: &tent.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteItem(ctx, tent.ID); err != nil {
		t.Fatal(err)
	}

	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("task gone with its item: %v", err)
	}
	if l := got.LinkedInventoryItem; l == nil || l.ID != tent.ID || !l.Removed || l.Name != "" {
		t.Fatalf("link to deleted item: %+v", l)
	}
	list, err := s.ListTasks(ctx, TaskFilterAll, "", time.Now())
	if err != nil || len(list) != 1 {
		t.Fatalf("task list: %+v, %v", list, err)
	}
	if l := list[0].LinkedInventoryItem; l == nil || !l.Removed || l.Name != "" {
		t.Fatalf("task list shows the deleted item: %+v", l)
	}

	in.Status = TaskDone
	if got, err = s.UpdateTask(ctx, task.ID, in); err != nil || got.Status != TaskDone || got.LinkedInventoryItem == nil || !got.LinkedInventoryItem.Removed {
		t.Fatalf("update with unchanged removed link: %+v, %v", got, err)
	}
	in.LinkedInventoryItemID = nil
	if got, err = s.UpdateTask(ctx, task.ID, in); err != nil || got.LinkedInventoryItem != nil {
		t.Fatalf("release removed link: %+v, %v", got, err)
	}
	in.LinkedInventoryItemID = &tent.ID
	if _, err := s.UpdateTask(ctx, task.ID, in); !errors.Is(err, ErrInvalidReference) {
		t.Errorf("relink deleted item: %v, want ErrInvalidReference", err)
	}
}

// A link to an item this device does not have (synced before the item, or
// the device's role lacks the scope inventory) is shown as removed.
func TestTaskLinkedInventoryUnknown(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	task, err := s.CreateTask(ctx, TaskInput{Title: "Z", Status: TaskOpen, Recurrence: RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`UPDATE tasks SET linked_inventory_id = 'elsewhere' WHERE id = ?`, task.ID); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, task.ID)
	if err != nil {
		t.Fatal(err)
	}
	if l := got.LinkedInventoryItem; l == nil || l.ID != "elsewhere" || !l.Removed || l.Name != "" {
		t.Errorf("link to unknown item: %+v", l)
	}
	if list, err := s.ListInventoryItemTasks(ctx, "elsewhere"); err != nil || len(list) != 1 {
		t.Errorf("tasks of the unknown item: %+v, %v", list, err)
	}
}

// Finishing a recurring linked task creates the follow-up task with the same
// item link, also when the update kept the link without naming it.
func TestTaskLinkedInventoryRecurring(t *testing.T) {
	ctx := context.Background()
	s, _ := newTestStore(t)
	mower := newLinkTestItem(t, s, "Rasenmäher")
	due := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	in := TaskInput{Title: "Rasenmäher warten", Status: TaskOpen, Recurrence: RecurMonthly, DueDate: &due, LinkedInventoryItemID: &mower.ID}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Status, in.LinkedInventoryItemID, in.KeepLinkedInventoryItem = TaskDone, nil, true
	if _, err := s.UpdateTask(ctx, task.ID, in); err != nil {
		t.Fatal(err)
	}
	list, err := s.ListInventoryItemTasks(ctx, mower.ID)
	if err != nil || len(list) != 2 {
		t.Fatalf("tasks of the item after finishing: %+v, %v", list, err)
	}
	var next *Task
	for i := range list {
		if list[i].ID != task.ID {
			next = &list[i]
		}
	}
	if next == nil || next.Status != TaskOpen || next.DueDate == nil || !next.DueDate.Equal(due.AddDate(0, 1, 0)) {
		t.Fatalf("follow-up task: %+v", next)
	}
	if l := next.LinkedInventoryItem; l == nil || l.ID != mower.ID || l.Removed {
		t.Errorf("follow-up link: %+v", l)
	}
}
