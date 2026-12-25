package engine

import (
	"errors"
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

// A device whose role was lowered without a revocation can go on using its
// former rights (issue #550): rule 5 of §13.2 reads them from the ACL version
// the segment names, and nothing limits how old that version may be. That is
// why Club.ChangeRole refuses such a change. Only a revocation ends the
// rights.
//
// A device an earlier app version lowered has no rw on the scope any more, so
// its revocation has no cutoff there and nothing of its stream counts (§13.2),
// also not what it wrote as a treasurer. Giving it a role first that writes
// every scope it ever wrote keeps that; the guide describes this way. It also
// keeps what the device wrote after the change with its former rights: nothing
// tells these segments apart, so the club has to check the content.
func TestFormerRightsUntilRevoked(t *testing.T) {
	t.Parallel()
	const fin, core = db.ScopeFinance, db.ScopeMembersCore
	for _, tc := range []struct {
		name           string
		lowered, raise string // roles set before the revocation, "" for none
		kept           bool   // what it wrote in finance before the revocation
	}{
		{name: "revoked at once", kept: true},
		{name: "lowered by an earlier app version", lowered: acl.RoleCoach},
		{name: "lowered by an earlier app version, former role back first",
			lowered: acl.RoleCoach, raise: acl.RoleTreasurer, kept: true},
		// The roles cross: neither writes everything the device wrote.
		{name: "crossed by an earlier app version", lowered: acl.RoleSecretary},
		{name: "crossed by an earlier app version, board role first",
			lowered: acl.RoleSecretary, raise: acl.RoleBoard, kept: true},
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
			// wantMember checks the member w rightly wrote as a secretary.
			wantMember := func() {
				t.Helper()
				for _, n := range []*node{a, r} {
					n.sync()
					if n.count(`SELECT COUNT(*) FROM members WHERE id = 'm1'`) != 1 {
						t.Errorf("%s: the member is missing", n.name)
					}
				}
			}
			if tc.lowered != "" {
				v := a.lowerRole(w, tc.lowered)
				syncAll(a, r, w)
				for _, n := range []*node{a, r, w} {
					if h := n.club.Head(); h.Sum != v.Sum || h.Perm(w.dev.ID, fin).CanRead() {
						t.Fatalf("%s: head v%d", n.name, h.ACL.Version)
					}
				}
				write("lowered", "0000019a1b2c-0002")
				want("lowered", true)
			}
			if tc.lowered == acl.RoleSecretary {
				mem.Put(layout.SegmentPath(w.dev.ID, core, 1),
					w.craft(craft{scope: core, seq: 1, ops: []op.Op{memberOp("m1", "0000019a1b2c-0004", 1)}}))
				wantMember()
				if _, err := a.club.ChangeRole(ctx, w.dev.ID, acl.RoleTreasurer); !errors.Is(err, club.ErrRoleLosesWrite) {
					t.Fatalf("former role back: %v", err)
				}
			}
			// The app warns before it loses these changes (issue #557). Only
			// after the safe way nobody has to agree to a loss.
			lost := []db.Scope{db.ScopeMembersBank, fin}
			if tc.lowered != "" {
				var loss *club.ChangeLossError
				if _, err := a.club.Revoke(ctx, w.dev.ID, nil); !errors.As(err, &loss) || !slices.Equal(loss.Scopes, lost) {
					t.Fatalf("revocation without consent: %v", err)
				}
				want("before", true)
			}
			if tc.raise != "" {
				if _, err := a.club.ChangeRole(ctx, w.dev.ID, tc.raise); err != nil {
					t.Fatal(err)
				}
			}
			if tc.kept {
				lost = nil
			}
			if _, err := a.club.Revoke(ctx, w.dev.ID, nil, club.AcceptLost(lost...)); err != nil {
				t.Fatal(err)
			}
			write("revoked", "0000019a1b2c-0003")
			for range 2 {
				want("revoked", false)
				want("before", tc.kept)
				if tc.lowered != "" {
					want("lowered", tc.kept)
				}
				if tc.lowered == acl.RoleSecretary {
					wantMember()
				}
			}
		})
	}
}
