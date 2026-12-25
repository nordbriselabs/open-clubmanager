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
// before it revokes it (§17.3), the scope gets a new epoch with a key nobody
// had before (ADR 0011). So no prepared segment counts, whichever version and
// epoch it names and whether or not the admin device syncs in between.
func TestPreparedSegmentWhileRaised(t *testing.T) {
	t.Parallel()
	const core = db.ScopeMembersCore
	for _, tc := range []struct {
		name   string
		names  []uint64 // ACL versions the segments name, above the head
		guess  bool     // they name the next epoch, with another key
		others int      // versions the club publishes before the role change
		raise  string
		noSync bool // nobody syncs between role change and revocation
		waits  bool // the stream waits at the revocation, so that the app asks
	}{
		{name: "next version, board role", names: []uint64{1}, raise: acl.RoleBoard},
		{name: "next version and epoch, board role", names: []uint64{1}, guess: true, raise: acl.RoleBoard},
		{name: "next version and epoch, no sync before the revocation",
			names: []uint64{1}, guess: true, raise: acl.RoleBoard, noSync: true, waits: true},
		{name: "next version, former role", names: []uint64{1}, raise: acl.RoleTreasurer},
		{name: "next version, board role, no sync before the revocation",
			names: []uint64{1}, raise: acl.RoleBoard, noSync: true, waits: true},
		{name: "current version", names: []uint64{0}, raise: acl.RoleBoard},
		{name: "version of the revocation", names: []uint64{2}, raise: acl.RoleBoard, waits: true},
		{name: "several versions, others published in between",
			names: []uint64{1, 2, 3, 4}, others: 2, raise: acl.RoleBoard, waits: true},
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
				cr := craft{scope: core, seq: seq, prev: prev, aclVersion: head + n,
					ops: []op.Op{memberOp(fmt.Sprintf("p%d", seq), fmt.Sprintf("0000019a1b2c-%04x", seq), i+1)}}
				if tc.guess {
					cr.epoch, cr.key = w.club.Head().Epochs[core]+1, w.fileKey(core, 1)
				}
				raw := w.craft(cr)
				mem.Put(layout.SegmentPath(w.dev.ID, core, seq), raw)
				h := wire.Hash(raw)
				prev = &h
			}
			// From here on w has no access to the folder.
			wantNone := func(when string) {
				t.Helper()
				for _, n := range []*node{a, r} {
					n.sync()
					if got := n.count(`SELECT COUNT(*) FROM members WHERE id LIKE 'p%'`); got != 0 {
						st, at := n.stream(w.dev.ID, core)
						t.Errorf("%s, %s: %d prepared segments count; stream %s at %d", n.name, when, got, st, at)
					}
				}
			}
			wantNone("before the role change")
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
				wantNone("with the role")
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
				wantNone("after the revocation")
			}
		})
	}
}
