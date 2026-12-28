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

// The schema that adds assemblies.voting_min_age has an upcaster: ops of
// older versions pass unchanged (the column has a default), but an op of an
// older version that names the column cannot come from an app of that
// version and is refused.
func TestUpcastVotingMinAge(t *testing.T) {
	if segment.SchemaVersion < votingMinAgeSchema {
		t.Fatalf("SchemaVersion %d below the voting schema %d", segment.SchemaVersion, votingMinAgeSchema)
	}
	ts := "0000019a1b2c-0001"
	withAge := assemblyOp("e1", ts)
	withAge.Set["voting_min_age"] = int64(18)
	for v := assembliesSchema; v < votingMinAgeSchema; v++ {
		plain := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts)}
		got, err := upcastOps(v, []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts)})
		if err != nil || !reflect.DeepEqual(got, plain) {
			t.Errorf("schema %d: plain ops changed: %+v, %v", v, got, err)
		}
	}
	// Before the assemblies schema the whole table is refused; after it, the
	// column.
	for v := 1; v < votingMinAgeSchema; v++ {
		want := "voting_min_age"
		if v < assembliesSchema {
			want = "assemblies"
		}
		if _, err := upcastOps(v, []op.Op{withAge}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("schema %d: op with voting_min_age: %v", v, err)
		}
	}
	// The same op is valid from the schema that adds the column on.
	if got, err := upcastOps(votingMinAgeSchema, []op.Op{withAge}); err != nil || got[0].Set["voting_min_age"] != int64(18) {
		t.Errorf("schema %d: %+v, %v", votingMinAgeSchema, got, err)
	}
}

// A segment of the schema before the column is still applied: its assembly
// gets the default minimum age 16. Such a segment that names the column is
// rejected and nothing of it is applied.
func TestApplyAssemblySegmentBeforeVotingMinAge(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name       string
		age        bool
		want       string
		assemblies int
	}{
		{name: "without minimum age", want: StatusOK, assemblies: 1},
		{name: "with minimum age", age: true, want: StatusQuarantined, assemblies: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			// Ops of a segment have ascending HLCs.
			as := assemblyOp("e1", "0000019a1b2c-0002")
			if tc.age {
				as.Set["voting_min_age"] = int64(18)
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: votingMinAgeSchema - 1,
					ops: []op.Op{eventOp("e1", ts, "assembly"), as}}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				var detail string
				_ = r.conn.QueryRow(`SELECT COALESCE(detail, '') FROM sync_streams WHERE device_id = ?`, w.dev.ID).Scan(&detail)
				t.Errorf("status %s (%s), want %s", st, detail, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM assemblies WHERE event_id = 'e1' AND voting_min_age = 16`); n != tc.assemblies {
				t.Errorf("assemblies with the default minimum age: %d, want %d", n, tc.assemblies)
			}
		})
	}
}

// A minimum age set on one device reaches the others.
func TestVotingMinAgeSyncs(t *testing.T) {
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
	syncAll(a, b)
	got, err := b.store.GetAssembly(ctx, ev.ID)
	if err != nil || got.VotingMinAge != store.DefaultVotingMinAge {
		t.Fatalf("b has %+v, %v", got, err)
	}

	age := 18
	if _, err := a.store.UpdateAssembly(ctx, ev.ID, store.AssemblyUpdate{VotingMinAge: &age}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err = b.store.GetAssembly(ctx, ev.ID)
	if err != nil || got.VotingMinAge != 18 || got.NoticeDays != store.DefaultNoticeDays {
		t.Fatalf("b has %+v, %v", got, err)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b)
}
