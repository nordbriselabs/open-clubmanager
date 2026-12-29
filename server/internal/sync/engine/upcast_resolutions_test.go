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

func resolutionOp(id, itemID, hlcStr string) op.Op {
	return op.Op{T: "assembly_resolutions", PK: map[string]any{"id": id}, HLC: hlcStr,
		Set: map[string]any{"id": id, "agenda_item_id": itemID, "text": "Der Vorstand wird entlastet.",
			"votes_yes": int64(20), "votes_no": int64(2), "votes_abstain": int64(1), "outcome": "adopted",
			"created_at": "2026-01-01T00:00:00.000Z"}}
}

// The schema that adds assembly_resolutions has an upcaster: ops of older
// versions pass unchanged, but an op of an older version that targets the
// new table cannot come from an app of that version and is refused.
func TestUpcastResolutions(t *testing.T) {
	if segment.SchemaVersion < resolutionsSchema {
		t.Fatalf("SchemaVersion %d below the resolutions schema %d", segment.SchemaVersion, resolutionsSchema)
	}
	// The table came after the quorum columns (#321, version 7): an app of
	// version 7 knows the quorum but not the resolutions.
	if resolutionsSchema != 8 || quorumSchema != 7 {
		t.Fatalf("resolutions schema %d, quorum schema %d; want 8 and 7", resolutionsSchema, quorumSchema)
	}
	if _, err := upcastOps(quorumSchema, []op.Op{resolutionOp("r1", "i1", "0000019a1b2c-0001")}); err == nil || !strings.Contains(err.Error(), "assembly_resolutions") {
		t.Errorf("schema 7: op on assembly_resolutions accepted: %v", err)
	}
	ts := "0000019a1b2c-0001"
	for v := assembliesSchema; v < resolutionsSchema; v++ {
		plain := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts), agendaOp("i1", "e1", ts)}
		got, err := upcastOps(v, []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts), agendaOp("i1", "e1", ts)})
		if err != nil || !reflect.DeepEqual(got, plain) {
			t.Errorf("schema %d: plain ops changed: %+v, %v", v, got, err)
		}
	}
	for v := 1; v < resolutionsSchema; v++ {
		if _, err := upcastOps(v, []op.Op{resolutionOp("r1", "i1", ts)}); err == nil || !strings.Contains(err.Error(), "assembly_resolutions") {
			t.Errorf("schema %d: op on assembly_resolutions: %v", v, err)
		}
	}
	if got, err := upcastOps(resolutionsSchema, []op.Op{resolutionOp("r1", "i1", ts)}); err != nil || len(got) != 1 {
		t.Errorf("schema %d: %+v, %v", resolutionsSchema, got, err)
	}
}

// A segment of the schema before the table that writes a resolution cannot
// come from an older app: it is quarantined and nothing of it is applied.
// Without the resolution the same segment is applied.
func TestApplySegmentBeforeResolutions(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name        string
		resolution  bool
		want        string
		agendaItems int
	}{
		{name: "agenda only", want: StatusOK, agendaItems: 1},
		{name: "with resolution", resolution: true, want: StatusQuarantined, agendaItems: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			ops := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", "0000019a1b2c-0002"), agendaOp("i1", "e1", "0000019a1b2c-0003")}
			if tc.resolution {
				ops = append(ops, resolutionOp("r1", "i1", "0000019a1b2c-0004"))
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: resolutionsSchema - 1, ops: ops}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				t.Errorf("status %s, want %s", st, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM assembly_agenda_items WHERE id = 'i1'`); n != tc.agendaItems {
				t.Errorf("agenda items: %d, want %d", n, tc.agendaItems)
			}
			if n := r.count(`SELECT COUNT(*) FROM assembly_resolutions`); n != 0 {
				t.Errorf("%d resolutions applied", n)
			}
		})
	}
}

// A resolution recorded on one device reaches the others, as do changes and
// its deletion.
func TestResolutionsSync(t *testing.T) {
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
	item, err := a.store.CreateAgendaItem(ctx, ev.ID, store.AgendaItemInput{Title: "Entlastung"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.store.CreateResolution(ctx, ev.ID, item.ID, store.ResolutionInput{Text: "Entlastung des Vorstands",
		VotesYes: 30, VotesNo: 2, VotesAbstain: 4, Outcome: store.OutcomeAdopted})
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err := b.store.ListResolutions(ctx, ev.ID)
	if err != nil || len(got) != 1 || got[0].ID != res.ID || got[0].VotesYes != 30 || got[0].Outcome != store.OutcomeAdopted {
		t.Fatalf("b has %+v, %v", got, err)
	}

	if _, err := b.store.UpdateResolution(ctx, ev.ID, res.ID, store.ResolutionInput{Text: "Entlastung des Vorstands",
		VotesYes: 10, VotesNo: 12, VotesAbstain: 4, Outcome: store.OutcomeRejected}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err = a.store.ListResolutions(ctx, ev.ID)
	if err != nil || len(got) != 1 || got[0].VotesNo != 12 || got[0].Outcome != store.OutcomeRejected {
		t.Fatalf("a has %+v, %v", got, err)
	}

	if err := a.store.DeleteAgendaItem(ctx, ev.ID, item.ID); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	if n := b.count(`SELECT COUNT(*) FROM assembly_resolutions WHERE deleted_at IS NULL`); n != 0 {
		t.Errorf("b keeps %d live resolutions of a deleted agenda item", n)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b)
}
