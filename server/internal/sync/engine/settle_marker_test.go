package engine

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover what holds back writing after a change of
// branch when something else happens as well (§8.3 "Order"): a rebuild that
// fails, a revocation, or a return to a branch left before.

// writeFinance puts a transaction named id into n's outbox.
func (n *node) writeFinance(id string, counter int) {
	n.t.Helper()
	clock := hlcAt(time.Now(), counter)
	raw, err := json.Marshal(transactionOp(id, clock, "income"))
	if err != nil {
		n.t.Fatal(err)
	}
	n.exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, ?, ?)`, db.ScopeFinance, clock, string(raw))
}

// wantFinanceHeld checks that n's next syncs, also after a restart, write
// nothing in finance and still send changes of members.core. next is the number
// of the first member it creates for that.
func (n *node) wantFinanceHeld(next int) {
	n.t.Helper()
	for i := range 2 {
		n.member(next+i, "Not", "Held")
		rep := n.sync()
		if own := n.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ?`, n.dev.ID, db.ScopeFinance); own != 0 {
			n.t.Fatalf("%s wrote in finance before the rebuild", n.name)
		}
		if !slices.Contains(rep.Incomplete, db.ScopeFinance) || rep.Unwritten != 1 || n.unsent() != 0 {
			n.t.Errorf("incomplete %v, not written %d, %d unsent in members.core", rep.Incomplete, rep.Unwritten, n.unsent())
		}
		n.eng = New(n.conn, n.club, n.tr)
	}
}

// A rebuild of one area that fails with an error on every sync holds only that
// area back, once the result of the check is known. The error is still
// reported.
func TestSettleOtherScopeSentDespiteError(t *testing.T) {
	t.Parallel()
	s, member, putBack := brokenArea(t)
	putBack()
	s.d.exec(`CREATE TRIGGER broken BEFORE DELETE ON sync_scopes WHEN OLD.scope = 'finance' BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	s.d.writeFinance("own", 5)
	for i := range 2 {
		later := s.d.member(3+i, "After", "Decision").ID
		s.d.refresh()
		if _, err := s.d.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "broken") {
			t.Fatalf("sync: %v", err)
		}
		if s.d.unsent() != 0 || !s.d.settled() {
			t.Fatalf("%d unsent in members.core, settled %v", s.d.unsent(), s.d.settled())
		}
		if n := s.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE scope = ?`, db.ScopeFinance); n != 1 {
			t.Errorf("%d changes of finance wait", n)
		}
		if p := s.d.pending(); len(p) != 1 || p[db.ScopeFinance].reason != StartRebuildFailed {
			t.Errorf("pending %+v", p)
		}
		s.a.syncWithoutSnapshot()
		if !s.a.has(member) || !s.a.has(later) {
			t.Errorf("on a: member of the lost branch %v, later one %v", s.a.has(member), s.a.has(later))
		}
		s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	}
	s.d.exec(`DROP TRIGGER broken`)
	syncAll(s.d, s.a, s.b)
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// A scope that has to be rebuilt because of a revocation is not settled when
// the rebuild fails and even that could not be recorded: a purge that does not
// count may have erased values there.
func TestSettleNotAfterFailedRevocationRebuild(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	beyond := s.b.member(2, "Beyond", "Cutoff").ID
	s.b.sync()
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.d)
	own := s.d.member(3, "Own", "There").ID
	s.follow(s.d)
	if !s.d.has(beyond) {
		t.Fatal("d did not apply b's member")
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.b.dev.ID, nil) })
	s.d.exec(`CREATE TRIGGER broken BEFORE DELETE ON sync_scopes BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	s.d.exec(`CREATE TRIGGER unrecorded BEFORE INSERT ON sync_rebuild_pending BEGIN SELECT RAISE(ABORT, 'unrecorded'); END`)
	s.d.refresh()
	if _, err := s.d.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "unrecorded") {
		t.Fatalf("sync: %v", err)
	}
	if slices.Contains(s.d.eng.branches.open, core) {
		t.Fatal("members.core is affected by the branch as well")
	}
	if s.d.settled() {
		t.Error("settled before the rebuild")
	}
	s.d.exec(`DROP TRIGGER broken`)
	s.d.exec(`DROP TRIGGER unrecorded`)
	syncAll(s.d, s.a)
	for _, n := range []*node{s.a, s.d} {
		if n.has(beyond) || !n.has(own) {
			t.Errorf("%s: b's member %v, d's %v", n.name, n.has(beyond), n.has(own))
		}
	}
	converged(t, nil, s.a, s.d)
}

// financeOnBranch is a club in which c may read finance only on the branch
// left, and applied there a transaction of d that a does not know and that does
// not count under the selected chain (its epoch is that of the branch). With
// revoked set, d is revoked on that branch as well and c could not rebuild
// finance for it. The base of finance is gone until putBack.
func financeOnBranch(t *testing.T, revoked bool) (s *branchClub, putBack func()) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	s.d.refresh()
	s.mem.Put(layout.SegmentPath(s.d.dev.ID, db.ScopeFinance, 1), s.d.craft(craft{scope: db.ScopeFinance, seq: 1,
		ops: []op.Op{transactionOp("lost", hlcAt(time.Now(), 1), "income")}}))
	s.follow(s.c)
	if s.c.count(`SELECT COUNT(*) FROM finance_transactions`) != 1 {
		t.Fatal("c did not apply d's transaction")
	}
	putBack = s.remove(s.a.initialSnapshot(db.ScopeFinance))
	if revoked {
		if _, err := s.b.club.Revoke(ctx, s.d.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		s.c.sync()
		if p := s.c.pending(); len(p) != 1 || p[db.ScopeFinance].device != s.d.dev.ID {
			t.Fatalf("pending %+v", p)
		}
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	return s, putBack
}

// Data of a scope that was never checked under the selected chain holds writing
// back also when the scope waits because of a revocation too, whichever came
// first. The cause stays the revocation, and the rebuild ends both.
func TestSettleUncheckedAndRevoked(t *testing.T) {
	t.Parallel()
	regain := func(s *branchClub) {
		s.t.Helper()
		if _, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
			s.t.Fatal(err)
		}
	}
	revoke := func(s *branchClub) {
		s.t.Helper()
		if _, err := s.a.club.Revoke(ctx, s.d.dev.ID, nil); err != nil {
			s.t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		// revokedThere: the branch left revoked d.
		revokedThere bool
		// then happens after c left the branch and lost its read access.
		then []func(*branchClub)
	}{
		{"branch, revocation, access", false, []func(*branchClub){revoke, regain}},
		{"branch, access, revocation", false, []func(*branchClub){regain, revoke}},
		{"revocation, branch, access", true, []func(*branchClub){regain}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, putBack := financeOnBranch(t, tc.revokedThere)
			s.c.sync()
			if _, ok := s.c.pending()[db.ScopeFinance]; !ok || s.c.count(`SELECT COUNT(*) FROM sync_acl_branches WHERE recheck = 'due'`) != 0 {
				t.Fatalf("pending %+v", s.c.pending())
			}
			for _, step := range tc.then {
				step(s)
				s.c.sync()
			}
			if p := s.c.pending()[db.ScopeFinance]; p.device != s.d.dev.ID || p.reason == StartScopeUnread {
				t.Errorf("finance waits for %+v, not for the revocation", p)
			}
			s.c.writeFinance("own", 5)
			s.c.wantFinanceHeld(10)

			putBack()
			nodes := []*node{s.c, s.a, s.b}
			if tc.revokedThere {
				nodes = append(nodes, s.d)
			}
			syncAll(nodes...)
			s.c.wantSettled()
			for _, n := range nodes {
				got := n.rows(`SELECT id FROM finance_transactions`)
				if !strings.Contains(got, "own") || strings.Contains(got, "lost") {
					t.Errorf("%s: transactions %s", n.name, got)
				}
			}
			if got := s.c.voids(s.d, db.ScopeFinance); tc.revokedThere && got != "1-1 wrong_epoch" {
				t.Errorf("c passed over %q", got)
			}
			converged(t, nil, nodes...)
		})
	}
}

// outvote lets n, which does not know the versions others, sign with the
// recovery kit until its own branch wins against them.
func (s *branchClub) outvote(n *node, others []*acl.Version) {
	s.t.Helper()
	var back []func()
	for _, v := range others {
		back = append(back, s.remove(v.Path()), s.remove(layout.SigPath(v.Path())))
	}
	for range 2 {
		if _, err := n.club.Recover(ctx, s.a.kit, "", "", ""); err != nil {
			s.t.Fatal(err)
		}
	}
	for _, f := range back {
		f()
	}
	n.refresh()
	if n.club.Fork() != nil {
		s.t.Fatal("the fork is open")
	}
}

// Back on a branch left before, while the check after leaving it was still
// open: the stream is settled there, as nothing of that branch is in doubt any
// more. Leaving it once more holds every scope back again.
func TestSettleBackOnBranchLeftBefore(t *testing.T) {
	t.Parallel()
	s, member, putBack := brokenArea(t)
	fork := s.b.club.Head().ACL.Version - 1
	s.d.sync()
	if due, _ := s.d.recheck(); due != 1 || !s.d.settled() {
		t.Fatalf("on B: %d versions due, settled %v", due, s.d.settled())
	}

	s.outvote(s.b, s.a.club.Chain()[fork:])
	branchA := s.b.club.Chain()[fork:]
	putBack()
	s.d.refresh()
	if s.d.settled() || s.d.club.Head().Hash() != s.b.club.Head().Hash() {
		t.Fatal("d did not go back to A")
	}
	s.d.sync()
	if !s.d.settled() || len(s.d.pending()) != 0 || s.d.count(`SELECT COUNT(*) FROM finance_transactions WHERE id = 'bad'`) != 1 {
		t.Errorf("back on A: settled %v, pending %+v", s.d.settled(), s.d.pending())
	}

	s.outvote(s.a, branchA)
	s.d.refresh()
	if s.d.settled() || s.d.club.Head().Hash() != s.a.club.Head().Hash() {
		t.Fatal("d did not leave A again")
	}
	chain := s.d.club.Chain()
	if held, err := New(s.d.conn, s.d.club, s.d.tr).unchecked(ctx, chain); err != nil || !slices.Equal(held, readable(chain[len(chain)-1], s.d.dev.ID)) {
		t.Errorf("held %v, %v", held, err)
	}
	syncAll(s.d, s.a, s.b)
	s.d.wantSettled()
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(member) || n.count(`SELECT COUNT(*) FROM finance_transactions`) != 0 {
			t.Errorf("%s: member %v, transactions %s", n.name, n.has(member), n.rows(`SELECT id FROM finance_transactions`))
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}
