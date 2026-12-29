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
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Schema 11 adds assembly_resolutions.election_role_id and
// election_member_id. Ops of schema 10 pass unchanged (the columns are
// optional, missing values mean "no election"); a schema 10 (or older) op
// naming one of them cannot come from an app of that version and is refused.
func TestUpcastSchema10ResolutionElection(t *testing.T) {
	if resolutionElectionSchema != taskInventorySchema+1 {
		t.Fatalf("resolutionElectionSchema = %d, want %d", resolutionElectionSchema, taskInventorySchema+1)
	}
	ts := "0000019a1b2c-0001"
	plain := func() []op.Op {
		return []op.Op{resolutionOp("r1", "i1", ts),
			{T: "roles", PK: map[string]any{"id": "x"}, HLC: ts, Set: map[string]any{"name": "election_role_id"}}}
	}
	got, err := upcastOps(taskInventorySchema, plain())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, plain()) {
		t.Errorf("upcast changed schema 10 ops: %+v", got)
	}

	for _, col := range []string{"election_role_id", "election_member_id"} {
		o := resolutionOp("r2", "i1", ts)
		o.Set[col] = "x"
		for _, from := range []int{resolutionsSchema, purgeSchema, taskInventorySchema} {
			if _, err := upcastOps(from, []op.Op{o}); err == nil || !strings.Contains(err.Error(), col) {
				t.Errorf("schema %d op with %s: %v", from, col, err)
			}
		}
		// Clearing the election (null) names the column as well.
		cleared := op.Op{T: "assembly_resolutions", PK: map[string]any{"id": "r2"}, HLC: ts, Set: map[string]any{col: nil}}
		if _, err := upcastOps(taskInventorySchema, []op.Op{cleared}); err == nil {
			t.Errorf("schema 10 op clearing %s was accepted", col)
		}
		if got, err := upcastOps(resolutionElectionSchema, []op.Op{o}); err != nil || got[0].Set[col] != "x" {
			t.Errorf("schema 11 op with %s: %+v, %v", col, got, err)
		}
	}
}

// A segment written by an app of schema 10 is still applied: its resolution
// is no election. A schema 10 segment that names a new column is rejected.
func TestApplySchema10ResolutionSegment(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name        string
		election    bool
		want        string
		resolutions int
	}{
		{name: "without election", want: StatusOK, resolutions: 1},
		{name: "with election", election: true, want: StatusQuarantined, resolutions: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			res := resolutionOp("res1", "i1", "0000019a1b2c-0004")
			if tc.election {
				res.Set["election_role_id"], res.Set["election_member_id"] = "role1", "m1"
			}
			ops := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", "0000019a1b2c-0002"), agendaOp("i1", "e1", "0000019a1b2c-0003"), res}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: taskInventorySchema, ops: ops}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				t.Errorf("status %s, want %s", st, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM assembly_resolutions WHERE id = 'res1' AND election_role_id IS NULL AND election_member_id IS NULL`); n != tc.resolutions {
				t.Errorf("resolutions without election: %d, want %d", n, tc.resolutions)
			}
		})
	}
}

// An election marked on one device reaches the other; taking it over there
// syncs the role assignment back, and the previous holder is removed on
// both devices only because that was asked for.
func TestResolutionElectionSyncs(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)

	role, err := a.store.CreateNamed(ctx, store.Roles, "Kassenwart")
	if err != nil {
		t.Fatal(err)
	}
	old, err := a.store.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Otto", LastName: "Alt", RoleIDs: &[]string{role.ID}})
	if err != nil {
		t.Fatal(err)
	}
	elected, err := a.store.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Erika", LastName: "Neu"})
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 3, 20, 18, 0, 0, 0, time.UTC)
	ev, err := a.store.CreateEvent(ctx, store.EventInput{Title: "Jahreshauptversammlung", Category: store.EventAssembly,
		Start: start, End: start.Add(2 * time.Hour), TimeZone: "Europe/Berlin", Recurrence: store.RecurNone})
	if err != nil {
		t.Fatal(err)
	}
	item, err := a.store.CreateAgendaItem(ctx, ev.ID, store.AgendaItemInput{Title: "Wahlen"})
	if err != nil {
		t.Fatal(err)
	}
	res, err := a.store.CreateResolution(ctx, ev.ID, item.ID, store.ResolutionInput{Text: "Wahl Kassenwart",
		VotesYes: 30, VotesNo: 2, Outcome: store.OutcomeAdopted, Election: &store.Election{RoleID: role.ID, MemberID: elected.ID}})
	if err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err := b.store.ListResolutions(ctx, ev.ID)
	if err != nil || len(got) != 1 || got[0].Election == nil || got[0].Election.MemberID != elected.ID || got[0].Election.RoleName != "Kassenwart" {
		t.Fatalf("b has %+v, %v", got, err)
	}

	if _, err := b.store.ApplyElection(ctx, ev.ID, res.ID, store.ApplyElectionInput{Confirm: true, RemovePreviousHolders: true}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	holders, err := a.store.NamedMembers(ctx, store.Roles, role.ID)
	if err != nil || len(holders) != 1 || holders[0].ID != elected.ID {
		t.Fatalf("a: holders %+v, %v; want only %s (not %s)", holders, err, elected.ID, old.ID)
	}
	if got, _ := a.store.ListResolutions(ctx, ev.ID); len(got) != 1 || got[0].Election == nil || !got[0].Election.Held {
		t.Errorf("a: election not held after sync: %+v", got)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b)
}
