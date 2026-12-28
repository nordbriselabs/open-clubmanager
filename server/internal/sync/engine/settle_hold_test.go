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

// The tests of this file cover what a device may write after it left a branch
// of the ACL (§8.3 "Order"): nothing in a scope whose data was not checked or
// rebuilt yet, and everything else.

// brokenArea is a club in which d applied a finance change that does not count
// any more, and lacks the base to rebuild finance until putBack. d wrote a
// member on the branch left. members.core itself is fine.
func brokenArea(t *testing.T) (s *branchClub, member string, putBack func()) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	s.mem.Put(layout.SegmentPath(s.c.dev.ID, db.ScopeFinance, 1), s.c.craft(craft{scope: db.ScopeFinance, seq: 1,
		ops: []op.Op{transactionOp("bad", hlcAt(time.Now(), 1), "income")}}))
	member = s.d.member(2, "Own", "There").ID
	s.follow(s.d, s.b)
	if s.d.count(`SELECT COUNT(*) FROM finance_transactions`) != 1 {
		t.Fatal("d did not apply c's transaction")
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	return s, member, s.remove(s.a.initialSnapshot(db.ScopeFinance))
}

// breakCheck makes every sync of n fail before the check after a change of
// branch.
func (n *node) breakCheck() {
	n.t.Helper()
	n.exec(`UPDATE sync_club SET checkpoint_body = x'00'`)
}

// A scope that cannot be rebuilt after the change of branch holds only its own
// changes back, although it has no own segment so far. The others are settled
// and sent, on every sync and after a restart.
func TestSettleOtherScopeWaits(t *testing.T) {
	t.Parallel()
	s, member, putBack := brokenArea(t)
	clock := hlcAt(time.Now(), 5)
	raw, err := json.Marshal(transactionOp("own", clock, "income"))
	if err != nil {
		t.Fatal(err)
	}
	s.d.exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, ?, ?)`, db.ScopeFinance, clock, string(raw))
	for i := range 2 {
		later := s.d.member(3+i, "After", "Decision").ID
		rep := s.d.sync()
		if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeFinance}) || rep.Unwritten != 1 || s.d.unsent() != 0 || !s.d.settled() {
			t.Fatalf("incomplete %v, not written %d, %d unsent in members.core, settled %v", rep.Incomplete, rep.Unwritten, s.d.unsent(), s.d.settled())
		}
		if due, _ := s.d.recheck(); due != 1 {
			t.Fatalf("%d versions due", due)
		}
		if n := s.d.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ?`, s.d.dev.ID, db.ScopeFinance); n != 0 {
			t.Error("d wrote in finance")
		}
		s.a.syncWithoutSnapshot()
		if !s.a.has(member) || !s.a.has(later) {
			t.Errorf("on a: member of the lost branch %v, later one %v", s.a.has(member), s.a.has(later))
		}
		s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	}
	putBack()
	syncAll(s.d, s.a, s.b)
	s.d.wantSettled()
	for _, n := range []*node{s.a, s.b, s.d} {
		if got := n.rows(`SELECT id FROM finance_transactions`); !strings.Contains(got, "own") || strings.Contains(got, "bad") {
			t.Errorf("%s: transactions %s", n.name, got)
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}

// A branch left after the check holds every scope back, and settling notices
// it in its transaction: the verdict was about another branch.
func TestSettleBranchLeftMeanwhile(t *testing.T) {
	t.Parallel()
	s, _, _ := brokenArea(t)
	s.d.refresh()
	defer s.d.eng.withKeys()()
	chain := s.d.club.Chain()
	unchecked := func(want []db.Scope) {
		t.Helper()
		if held, err := s.d.eng.unchecked(ctx, chain); err != nil || !slices.Equal(held, want) {
			t.Errorf("held %v, %v; want %v", held, err, want)
		}
	}
	all := readable(chain[len(chain)-1], s.d.dev.ID)
	unchecked(all)
	if err := s.d.eng.revalidate(ctx, chain, nil, &Report{}); err != nil {
		t.Fatal(err)
	}
	unchecked([]db.Scope{db.ScopeFinance})
	s.d.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck) VALUES ('sha256:later', 9, x'00', x'00', '2026-01-01T00:00:00Z', 'due')`)
	unchecked(all)
	if _, _, err := s.d.eng.settleScope(ctx, chain, core); err != nil || s.d.settled() {
		t.Errorf("settled %v, %v", s.d.settled(), err)
	}
}

// A stream that can never be settled does not stop anything else once the
// data was checked: neither a rebuild that waits because of a revocation, nor
// an error in the checks before settling.
func TestSettleNeverPossible(t *testing.T) {
	s, _ := ownVoid(t)
	s.a.sync() // a has read the segment that is gone then
	s.remove(layout.SegmentPath(s.b.dev.ID, core, 2))
	s.b.sync()
	if due, _ := s.b.recheck(); due != 0 || s.b.settled() {
		t.Fatalf("%d versions due, settled %v", due, s.b.settled())
	}
	s.remove(s.a.initialSnapshot(core))
	s.b.exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?, ?, ?, ?)`, core, s.c.dev.ID, core, StartNoBase)
	s.b.member(3, "While", "Pending")
	if rep := s.b.sync(); rep.Written != 1 || s.b.unsent() != 0 || !slices.Contains(rep.Incomplete, core) {
		t.Errorf("written %d, %d unsent, incomplete %v", rep.Written, s.b.unsent(), rep.Incomplete)
	}
	s.b.breakCheck()
	s.b.member(4, "Despite", "Error")
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	s.a.sync()
	if s.b.unsent() != 0 || !s.a.hasMember(3) || !s.a.hasMember(4) {
		t.Errorf("%d unsent, on a %v %v", s.b.unsent(), s.a.hasMember(3), s.a.hasMember(4))
	}
}

// While the check itself fails nothing is written, but the files that wait are
// uploaded.
func TestSettleUploadsBeforeTheCheck(t *testing.T) {
	s, _ := ownVoid(t)
	s.b.member(3, "Not", "Uploaded")
	s.b.flushOnly()
	s.b.refresh()
	s.b.member(4, "Not", "Written")
	s.b.breakCheck()
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if n := s.b.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 || s.b.unsent() == 0 {
		t.Errorf("%d files wait, %d changes unsent", n, s.b.unsent())
	}
	if _, err := s.mem.Get(ctx, layout.SegmentPath(s.b.dev.ID, core, 3)); err != nil {
		t.Error(err)
	}
}

// The changes were sent again on a branch that is lost as well: they are sent
// once more, and the history holds them once.
func TestSettleTwice(t *testing.T) {
	t.Parallel()
	s, member := ownVoid(t)
	s.b.refresh()
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if rep := s.b.sync(); rep.Written != 1 || !s.b.settled() {
		t.Fatalf("written %d, settled %v", rep.Written, s.b.settled())
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	syncAll(s.b, s.a, s.b, s.d)
	if _, seq := s.b.stream(s.b.dev.ID, core); seq != 4 || !s.a.has(member) || !s.d.has(member) {
		t.Errorf("own stream at %d, member on a %v, on d %v", seq, s.a.has(member), s.d.has(member))
	}
	if got := s.a.voids(s.b, core); got != "2-3 wrong_epoch" {
		t.Errorf("a passed over %q", got)
	}
	if n := s.b.count(`SELECT COUNT(*) FROM sync_history WHERE pk LIKE ? AND tbl = 'members'`, "%"+member+"%"); n != 1 {
		t.Errorf("the change is %d times in the history", n)
	}
	converged(t, nil, s.a, s.b, s.d)
}
