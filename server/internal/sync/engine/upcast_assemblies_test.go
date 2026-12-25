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

func eventOp(id, hlcStr, category string) op.Op {
	return op.Op{T: "events", PK: map[string]any{"id": id}, HLC: hlcStr,
		Set: map[string]any{"id": id, "title": "Versammlung", "category": category, "starts_at": "2026-03-01T18:00:00.000Z",
			"ends_at": "2026-03-01T20:00:00.000Z", "all_day": int64(0), "time_zone": "Europe/Berlin", "recurrence": "none",
			"created_at": "2026-01-01T00:00:00.000Z"}}
}

func assemblyOp(eventID, hlcStr string) op.Op {
	return op.Op{T: "assemblies", PK: map[string]any{"event_id": eventID}, HLC: hlcStr,
		Set: map[string]any{"event_id": eventID, "notice_days": int64(14), "created_at": "2026-01-01T00:00:00.000Z"}}
}

func agendaOp(id, eventID, hlcStr string) op.Op {
	return op.Op{T: "assembly_agenda_items", PK: map[string]any{"id": id}, HLC: hlcStr,
		Set: map[string]any{"id": id, "event_id": eventID, "position": int64(1), "title": "Begrüßung",
			"created_at": "2026-01-01T00:00:00.000Z"}}
}

// The schema that adds assemblies has an upcaster: ops of older versions pass
// unchanged, but an op of an older version that targets a new table or sets
// the new event category cannot come from an app of that version and is
// refused.
func TestUpcastAssemblies(t *testing.T) {
	if segment.SchemaVersion < assembliesSchema {
		t.Fatalf("SchemaVersion %d below the assemblies schema %d", segment.SchemaVersion, assembliesSchema)
	}
	ts := "0000019a1b2c-0001"
	for v := 1; v < assembliesSchema; v++ {
		plain := []op.Op{memberOp("m1", ts, 1), eventOp("e1", ts, "meeting")}
		got, err := upcastOps(v, []op.Op{memberOp("m1", ts, 1), eventOp("e1", ts, "meeting")})
		if err != nil || !reflect.DeepEqual(got, plain) {
			t.Errorf("schema %d: plain ops changed: %+v, %v", v, got, err)
		}
		for name, o := range map[string]op.Op{
			"assemblies":            assemblyOp("e1", ts),
			"assembly_agenda_items": agendaOp("a1", "e1", ts),
			"assembly":              eventOp("e1", ts, "assembly"),
		} {
			if _, err := upcastOps(v, []op.Op{o}); err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("schema %d: op with %s: %v", v, name, err)
			}
		}
	}
	// The same ops are valid from the schema that adds assemblies on.
	ops := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts), agendaOp("a1", "e1", ts)}
	if got, err := upcastOps(assembliesSchema, ops); err != nil || len(got) != 3 {
		t.Errorf("schema %d: %+v, %v", assembliesSchema, got, err)
	}
}

// A segment of any older schema that names a new table or the new category
// is rejected and nothing of it is applied.
func TestApplyOldSchemaSegmentWithAssembly(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for v := 1; v < assembliesSchema; v++ {
		for _, ops := range [][]op.Op{
			{eventOp("e1", ts, "assembly")},
			{eventOp("e1", ts, "meeting"), assemblyOp("e1", ts)},
			{eventOp("e1", ts, "meeting"), agendaOp("a1", "e1", ts)},
		} {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: v, ops: ops}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusQuarantined {
				t.Errorf("schema %d, %s: status %s, want %s", v, ops[len(ops)-1].T, st, StatusQuarantined)
			}
			if n := r.count(`SELECT (SELECT COUNT(*) FROM events) + (SELECT COUNT(*) FROM assemblies) + (SELECT COUNT(*) FROM assembly_agenda_items)`); n != 0 {
				t.Errorf("schema %d, %s: %d rows applied", v, ops[len(ops)-1].T, n)
			}
		}
	}
}

// A device of an older app version does not fail on an assembly: segments of
// the newer schema wait for an update of the app (§16) instead of being
// quarantined, and the device keeps its data and its other streams.
func TestNewerSchemaAssemblyWaits(t *testing.T) {
	ts := "0000019a1b2c-0001"
	mem := transport.NewMemory()
	a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	syncAll(a, w, r)
	a.member(1, "Ada", "Lovelace")

	// w runs a newer app: its schema is above r's.
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
		w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: segment.SchemaVersion + 1,
			ops: []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts), agendaOp("a1", "e1", ts)}}))
	for range DefaultMaxAttempts + 1 {
		syncAll(a, r)
	}
	if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != StatusWaiting {
		t.Errorf("newer schema: status %s, want %s", st, StatusWaiting)
	}
	if n := r.count(`SELECT COUNT(*) FROM events`); n != 0 {
		t.Errorf("%d events applied from a newer schema", n)
	}
	if n := r.count(`SELECT COUNT(*) FROM members WHERE number = 1`); n != 1 {
		t.Errorf("other streams stopped: %d members", n)
	}
}

// An assembly with its agenda created on one device reaches the others, and
// so do changes, reordering and deletion.
func TestAssemblySyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	start := time.Date(2026, 3, 20, 18, 0, 0, 0, time.UTC)
	ev, err := a.store.CreateEvent(ctx, store.EventInput{Title: "Jahreshauptversammlung", Category: store.EventAssembly,
		Start: start, End: start.Add(2 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	first, err := a.store.CreateAgendaItem(ctx, ev.ID, store.AgendaItemInput{Title: "Begrüßung"})
	if err != nil {
		t.Fatal(err)
	}
	second, err := a.store.CreateAgendaItem(ctx, ev.ID, store.AgendaItemInput{Title: "Wahlen"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.store.SetAssemblyNoticeDays(ctx, ev.ID, 21); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err := b.store.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.NoticeDays != 21 || len(got.Agenda) != 2 || got.Agenda[0].ID != first.ID || got.Agenda[1].ID != second.ID {
		t.Fatalf("b has %+v", got)
	}

	if _, err := b.store.ReorderAgenda(ctx, ev.ID, []string{second.ID, first.ID}); err != nil {
		t.Fatal(err)
	}
	if err := b.store.DeleteAgendaItem(ctx, ev.ID, first.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err = a.store.GetAssembly(ctx, ev.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Agenda) != 1 || got.Agenda[0].ID != second.ID {
		t.Errorf("a has %+v after reorder and delete on b", got.Agenda)
	}

	if err := a.store.DeleteEvent(ctx, ev.ID, true); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if n := b.count(`SELECT COUNT(*) FROM assemblies WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("b has %d live assemblies after the event was deleted", n)
	}
	if n := b.count(`SELECT COUNT(*) FROM assembly_agenda_items WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("b has %d live agenda items after the event was deleted", n)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b)
}
