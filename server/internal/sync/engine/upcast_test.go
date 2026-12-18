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
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// Every schema version below the current one has an upcaster, so segments of
// any older app can be applied (§16).
func TestUpcasterForEveryOlderSchema(t *testing.T) {
	if segment.SchemaVersion < 2 {
		t.Fatalf("SchemaVersion = %d, want at least 2 (members.gender)", segment.SchemaVersion)
	}
	for v := 1; v < segment.SchemaVersion; v++ {
		if upcasters[v] == nil {
			t.Errorf("no upcaster from schema %d", v)
		}
	}
}

// Schema 2 adds members.gender. Ops of schema 1 pass unchanged (the column is
// optional, a missing value means "not given"); a schema 1 op naming the
// column cannot come from an app of that version and is refused.
func TestUpcastSchema1(t *testing.T) {
	ts := "0000019a1b2c-0001"
	old := []op.Op{memberOp("m1", ts, 1),
		{T: "members", PK: map[string]any{"id": "m2"}, HLC: ts, Set: map[string]any{"comment": "x"}},
		{T: "roles", PK: map[string]any{"id": "r1"}, HLC: ts, Set: map[string]any{"id": "r1", "name": "gender"}}}
	want := []op.Op{memberOp("m1", ts, 1),
		{T: "members", PK: map[string]any{"id": "m2"}, HLC: ts, Set: map[string]any{"comment": "x"}},
		{T: "roles", PK: map[string]any{"id": "r1"}, HLC: ts, Set: map[string]any{"id": "r1", "name": "gender"}}}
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

// A segment written by an app of schema 1 is still applied: its member gets
// no gender. A schema 1 segment that names the gender column is rejected.
func TestApplySchema1Segment(t *testing.T) {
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
