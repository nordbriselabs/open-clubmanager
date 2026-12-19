package engine

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

func purgeOp(table string, pk map[string]any, hlcStr string) op.Op {
	return op.Op{T: table, PK: pk, HLC: hlcStr, Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{"*"}}
}

func hlcAt(t time.Time, counter int) string {
	return fmt.Sprintf("%012x-%04x", t.UnixMilli(), counter)
}

// The schema that introduces purges has an upcaster: ops of older versions
// pass unchanged, but an op of an older version that carries purge cannot
// come from an app of that version and is refused (§16).
func TestUpcastPurge(t *testing.T) {
	if segment.SchemaVersion < purgeSchema || purgeSchema != 9 || resolutionsSchema != 8 {
		t.Fatalf("SchemaVersion %d, purge schema %d, resolutions schema %d", segment.SchemaVersion, purgeSchema, resolutionsSchema)
	}
	ts := "0000019a1b2c-0001"
	for v := 1; v < purgeSchema; v++ {
		if _, err := upcastOps(v, []op.Op{purgeOp("members", map[string]any{"id": "m"}, ts)}); err == nil || !strings.Contains(err.Error(), "purge") {
			t.Errorf("schema %d: purge op accepted: %v", v, err)
		}
	}
	plain := []op.Op{memberOp("m1", ts, 1)}
	got, err := upcastOps(resolutionsSchema, []op.Op{memberOp("m1", ts, 1)})
	if err != nil || !reflect.DeepEqual(got, plain) {
		t.Errorf("schema %d: plain ops changed: %+v, %v", resolutionsSchema, got, err)
	}
	if got, err := upcastOps(purgeSchema, []op.Op{purgeOp("members", map[string]any{"id": "m"}, ts)}); err != nil || len(got) != 1 {
		t.Errorf("schema %d: %+v, %v", purgeSchema, got, err)
	}
}

// A purge reaches every device, erases the member's values there and stays
// absorbing: an edit made offline before the purge was known, and an older
// one, do not bring values back, whatever the order of arrival. Every device
// ends in the same state, and the store refuses new local edits of the row.
func TestPurgeSync(t *testing.T) {
	mem := transport.NewMemory()
	a, w, r, x := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem), newNode(t, "x", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	a.admit(x, acl.RoleBoard)
	syncAll(a, w, r, x)

	erika := a.member(1, "Erika", "Musterfrau")
	keep := a.member(2, "Max", "Mustermann")
	syncAll(a, w, r, x)

	// x edits Erika while it has not seen the purge yet (newer HLC).
	if _, err := x.store.UpdateMember(ctx, erika.ID, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Offline", Comment: ptrTo("new")}); err != nil {
		t.Fatal(err)
	}
	// w (an admin device) purges Erika; its purge is older than x's edit.
	ts := hlcAt(time.Now().Add(-time.Minute), 0)
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1),
		w.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{purgeOp("members", map[string]any{"id": erika.ID}, ts)}}))

	r.sync() // purge first, then x's edit
	x.sync() // x uploads its edit, then receives the purge
	r.sync()
	a.sync()
	syncAll(a, r, x)

	for _, n := range []*node{a, r, x} {
		if st, _ := n.stream(w.dev.ID, db.ScopeMembersCore); st != StatusOK {
			t.Errorf("%s: purge stream %s", n.name, st)
		}
		row := n.rows(`SELECT number, first_name, last_name, comment, deleted_at FROM members WHERE id = ?`, erika.ID)
		if row != "number=0 first_name= last_name= comment=<nil> deleted_at=2027-03-01T10:00:00.000Z \n" {
			t.Errorf("%s: purged member is %s", n.name, row)
		}
		if got := n.count(`SELECT COUNT(*) FROM sync_field_clock WHERE tbl = 'members' AND pk = ? AND purged = 1`, op.EncodePK(map[string]any{"id": erika.ID})); got < 2 {
			t.Errorf("%s: %d purge marks", n.name, got)
		}
		for _, v := range []string{"Musterfrau", "Offline"} {
			if c := n.count(`SELECT COUNT(*) FROM sync_history WHERE op LIKE ?`, "%"+v+"%"); c != 0 {
				t.Errorf("%s: %q left in %d history entries", n.name, v, c)
			}
		}
		if got, err := n.store.GetMember(ctx, keep.ID); err != nil || got.LastName != "Mustermann" {
			t.Errorf("%s: other member %+v, %v", n.name, got, err)
		}
	}
	converged(t, []db.Scope{db.ScopeMembersCore}, a, r, x)
}

func ptrTo[T any](v T) *T { return &v }

// Receiver rules for purges (§13.2 check 11, ADR 0004 section 2.1): a purge
// on a table outside the allowlist of the segment's schema version, with a
// list of columns, in a segment of a schema before purges, or by a device
// without rw on admin makes the segment invalid: the stream is quarantined
// and nothing of the segment is applied.
func TestPurgeRule11(t *testing.T) {
	ts := "0000019a1b2c-0001"
	id := map[string]any{"id": "x"}
	cases := []struct {
		name   string
		role   string
		scope  db.Scope
		schema int
		ops    []op.Op
		want   string
		reason string
	}{
		{name: "valid purge of a member", scope: db.ScopeMembersCore, ops: []op.Op{purgeOp("members", id, ts)}, want: StatusOK},
		{name: "valid purge of bank details", scope: db.ScopeMembersBank,
			ops: []op.Op{purgeOp("member_bank_details", map[string]any{"member_id": "x"}, ts)}, want: StatusOK},
		{name: "list of columns", scope: db.ScopeMembersCore, ops: []op.Op{{T: "members", PK: id, HLC: ts,
			Set: map[string]any{"deleted_at": "2027-03-01T10:00:00.000Z"}, Purge: []string{"first_name"}}}, want: StatusQuarantined, reason: "only"},
		{name: "no rw on admin", role: acl.RoleSecretary, scope: db.ScopeMembersCore, ops: []op.Op{purgeOp("members", id, ts)},
			want: StatusQuarantined, reason: "admin"},
		{name: "schema before purges", scope: db.ScopeMembersCore, schema: purgeSchema - 1, ops: []op.Op{purgeOp("members", id, ts)},
			want: StatusQuarantined, reason: "purge"},
	}
	for _, tbl := range []string{"finance_transactions", "member_fees", "fee_charges", "member_fee_payments", "member_fee_models",
		"donors", "donation_receipts", "finance_transaction_donations", "finance_transaction_bank", "sepa_runs", "sepa_run_items",
		"sepa_creditor", "households", "tasks"} {
		st, _ := db.SyncedTable(tbl)
		pk := map[string]any{}
		for _, c := range st.PK {
			pk[c] = "x"
		}
		cases = append(cases, struct {
			name   string
			role   string
			scope  db.Scope
			schema int
			ops    []op.Op
			want   string
			reason string
		}{name: "not on the allowlist: " + tbl, scope: st.Scope, ops: []op.Op{purgeOp(tbl, pk, ts)}, want: StatusQuarantined, reason: "allowlist"})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
			a.create()
			role := tc.role
			if role == "" {
				role = acl.RoleBoard
			}
			a.admit(w, role)
			a.admit(r, acl.RoleBoard)
			syncAll(a, w, r)
			// A valid segment follows; quarantine stops it too.
			ops := tc.ops
			mem.Put(layout.SegmentPath(w.dev.ID, tc.scope, 1), w.craft(craft{scope: tc.scope, seq: 1, schema: tc.schema, ops: ops}))
			for range DefaultMaxAttempts + 1 {
				r.sync()
			}
			st, seq := r.stream(w.dev.ID, tc.scope)
			var detail string
			r.conn.QueryRow(`SELECT detail FROM sync_streams WHERE device_id = ? AND scope = ?`, w.dev.ID, tc.scope).Scan(&detail)
			if st != tc.want || !strings.Contains(detail, tc.reason) {
				t.Errorf("status %s (%s), want %s with %q", st, detail, tc.want, tc.reason)
			}
			if tc.want != StatusOK {
				if seq != 0 {
					t.Errorf("stream advanced to %d", seq)
				}
				if n := r.count(`SELECT COUNT(*) FROM sync_field_clock WHERE purged = 1`); n != 0 {
					t.Errorf("%d purge marks applied", n)
				}
			}
		})
	}
}

// An app writes segments with the purge schema; an app of the previous
// version waits at them and asks for an update (rule 10), and keeps its data.
func TestOlderAppWaitsAtPurgeSchema(t *testing.T) {
	if segment.SchemaVersion != replica.PurgeSchema {
		t.Fatalf("SchemaVersion %d, want %d", segment.SchemaVersion, replica.PurgeSchema)
	}
	mem := transport.NewMemory()
	a, w, r := newNode(t, "a", mem), newNode(t, "w", mem), newNode(t, "r", mem)
	a.create()
	a.admit(w, acl.RoleBoard)
	a.admit(r, acl.RoleBoard)
	syncAll(a, w, r)
	// A segment one version ahead of this app stands for the purge segment
	// as an app of version 8 sees it.
	mem.Put(layout.SegmentPath(w.dev.ID, db.ScopeMembersCore, 1), w.craft(craft{scope: db.ScopeMembersCore, seq: 1,
		schema: segment.SchemaVersion + 1, ops: []op.Op{purgeOp("members", map[string]any{"id": "x"}, "0000019a1b2c-0001")}}))
	r.sync()
	st, _ := r.stream(w.dev.ID, db.ScopeMembersCore)
	var detail string
	r.conn.QueryRow(`SELECT detail FROM sync_streams WHERE device_id = ? AND scope = ?`, w.dev.ID, db.ScopeMembersCore).Scan(&detail)
	if st != StatusWaiting || !strings.Contains(detail, "please update the app") {
		t.Errorf("status %s (%s)", st, detail)
	}
}
