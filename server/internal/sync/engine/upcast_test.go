package engine

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Every schema version below the current one has an upcaster, so segments of
// any older app can be applied (§16).
func TestUpcasterForEveryOlderSchema(t *testing.T) {
	if segment.SchemaVersion < 3 {
		t.Fatalf("SchemaVersion = %d, want at least 3 (members.gender, tasks.linked_event_id)", segment.SchemaVersion)
	}
	for v := 1; v < segment.SchemaVersion; v++ {
		if upcasters[v] == nil {
			t.Errorf("no upcaster from schema %d", v)
		}
	}
}

func taskOp(id, ts string, set map[string]any) op.Op {
	return op.Op{T: "tasks", PK: map[string]any{"id": id}, HLC: ts, Set: set}
}

// Schema 2 adds members.gender. Ops of schema 1 pass both upcasters unchanged
// (the column is optional, a missing value means "not given"); a schema 1 op
// naming the column cannot come from an app of that version and is refused.
func TestUpcastSchema1(t *testing.T) {
	ts := "0000019a1b2c-0001"
	old := []op.Op{memberOp("m1", ts, 1),
		{T: "members", PK: map[string]any{"id": "m2"}, HLC: ts, Set: map[string]any{"comment": "x"}},
		{T: "roles", PK: map[string]any{"id": "r1"}, HLC: ts, Set: map[string]any{"id": "r1", "name": "gender"}},
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none"})}
	want := []op.Op{memberOp("m1", ts, 1),
		{T: "members", PK: map[string]any{"id": "m2"}, HLC: ts, Set: map[string]any{"comment": "x"}},
		{T: "roles", PK: map[string]any{"id": "r1"}, HLC: ts, Set: map[string]any{"id": "r1", "name": "gender"}},
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none"})}
	got, err := upcastOps(1, old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("upcast changed schema 1 ops: %+v", got)
	}

	withGender := memberOp("m3", ts, 3)
	withGender.Set["gender"] = "female"
	if _, err := upcastOps(1, []op.Op{withGender}); err == nil || !strings.Contains(err.Error(), "gender") {
		t.Errorf("schema 1 op with gender: %v", err)
	}
	// The same op is valid in schema 2.
	if got, err := upcastOps(2, []op.Op{withGender}); err != nil || got[0].Set["gender"] != "female" {
		t.Errorf("schema 2 op with gender: %+v, %v", got, err)
	}
}

// Schema 3 adds tasks.linked_event_id. Ops of schema 2 pass unchanged (the
// column is optional, a missing value means "no link"); a schema 2 (or older)
// op naming the column cannot come from an app of that version and is refused.
func TestUpcastSchema2TaskLinkedEvent(t *testing.T) {
	ts := "0000019a1b2c-0001"
	old := []op.Op{
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none"}),
		taskOp("t2", ts, map[string]any{"status": "done"}),
		{T: "events", PK: map[string]any{"id": "e1"}, HLC: ts, Set: map[string]any{"title": "linked_event_id"}},
	}
	want := []op.Op{
		taskOp("t1", ts, map[string]any{"id": "t1", "title": "Zelt", "status": "open", "recurrence": "none"}),
		taskOp("t2", ts, map[string]any{"status": "done"}),
		{T: "events", PK: map[string]any{"id": "e1"}, HLC: ts, Set: map[string]any{"title": "linked_event_id"}},
	}
	got, err := upcastOps(2, old)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("upcast changed schema 2 ops: %+v", got)
	}

	linked := taskOp("t3", ts, map[string]any{"linked_event_id": "e1"})
	for _, from := range []int{1, 2} {
		if _, err := upcastOps(from, []op.Op{linked}); err == nil || !strings.Contains(err.Error(), "linked_event_id") {
			t.Errorf("schema %d op with linked_event_id: %v", from, err)
		}
	}
	// The same op is valid in schema 3.
	if got, err := upcastOps(3, []op.Op{linked}); err != nil || got[0].Set["linked_event_id"] != "e1" {
		t.Errorf("schema 3 op with linked_event_id: %+v, %v", got, err)
	}
}

// A segment written by an app of schema 1 is still applied: its member gets
// no gender. A schema 1 segment that names the gender column is rejected.
func TestApplySchema1Segment(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name    string
		gender  bool
		want    string
		members int
	}{
		{name: "without gender", want: StatusOK, members: 1},
		{name: "with gender", gender: true, want: StatusQuarantined, members: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			o := memberOp("m1", ts, 1)
			if tc.gender {
				o.Set["gender"] = "male"
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: 1, ops: []op.Op{o}}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				t.Errorf("status %s, want %s", st, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM members WHERE id = 'm1' AND gender IS NULL`); n != tc.members {
				t.Errorf("members without gender: %d, want %d", n, tc.members)
			}
		})
	}
}

// A segment written by an app of schema 2 is still applied: its task gets no
// link. A schema 2 segment that names the new column is rejected.
func TestApplySchema2TaskSegment(t *testing.T) {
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
				o.Set["linked_event_id"] = "e1"
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: 2, ops: []op.Op{o}}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				t.Errorf("status %s, want %s", st, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM tasks WHERE id = 't1' AND linked_event_id IS NULL`); n != tc.tasks {
				t.Errorf("tasks without link: %d, want %d", n, tc.tasks)
			}
		})
	}
}

// A gender entered on one device reaches the others, also when it is cleared
// again, and existing members joining with a snapshot keep theirs.
func TestGenderSyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
	female := "female"
	before, err := a.store.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Before", Gender: &female})
	if err != nil {
		t.Fatal(err)
	}
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	gender := "diverse"
	m, err := a.store.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Kim", LastName: "Synced", Gender: &gender})
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if n := b.count(`SELECT COUNT(*) FROM members WHERE (id = ? AND gender = 'female') OR (id = ? AND gender = 'diverse')`, before.ID, m.ID); n != 2 {
		t.Fatalf("b has %d members with the synced gender", n)
	}

	if _, err := b.store.UpdateMember(ctx, m.ID, store.MemberInput{Number: 2, FirstName: "Kim", LastName: "Synced"}); err != nil {
		t.Fatal(err)
	}
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	// Only the genders are compared: updated_at of a member created before
	// the club is not what this test is about.
	for _, n := range []*node{a, b, c} {
		if got := n.rows(`SELECT number, gender FROM members ORDER BY number`); got != "number=1 gender=female \nnumber=2 gender=<nil> \n" {
			t.Errorf("%s: %q", n.name, got)
		}
	}
}

// A link set on one device reaches the others, also when it is released
// again, and deleting the event elsewhere keeps the task and its link.
func TestTaskLinkedEventSyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	start := time.Date(2026, 7, 4, 14, 0, 0, 0, time.UTC)
	ev, err := a.store.CreateEvent(ctx, store.EventInput{Title: "Sommerfest", Category: "festival", Start: start,
		End: start, TimeZone: "UTC", Recurrence: "none"})
	if err != nil {
		t.Fatal(err)
	}
	in := store.TaskInput{Title: "Zelt", Status: store.TaskOpen, Recurrence: store.RecurNone, LinkedEventID: &ev.ID}
	task, err := a.store.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err := b.store.GetTask(ctx, task.ID)
	if err != nil || got.LinkedEvent == nil || got.LinkedEvent.ID != ev.ID || got.LinkedEvent.Removed {
		t.Fatalf("b: %+v, %v", got.LinkedEvent, err)
	}

	if err := b.store.DeleteEvent(ctx, ev.ID, false); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if got, err := a.store.GetTask(ctx, task.ID); err != nil || got.LinkedEvent == nil || !got.LinkedEvent.Removed {
		t.Fatalf("a after the event was deleted on b: %+v, %v", got.LinkedEvent, err)
	}

	if _, err := a.store.UpdateTask(ctx, task.ID, func(in *store.TaskInput) error { in.LinkedEventID = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if got, err := b.store.GetTask(ctx, task.ID); err != nil || got.LinkedEvent != nil {
		t.Errorf("b after release: %+v, %v", got.LinkedEvent, err)
	}
}
