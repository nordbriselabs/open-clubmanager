package engine

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Schema 10 adds tasks.linked_inventory_id. Ops of schema 9 pass unchanged
// (the column is optional, a missing value means "no link"); a schema 9 (or
// older) op naming the column cannot come from an app of that version and is
// refused.
func TestUpcastSchema9TaskLinkedInventory(t *testing.T) {
	if taskInventorySchema != purgeSchema+1 {
		t.Fatalf("taskInventorySchema = %d, want %d", taskInventorySchema, purgeSchema+1)
	}
	ts := "0000019a1b2c-0001"
	old := []op.Op{
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none", "linked_event_id": "e1"}),
		taskOp("t2", ts, map[string]any{"status": "done"}),
		{T: "inventory_items", PK: map[string]any{"id": "i1"}, HLC: ts, Set: map[string]any{"name": "linked_inventory_id"}},
	}
	want := []op.Op{
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none", "linked_event_id": "e1"}),
		taskOp("t2", ts, map[string]any{"status": "done"}),
		{T: "inventory_items", PK: map[string]any{"id": "i1"}, HLC: ts, Set: map[string]any{"name": "linked_inventory_id"}},
	}
	got, err := upcastOps(purgeSchema, old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("upcast changed schema 9 ops: %+v", got)
	}

	linked := taskOp("t3", ts, map[string]any{"linked_inventory_id": "i1"})
	for _, from := range []int{1, 3, purgeSchema} {
		if _, err := upcastOps(from, []op.Op{linked}); err == nil || !strings.Contains(err.Error(), "linked_inventory_id") {
			t.Errorf("schema %d op with linked_inventory_id: %v", from, err)
		}
	}
	// Releasing the link (null) names the column as well.
	released := taskOp("t3", ts, map[string]any{"linked_inventory_id": nil})
	if _, err := upcastOps(purgeSchema, []op.Op{released}); err == nil {
		t.Error("schema 9 op releasing linked_inventory_id was accepted")
	}
	// The same op is valid in schema 10.
	if got, err := upcastOps(taskInventorySchema, []op.Op{linked}); err != nil || got[0].Set["linked_inventory_id"] != "i1" {
		t.Errorf("schema 10 op with linked_inventory_id: %+v, %v", got, err)
	}
}

// A segment written by an app of schema 9 is still applied: its task gets no
// item link. A schema 9 segment that names the new column is rejected.
func TestApplySchema9TaskSegment(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name   string
		linked bool
		want   string
		tasks  int
	}{
		{name: "without link", want: StatusOK, tasks: 1},
		{name: "with link", linked: true, want: StatusQuarantined, tasks: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			o := taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none",
				"created_at": "2026-01-01T00:00:00.000Z"})
			if tc.linked {
				o.Set["linked_inventory_id"] = "i1"
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: purgeSchema, ops: []op.Op{o}}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				t.Errorf("status %s, want %s", st, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_inventory_id IS NULL`); n != tc.tasks {
				t.Errorf("tasks without link: %d, want %d", n, tc.tasks)
			}
		})
	}
}

// A link set on one device reaches the others (the task in members.core, the
// item in inventory), also when it is released again; deleting the item
// elsewhere keeps the task and its link, and an edit that keeps the link
// does not release it on the other device.
func TestTaskLinkedInventorySyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	item, err := a.store.CreateItem(ctx, store.ItemInput{Name: "Zelt", Category: "Fest", Quantity: 1, Location: "Lager"})
	if err != nil {
		t.Fatal(err)
	}
	in := store.TaskInput{Title: "Zelt prüfen", Status: store.TaskOpen, Recurrence: store.RecurNone, LinkedInventoryItemID: &item.ID}
	task, err := a.store.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err := b.store.GetTask(ctx, task.ID)
	if l := got.LinkedInventoryItem; err != nil || l == nil || l.ID != item.ID || l.Name != "Zelt" || l.Removed {
		t.Fatalf("b: %+v, %v", got.LinkedInventoryItem, err)
	}
	if list, err := b.store.ListInventoryItemTasks(ctx, item.ID); err != nil || len(list) != 1 {
		t.Fatalf("b, tasks of the item: %+v, %v", list, err)
	}

	if err := b.store.DeleteItem(ctx, item.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := b.store.UpdateTask(ctx, task.ID, store.TaskInput{Title: "Zelt ersetzen", Status: store.TaskOpen,
		Recurrence: store.RecurNone, KeepLinkedInventoryItem: true}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err = a.store.GetTask(ctx, task.ID)
	if l := got.LinkedInventoryItem; err != nil || got.Title != "Zelt ersetzen" || l == nil || l.ID != item.ID || !l.Removed {
		t.Fatalf("a after the item was deleted on b: %+v, %v", got, err)
	}

	in.LinkedInventoryItemID = nil
	if _, err := a.store.UpdateTask(ctx, task.ID, in); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if got, err := b.store.GetTask(ctx, task.ID); err != nil || got.LinkedInventoryItem != nil {
		t.Errorf("b after release: %+v, %v", got.LinkedInventoryItem, err)
	}
}
