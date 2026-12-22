package engine

import (
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A device whose role was lowered without a revocation can go on using its
// former rights (issue #550): rule 5 of §13.2 reads them from the ACL version
// the segment names, and nothing limits how old that version may be. That is
// why Club.ChangeRole refuses such a change. Only a revocation ends the
// rights.
//
// A device an earlier app version lowered has no rw on the scope any more, so
// its revocation has no cutoff there and nothing of its stream counts (§13.2),
// also not what it wrote as a treasurer. Giving it the former role back first
// keeps that; the guide describes this way.
func TestFormerRightsUntilRevoked(t *testing.T) {
	const fin = db.ScopeFinance
	for _, tc := range []struct {
		name           string
		lowered, raise bool
		kept           bool // what it wrote before the revocation
	}{
		{name: "revoked at once", kept: true},
		{name: "lowered by an earlier app version", lowered: true},
		{name: "lowered by an earlier app version, former role back first", lowered: true, raise: true, kept: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, r, w := newNode(t, "a", mem), newNode(t, "r", mem), newNode(t, "w", mem)
			a.create()
			a.admit(r, acl.RoleBoard)
			a.admit(w, acl.RoleTreasurer)
			syncAll(a, r, w)
			old := w.club.Head()

			// write adds w's next finance segment, which names the ACL version
			// that made w a treasurer.
			var seq uint64
			var prev *string
			write := func(id, clock string) {
				t.Helper()
				seq++
				raw := w.craft(craft{scope: fin, seq: seq, prev: prev, aclVersion: old.ACL.Version,
					epoch: old.Epochs[fin], ops: []op.Op{transactionOp(id, clock, "income")}})
				mem.Put(layout.SegmentPath(w.dev.ID, fin, seq), raw)
				h := wire.Hash(raw)
				prev = &h
			}
			want := func(id string, counts bool) {
				t.Helper()
				for _, n := range []*node{a, r} {
					n.sync()
					if got := n.count(`SELECT COUNT(*) FROM finance_transactions WHERE id = ?`, id) == 1; got != counts {
						st, at := n.stream(w.dev.ID, fin)
						t.Errorf("%s: transaction %s applied: %v, want %v; stream %s at %d", n.name, id, got, counts, st, at)
					}
				}
			}

			write("before", "0000019a1b2c-0001")
			want("before", true)
			if _, err := a.club.ChangeRole(ctx, w.dev.ID, acl.RoleCoach); !errors.Is(err, club.ErrRoleLosesWrite) {
				t.Fatalf("role change: %v", err)
			}
			if tc.lowered {
				v := a.lowerRole(w, acl.RoleCoach)
				syncAll(a, r, w)
				for _, n := range []*node{a, r, w} {
					if h := n.club.Head(); h.Sum != v.Sum || h.Perm(w.dev.ID, fin).CanRead() {
						t.Fatalf("%s: head v%d", n.name, h.ACL.Version)
					}
				}
				write("lowered", "0000019a1b2c-0002")
				want("lowered", true)
			}
			if tc.raise {
				if _, err := a.club.ChangeRole(ctx, w.dev.ID, acl.RoleTreasurer); err != nil {
					t.Fatal(err)
				}
			}
			if _, err := a.club.Revoke(ctx, w.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			write("revoked", "0000019a1b2c-0003")
			for range 2 {
				want("revoked", false)
				want("before", tc.kept)
			}
		})
	}
}
