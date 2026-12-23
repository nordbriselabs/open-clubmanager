package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A segment names its ACL version only by number, and one above the head waits
// (§13.2). So a device can prepare segments for a version that does not exist
// yet, in every scope it can read. If the club gives it a role with rw there
// before it revokes it (§17.3), the segment that names this version counts, and
// if the admin device syncs in between, it lies below the cutoff for good. This
// is why the club checks every scope the role can write, not only the scopes
// the device had lost, and prefers the former role to the board role.
//
// Which number the device names does not limit it: a segment naming a version
// without rw is void, but the next one in the chain is still read.
func TestPreparedSegmentWhileRaised(t *testing.T) {
	const core = db.ScopeMembersCore
	for _, tc := range []struct {
		name   string
		names  []uint64 // ACL versions the segments name, above the head
		others int      // versions the club publishes before the role change
		raise  string
		noSync bool // nobody syncs between role change and revocation
		counts int  // number of prepared segments that count in the end
		waits  bool // the stream waits at the revocation, so that the app asks
	}{
		{name: "next version, board role", names: []uint64{1}, raise: acl.RoleBoard, counts: 1},
		{name: "next version, former role", names: []uint64{1}, raise: acl.RoleTreasurer},
		{name: "next version, board role, no sync before the revocation",
			names: []uint64{1}, raise: acl.RoleBoard, noSync: true, waits: true},
		{name: "current version", names: []uint64{0}, raise: acl.RoleBoard},
		{name: "version of the revocation", names: []uint64{2}, raise: acl.RoleBoard, waits: true},
		{name: "several versions, others published in between",
			names: []uint64{1, 2, 3, 4}, others: 2, raise: acl.RoleBoard, counts: 1, waits: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, r, w, o := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "w", mem), newNode(t, "o", mem)
			a.create()
			a.admit(r, acl.RoleBoard)
			a.admit(w, acl.RoleTreasurer)
			a.admit(o, acl.RoleCoach)
			syncAll(a, r, w, o)
			a.lowerRole(w, acl.RoleCoach)
			syncAll(a, r, w, o)

			// w is a coach: it never had rw on members.core. It knows the key and
			// the number of the head.
			head := w.club.Head().ACL.Version
			var prev *string
			for i, n := range tc.names {
				seq := uint64(i + 1)
				raw := w.craft(craft{scope: core, seq: seq, prev: prev, aclVersion: head + n,
					ops: []op.Op{memberOp(fmt.Sprintf("p%d", seq), fmt.Sprintf("0000019a1b2c-%04x", seq), i+1)}})
				mem.Put(layout.SegmentPath(w.dev.ID, core, seq), raw)
				h := wire.Hash(raw)
				prev = &h
			}
			// From here on w has no access to the folder.
			want := func(when string, counts int) {
				t.Helper()
				for _, n := range []*node{a, r} {
					n.sync()
					if got := n.count(`SELECT COUNT(*) FROM members WHERE id LIKE 'p%'`); got != counts {
						st, at := n.stream(w.dev.ID, core)
						t.Errorf("%s, %s: %d prepared segments count, want %d; stream %s at %d", n.name, when, got, counts, st, at)
					}
				}
			}
			want("before the role change", 0)
			for _, role := range []string{acl.RoleEquipmentManager, acl.RoleBoard}[:tc.others] {
				if _, err := a.club.ChangeRole(ctx, o.dev.ID, role); err != nil {
					t.Fatal(err)
				}
			}
			v, err := a.club.ChangeRole(ctx, w.dev.ID, tc.raise)
			if err != nil {
				t.Fatal(err)
			}
			if got := head + uint64(tc.others) + 1; v.ACL.Version != got {
				t.Fatalf("the role change is v%d, not v%d", v.ACL.Version, got)
			}
			if !tc.noSync {
				want("with the role", tc.counts)
			}
			_, err = a.club.Revoke(ctx, w.dev.ID, nil)
			if tc.waits {
				var loss *club.ChangeLossError
				if !errors.As(err, &loss) || len(loss.Scopes) != 0 || !slices.Equal(loss.Unknown, []db.Scope{core}) {
					t.Fatalf("revocation with a waiting stream: %v", err)
				}
				_, err = a.club.Revoke(ctx, w.dev.ID, nil, club.AcceptUnknown(core))
			}
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				want("after the revocation", tc.counts)
			}
		})
	}
}
