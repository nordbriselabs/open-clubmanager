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

// The schema that adds assemblies.quorum_kind and quorum_value has an
// upcaster: ops of older versions pass unchanged (the columns have
// defaults), but an op of an older version that names one of them cannot
// come from an app of that version and is refused.
func TestUpcastQuorum(t *testing.T) {
	if segment.SchemaVersion < quorumSchema {
		t.Fatalf("SchemaVersion %d below the quorum schema %d", segment.SchemaVersion, quorumSchema)
	}
	ts := "0000019a1b2c-0001"
	for v := assembliesSchema; v < quorumSchema; v++ {
		plain := []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts)}
		got, err := upcastOps(v, []op.Op{eventOp("e1", ts, "assembly"), assemblyOp("e1", ts)})
		if err != nil || !reflect.DeepEqual(got, plain) {
			t.Errorf("schema %d: plain ops changed: %+v, %v", v, got, err)
		}
	}
	for _, column := range []string{"quorum_kind", "quorum_value"} {
		with := assemblyOp("e1", ts)
		with.Set[column] = "percent"
		if column == "quorum_value" {
			with.Set[column] = int64(50)
		}
		// Before the assemblies schema the whole table is refused; after
		// it, the column.
		for v := 1; v < quorumSchema; v++ {
			want := column
			if v < assembliesSchema {
				want = "assemblies"
			}
			if _, err := upcastOps(v, []op.Op{with}); err == nil || !strings.Contains(err.Error(), want) {
				t.Errorf("schema %d: op with %s: %v", v, column, err)
			}
		}
		if got, err := upcastOps(quorumSchema, []op.Op{with}); err != nil || got[0].Set[column] != with.Set[column] {
			t.Errorf("schema %d with %s: %+v, %v", quorumSchema, column, got, err)
		}
	}
}

// A segment of the schema before the quorum is still applied: its assembly
// gets no quorum. Such a segment that names a quorum column is rejected and
// nothing of it is applied.
func TestApplyAssemblySegmentBeforeQuorum(t *testing.T) {
	t.Parallel()
	ts := "0000019a1b2c-0001"
	for _, tc := range []struct {
		name       string
		quorum     bool
		want       string
		assemblies int
	}{
		{name: "without quorum", want: StatusOK, assemblies: 1},
		{name: "with quorum", quorum: true, want: StatusQuarantined, assemblies: 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			a.admit(w, acl.RoleBoard)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)

			as := assemblyOp("e1", "0000019a1b2c-0002")
			as.Set["voting_min_age"] = int64(18)
			if tc.quorum {
				as.Set["quorum_kind"] = "count"
				as.Set["quorum_value"] = int64(7)
			}
			mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
				w.craft(craft{scope: db.ScopeMembersCore, seq: 1, schema: quorumSchema - 1,
					ops: []op.Op{eventOp("e1", ts, "assembly"), as}}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			if st, _ := r.stream(w.dev.ID, db.ScopeMembersCore); st != tc.want {
				var detail string
				_ = r.conn.QueryRow(`SELECT COALESCE(detail, '') FROM sync_streams WHERE device_id = ?`, w.dev.ID).Scan(&detail)
				t.Errorf("status %s (%s), want %s", st, detail, tc.want)
			}
			if n := r.count(`SELECT COUNT(*) FROM assemblies WHERE event_id = 'e1' AND quorum_kind = 'none' AND quorum_value = 0`); n != tc.assemblies {
				t.Errorf("assemblies without quorum: %d, want %d", n, tc.assemblies)
			}
		})
	}
}

// A quorum set on one device reaches the others.
func TestQuorumSyncs(t *testing.T) {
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
	if err != nil || got.Quorum != (store.Quorum{Kind: store.QuorumNone}) {
		t.Fatalf("b has %+v, %v", got, err)
	}

	q := store.Quorum{Kind: store.QuorumPercent, Value: 25}
	if _, err := a.store.UpdateAssembly(ctx, ev.ID, store.AssemblyUpdate{Quorum: &q}); err != nil {
		t.Fatal(err)
	}
	syncAll(a, b)
	got, err = b.store.GetAssembly(ctx, ev.ID)
	if err != nil || got.Quorum != q || got.VotingMinAge != store.DefaultVotingMinAge {
		t.Fatalf("b has %+v, %v", got, err)
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, b)
}
