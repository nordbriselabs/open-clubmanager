package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file let a device follow a branch of the access list
// that the root key then decides against (§8.3): what it applied there is
// checked again, and rebuilt where it does not count.

// branchClub is a club of a (creator), b and d (board) and c (a coach, who
// may only read members.core). b, c and d follow the branch b starts with
// split; a does not know it and starts the other one with choose.
type branchClub struct {
	t          *testing.T
	mem        *transport.Memory
	a, b, c, d *node
}

func newBranchClub(t *testing.T, roleC string) *branchClub {
	t.Helper()
	mem, n := copiedClub(t, "branchClub "+roleC, func() (*transport.Memory, []*node) {
		mem := transport.NewMemory()
		a, b, c, d := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem), newNode(t, "d", mem)
		a.create()
		a.admit(b, acl.RoleBoard)
		a.admit(c, roleC)
		a.admit(d, acl.RoleBoard)
		a.member(1, "Before", "Fork")
		syncAll(a, b, c, d)
		return mem, []*node{a, b, c, d}
	})
	return &branchClub{t: t, mem: mem, a: n[0], b: n[1], c: n[2], d: n[3]}
}

// follow lets nodes take over the newest ACL version and exchange data.
func (s *branchClub) follow(nodes ...*node) {
	s.t.Helper()
	syncAll(nodes...)
}

// choose lets a, which has not seen the versions lost, write its own one with
// fn, and decides for it with the recovery kit. Nobody has synced yet.
func (s *branchClub) choose(lost []*acl.Version, fn func() (*acl.Version, error)) {
	s.t.Helper()
	for _, v := range lost {
		for _, p := range []string{v.Path(), layout.SigPath(v.Path())} {
			if err := s.mem.Delete(ctx, p); err != nil {
				s.t.Fatal(err)
			}
		}
	}
	if _, err := fn(); err != nil {
		s.t.Fatal(err)
	}
	for _, v := range lost {
		s.mem.Put(layout.SigPath(v.Path()), v.Sig)
		s.mem.Put(v.Path(), v.Raw)
	}
	s.a.refresh()
	if s.a.club.Fork() == nil {
		s.t.Fatal("no fork")
	}
	if _, err := s.a.club.Recover(ctx, s.a.kit, "", "", ""); err != nil {
		s.t.Fatal(err)
	}
}

// unchanged is a version of a without a change of anybody's rights.
func (s *branchClub) unchanged() (*acl.Version, error) {
	return s.a.club.ChangeRole(ctx, s.a.dev.ID, acl.RoleBoard)
}

// promoted runs the common case: on the lost branch the coach c becomes a
// board member and writes a member, which b and d apply.
func promoted(t *testing.T) (s *branchClub, member string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	member = s.c.member(2, "Not", "Allowed").ID
	s.follow(s.c, s.b, s.d)
	if !s.d.has(member) {
		t.Fatal("d did not apply c's member")
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	return s, member
}

func (n *node) has(member string) bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM members WHERE id = ?`, member) == 1
}

// recheck returns how many ACL versions n left are due to be checked and how
// many are done.
func (n *node) recheck() (due, done int) {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_acl_branches WHERE recheck = 'due'`),
		n.count(`SELECT COUNT(*) FROM sync_acl_branches WHERE recheck = 'done'`)
}

func (n *node) wantSettled() {
	n.t.Helper()
	if due, done := n.recheck(); due != 0 || done == 0 {
		n.t.Errorf("%s: %d versions due, %d done", n.name, due, done)
	}
	if p := n.pending(); len(p) != 0 {
		n.t.Errorf("%s: pending %+v", n.name, p)
	}
}

// forgets lets n forget the lost version v as if it had never seen it. Its files are
// gone for that: while they are there, every refresh remembers it again.
func (s *branchClub) forgets(n *node, v *acl.Version) {
	s.t.Helper()
	s.remove(layout.SigPath(v.Path()))
	s.remove(v.Path())
	n.exec(`DELETE FROM sync_acl_branches WHERE hash = ?`, v.Hash())
}

// remove deletes a file from the folder and returns what puts it back.
func (s *branchClub) remove(path string) (putBack func()) {
	s.t.Helper()
	raw, err := s.mem.Get(ctx, path)
	if err != nil {
		s.t.Fatal(err)
	}
	if err := s.mem.Delete(ctx, path); err != nil {
		s.t.Fatal(err)
	}
	return func() { s.mem.Put(path, raw) }
}

// A device with a lower role on the selected branch: its changes disappear,
// and this device's own unsent ones stay and reach the others.
func TestBranchLeftRoleNotGranted(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	unsent := s.d.member(3, "Not", "Sent").ID
	rep := s.d.sync()
	if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 {
		t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if s.d.has(bad) || !s.d.has(unsent) {
		t.Fatalf("d has c's member: %v, its own: %v", s.d.has(bad), s.d.has(unsent))
	}
	s.d.wantSettled()
	syncAll(s.a, s.b, s.d)
	converged(t, nil, s.a, s.b, s.d)
	if !s.a.has(unsent) || s.a.has(bad) {
		t.Error("a has not the expected members")
	}
	// Nothing is rebuilt twice.
	if rep := s.d.sync(); len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt again: %v", rep.Rebuilt)
	}
}

// A device admitted only on the lost branch.
func TestBranchLeftDeviceOnlyThere(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	x := newNode(t, "x", s.mem)
	before := s.b.club.Head().ACL.Version
	s.b.admit(x, acl.RoleBoard)
	s.follow(s.b, x, s.d)
	bad := x.member(2, "Never", "Admitted").ID
	s.follow(x, s.b, s.d)
	if !s.d.has(bad) {
		t.Fatal("d did not apply x's member")
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	syncAll(s.a, s.b, s.d)
	if s.d.has(bad) || s.b.has(bad) {
		t.Error("a change of a device that was never admitted is left")
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// The selected branch revokes a device whose later changes were applied on
// the lost one.
func TestBranchLeftRevocationSelected(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	good := s.c.member(2, "Up", "Tocutoff").ID
	syncAll(s.c, s.a, s.b, s.d)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	bad := s.c.member(3, "After", "Cutoff").ID
	s.follow(s.c, s.b, s.d)
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.c.dev.ID, nil) })
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(good) || n.has(bad) {
			t.Errorf("%s: accepted member %v, later one %v", n.name, n.has(good), n.has(bad))
		}
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// The selected branch lowers the role of a device: what it wrote before the
// fork stays, what it wrote on the lost branch goes.
func TestBranchLeftRoleLowered(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	good := s.c.member(2, "Before", "Lowered").ID
	syncAll(s.c, s.a, s.b, s.d)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	bad := s.c.member(3, "After", "Lowered").ID
	s.follow(s.c, s.b, s.d)
	if _, seq := s.d.stream(s.c.dev.ID, core); seq != 2 || !s.d.has(bad) {
		t.Fatalf("d holds c's stream at %d", seq)
	}
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) {
		return s.a.lowerRole(s.c, acl.RoleCoach), nil
	})
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) {
		t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
	}
	if _, seq := s.d.stream(s.c.dev.ID, core); seq != 1 {
		t.Errorf("d holds c's stream at %d after the rebuild, want 1", seq)
	}
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if !n.has(good) || n.has(bad) {
			t.Errorf("%s: first member %v, second %v", n.name, n.has(good), n.has(bad))
		}
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// The rebuild of members.core removes a member that a row of a scope this
// device can no longer read refers to. The row waits with its clocks, sync
// goes on, and the scope is rebuilt once it is readable again.
func TestBranchLeftUnreadableRowOfRemovedMember(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	x := newNode(t, "x", s.mem)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	s.b.admit(x, acl.RoleBoard)
	s.follow(s.b, x, s.c)
	bad, err := x.store.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Never", LastName: "Admitted", Bank: store.MemberBank{IBAN: ptrTo("DE02120300000000202051")}})
	if err != nil {
		t.Fatal(err)
	}
	s.follow(x, s.c)
	const bank = `SELECT COUNT(*) FROM member_bank_details WHERE member_id = ?`
	if !s.c.has(bad.ID) || s.c.count(bank, bad.ID) != 1 {
		t.Fatal("c did not apply x's member with its bank details")
	}
	unsent := s.c.member(3, "Not", "Sent").ID
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	for i := range 2 {
		s.c.sync()
		if s.c.has(bad.ID) || s.c.count(bank, bad.ID) != 0 || !s.c.has(unsent) {
			t.Fatalf("sync %d: x's member %v, own %v", i, s.c.has(bad.ID), s.c.has(unsent))
		}
	}
	if p := s.c.pending(); len(p) == 0 || p[db.ScopeMembersBank].reason != StartScopeUnread {
		t.Errorf("pending %+v", p)
	}
	if n := s.c.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ? AND op LIKE '%DE02120300000000202051%' AND op LIKE '%"h":"0%'`, db.ScopeMembersBank); n != 1 {
		t.Errorf("%d waiting bank rows, want 1", n)
	}
	if n := s.c.count(`SELECT COUNT(*) FROM sync_field_clock WHERE tbl = 'member_bank_details'`); n != 0 {
		t.Errorf("%d clocks of the row left", n)
	}
	if _, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(s.a, s.c)
	s.c.wantSettled()
	if n := s.c.count(`SELECT COUNT(*) FROM sync_pending`); n != 0 {
		t.Errorf("%d changes still wait", n)
	}
}

// A rebuilt scope removes a row that a valid row of another, readable scope
// refers to. That row waits, as on a device that never got the other one.
func TestBranchLeftRowOfOtherScopeWaits(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	x := newNode(t, "x", s.mem)
	before := s.b.club.Head().ACL.Version
	s.b.admit(x, acl.RoleBoard)
	s.follow(s.b, x, s.d)
	at := func(n int) string { return hlcAt(time.Now(), n) }
	const created = "2026-01-01T00:00:00.000Z"
	s.mem.Put(layout.SegmentPath(x.dev.ID, db.ScopeFinance, 1), x.craft(craft{scope: db.ScopeFinance, seq: 1, ops: []op.Op{{
		T: "finance_transactions", PK: map[string]any{"id": "tx1"}, HLC: at(1),
		Set: map[string]any{"id": "tx1", "type": "income", "amount_cents": int64(100), "description": "X", "category": "Y", "date": created, "created_at": created}}}}))
	s.follow(s.d, s.b)
	// Under the version before the branches parted: the chosen branch starts new
	// epochs, as x may have the current keys (ADR 0012), so what names a later
	// version with the old key does not count any more.
	s.mem.Put(layout.SegmentPath(s.b.dev.ID, db.ScopeMembersBank, 1), s.b.craft(craft{scope: db.ScopeMembersBank, seq: 1, aclVersion: before, ops: []op.Op{{
		T: "finance_transaction_bank", PK: map[string]any{"transaction_id": "tx1"}, HLC: at(2),
		Set: map[string]any{"transaction_id": "tx1", "created_at": created}}}}))
	s.follow(s.d)
	const rows = `SELECT (SELECT COUNT(*) FROM finance_transactions) * 10 + (SELECT COUNT(*) FROM finance_transaction_bank)`
	if n := s.d.count(rows); n != 11 {
		t.Fatalf("d applied %d, want 11: %s", n, s.d.rows(`SELECT scope, status, detail FROM sync_streams`))
	}
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	for range 2 {
		if rep := s.d.sync(); len(rep.Incomplete) != 0 {
			t.Fatalf("incomplete %v", rep.Incomplete)
		}
	}
	s.a.sync()
	for _, n := range []*node{s.a, s.d} {
		if got := n.count(rows); got != 0 {
			t.Errorf("%s holds %d", n.name, got)
		}
		if got := n.count(`SELECT COUNT(*) FROM sync_pending WHERE scope = ?`, db.ScopeMembersBank); got != 1 {
			t.Errorf("%s: %d waiting bank rows", n.name, got)
		}
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.d)
}

// A snapshot of the lost branch does not count again once a segment it
// covers is gone: an admin device that has checked its data knows from its
// record that the snapshot names a void segment and pins an older one; for
// one that saw the fork only after it was decided it cannot be checked.
func TestBranchLeftSnapshotUncheckable(t *testing.T) {
	t.Parallel()
	for _, offline := range []bool{false, true} {
		t.Run(fmt.Sprintf("offline %v", offline), func(t *testing.T) {
			s := newBranchClub(t, acl.RoleCoach)
			initial := s.a.initialSnapshot(core)
			// Without a new epoch, which alone would make the snapshot invalid.
			v := s.b.oldRaise(s.c, acl.RoleBoard)
			s.follow(s.b, s.c)
			if !offline {
				s.follow(s.d)
			}
			bad := s.c.member(2, "Not", "Allowed").ID
			s.follow(s.c, s.b)
			if !offline {
				s.follow(s.d)
			}
			s.b.writeSnapshot(core, 0, nil)
			s.choose([]*acl.Version{v}, s.unchanged)
			segment := layout.SegmentPath(s.c.dev.ID, core, 1)
			var putBack func()
			if offline {
				putBack = s.remove(segment)
				s.d.refresh()
			} else {
				s.d.sync()
				s.d.wantSettled()
				putBack = s.remove(segment)
				s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
			}
			e := newNode(t, "e", s.mem)
			safety := s.d.request(e, acl.RoleBoard)
			want := initial
			if offline {
				// While a file waits for upload, d writes no snapshot it can vouch
				// for, and the approval stops before the ACL version.
				s.d.exec(`INSERT INTO sync_uploads (path, data) VALUES ('waits', x'00')`)
				version := s.d.club.Head().ACL.Version
				if sc, err := s.d.startOf(core, s.d.club.Chain()); !errors.Is(err, ErrSnapshotUnchecked) {
					t.Errorf("checkpoint entry %+v, %v", sc, err)
				}
				if ap, err := s.d.eng.Approve(ctx, e.dev.ID, safety); ap != nil || !errors.Is(err, ErrSnapshotUnchecked) {
					t.Errorf("approval %+v, %v", ap, err)
				}
				if s.d.refresh(); s.d.club.Head().ACL.Version != version {
					t.Error("the refused approval wrote an ACL version")
				}
				s.d.exec(`DELETE FROM sync_uploads`)
				// d never saw c's segment: it writes a snapshot it can vouch for.
				if sc := s.d.mustStart(core); len(s.d.snapshotsBy(core, s.d.dev.ID)) != 1 {
					t.Fatalf("checkpoint entry %+v", sc)
				}
				want = s.d.snapshotsBy(core, s.d.dev.ID)[0]
				if n := s.d.written(3); n != 0 {
					t.Errorf("%d more snapshots in 3 syncs, want 0", n)
				}
			}
			if sc := s.d.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != want {
				t.Errorf("checkpoint entry %+v, want %s", sc, want)
			}
			if !offline {
				putBack()
				if sc := s.d.mustStart(core); sc.Snapshot.Path != want {
					t.Errorf("checkpoint entry with the file %+v, want %s", sc, want)
				}
			}
			if _, err := s.d.eng.Approve(ctx, e.dev.ID, safety); err != nil {
				t.Fatal(err)
			}
			s.d.finish(e)
			e.sync()
			if e.has(bad) || e.count(`SELECT COUNT(*) FROM members`) != 1 {
				t.Errorf("the new device has c's member: %v", e.has(bad))
			}
		})
	}
}

// A missing segment does not matter for a snapshot this device can compare
// with what it verified itself.
func TestBranchLeftSnapshotCoveredByOwnPosition(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.b.sync()
	s.b.member(2, "Fine", "Everywhere")
	syncAll(s.b, s.d)
	snap := s.b.writeSnapshot(core, 0, nil)
	s.b.member(3, "After", "Snapshot")
	syncAll(s.b, s.d)
	s.remove(layout.SegmentPath(s.b.dev.ID, core, 1))
	s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	if sc := s.d.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != snap.path {
		t.Errorf("checkpoint entry %+v, want %s", sc, snap.path)
	}
	// The new device starts from it: d vouches for the snapshot it pins.
	e := newNode(t, "e", s.mem)
	safety := s.d.request(e, acl.RoleBoard)
	if _, err := s.d.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	s.d.finish(e)
	if rep := e.sync(); len(rep.Incomplete) != 0 || e.count(`SELECT COUNT(*) FROM members`) != 3 {
		t.Errorf("incomplete %v, %d members", rep.Incomplete, e.count(`SELECT COUNT(*) FROM members`))
	}
}

// written returns how many snapshots of members.core n adds in several syncs.
func (n *node) written(syncs int) int {
	n.t.Helper()
	before := len(n.snapshotsBy(core, n.dev.ID))
	for range syncs {
		n.sync()
	}
	return len(n.snapshotsBy(core, n.dev.ID)) - before
}

// An admin device that knows a fork and misses a file of its own stream
// writes one snapshot when one is due, not one on every sync, and can still
// admit devices: it vouches for the segments it wrote on the chosen branch.
func TestBranchLostOwnSegmentMissing(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.a.sync()
	for i := range 2 {
		s.a.member(10+i, "Own", "Change")
		s.a.sync()
	}
	s.remove(layout.SegmentPath(s.a.dev.ID, core, 2))
	s.a.eng = New(s.a.conn, s.a.club, s.a.tr)
	s.a.eng.SnapshotSegments = 1
	if n := s.a.written(4); n != 1 {
		t.Errorf("%d snapshots in 4 syncs, want 1", n)
	}
	e := newNode(t, "e", s.mem)
	safety := s.a.request(e, acl.RoleBoard)
	if _, err := s.a.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	s.a.finish(e)
	if rep := e.sync(); len(rep.Incomplete) != 0 || e.count(`SELECT COUNT(*) FROM members`) != 3 {
		t.Errorf("incomplete %v, %d members", rep.Incomplete, e.count(`SELECT COUNT(*) FROM members`))
	}
}

// An admin device whose own segment counts only on the lost branch (there
// its epoch was raised) sends the change again. Its snapshots name the new
// segment, the others can use them, and it writes only those that are due.
func TestBranchLeftOwnSegmentInvalid(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	s.b.member(2, "Raised", "Epoch")
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	s.b.eng.SnapshotSegments = 1
	s.b.sync()
	for i := range 2 {
		s.a.member(10+i, "Other", "Change")
		s.a.sync()
	}
	if n := s.b.written(4); n != 1 {
		t.Errorf("%d snapshots in 4 syncs, want the one that is due", n)
	}
	if got := s.b.voids(s.b, core); got != "1-1 wrong_epoch" {
		t.Fatalf("b's void segments: %q", got)
	}
	s.d.refresh()
	for _, p := range s.b.periodicOf(core, s.b.dev.ID) {
		if fr := s.b.validSnapshot(p).hdr.Streams[s.b.dev.ID]; fr.Seq != 2 {
			t.Errorf("%s names b's segment %d, want 2, which holds the change again", p, fr.Seq)
		}
		if a, d := s.a.issueOf(p), s.d.issueOf(p); a != snapOK || d != snapOK {
			t.Errorf("%s: issue %d for a, %d for d, want used", p, a, d)
		}
	}
}

// A device that left a branch vouches for its own stream once it has checked
// it, and not for one it could not check.
func TestBranchLeftOwnStreamChecked(t *testing.T) {
	t.Parallel()
	for _, late := range []bool{true, false} {
		t.Run(fmt.Sprintf("deleted after the check %v", late), func(t *testing.T) {
			s := newBranchClub(t, acl.RoleCoach)
			s.d.member(2, "Own", "Before")
			syncAll(s.d, s.a, s.b)
			v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
			if err != nil {
				t.Fatal(err)
			}
			s.follow(s.b, s.d)
			s.choose([]*acl.Version{v}, s.unchanged)
			remove := func() { s.remove(layout.SegmentPath(s.d.dev.ID, core, 1)) }
			if late {
				s.d.sync()
				remove()
			} else {
				remove()
				s.d.sync()
			}
			s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
			s.d.eng.SnapshotSegments = 1
			for i := range 2 {
				s.d.member(10+i, "Own", "After")
				s.d.sync()
			}
			s.d.sync()
			if n := len(s.d.periodicOf(core, s.d.dev.ID)); (n > 0) != late {
				t.Errorf("%d periodic snapshots", n)
			}
			if n := s.d.written(3); n != 0 {
				t.Errorf("%d more snapshots without a change", n)
			}
			if late {
				if sc := s.d.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path == s.d.initialSnapshot(core) {
					t.Errorf("checkpoint entry %+v", sc)
				}
			}
		})
	}
}

// A decision that touches nothing applied rebuilds nothing.
func TestBranchLeftWithoutEffect(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.oldRaise(s.c, acl.RoleBoard) // no new epoch, so b's change counts
	s.b.member(2, "Fine", "Everywhere")
	s.follow(s.b, s.d)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.refresh()
	if due, _ := s.d.recheck(); due != 1 {
		t.Fatalf("%d versions due after leaving the branch", due)
	}
	for range 2 {
		if rep := s.d.sync(); len(rep.Rebuilt) != 0 || len(rep.Incomplete) != 0 {
			t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
		}
	}
	s.d.wantSettled()
	syncAll(s.a, s.b, s.d)
	converged(t, nil, s.a, s.b, s.d)
}

// Snapshots of the lost branch are no base, neither by an author who may
// write them only there nor by one who may write them on both but had applied
// changes that do not count. Both lie before the initial snapshot here, so
// they would be taken first.
func TestBranchLeftSnapshotNotUsed(t *testing.T) {
	t.Parallel()
	for _, author := range []string{"only there", "on both"} {
		t.Run(author, func(t *testing.T) {
			s := newBranchClub(t, acl.RoleCoach)
			initial := s.a.initialSnapshot(core)
			// Without a new epoch, which alone would make the snapshots invalid.
			v := s.b.oldRaise(s.c, acl.RoleBoard)
			s.follow(s.b, s.c, s.d)
			bad := s.c.member(2, "Not", "Allowed").ID
			s.follow(s.c, s.b, s.d)
			w := s.b
			if author == "only there" {
				w = s.c
			}
			w.writeSnapshotHLC(core, "000000000001-0000", nil, w.frontiers(core))
			s.choose([]*acl.Version{v}, s.unchanged)
			syncAll(s.a, s.d)
			if s.d.has(bad) {
				t.Error("the change came back with the snapshot")
			}
			if got := s.d.coreBase(); got != initial {
				t.Errorf("rebuilt from %s, want %s", got, initial)
			}
			s.d.wantSettled()
			converged(t, nil, s.a, s.d)
			// Nor does an admin device name it to a new device.
			if sc := s.d.mustStart(core); sc.Snapshot != nil && sc.Snapshot.Path != initial {
				t.Errorf("checkpoint names %s", sc.Snapshot.Path)
			}
		})
	}
}

// Without a base nothing is reset: the scope is incomplete, takes no new
// segment and names no floor, also after a restart and after restoring a
// backup from before. It is rebuilt once a base is there.
func TestBranchLeftWithoutBase(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	unsent := s.d.member(3, "Not", "Sent").ID
	backup := filepath.Join(t.TempDir(), "backup.db")
	s.d.exec(`VACUUM INTO ?`, backup)
	putBack := s.remove(s.a.initialSnapshot(core))
	later := s.a.member(4, "After", "Decision").ID
	s.a.syncWithoutSnapshot()

	check := func(when string) {
		t.Helper()
		rep := s.d.sync()
		if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) {
			t.Fatalf("%s: rebuilt %v, incomplete %v", when, rep.Rebuilt, rep.Incomplete)
		}
		if !s.d.has(bad) || s.d.has(later) {
			t.Errorf("%s: old data kept %v, new segment applied %v", when, s.d.has(bad), s.d.has(later))
		}
		if p, err := PendingRebuildScopes(ctx, s.d.conn); err != nil || !slices.Contains(p, core) {
			t.Errorf("%s: pending %v, %v", when, p, err)
		}
		if due, _ := s.d.recheck(); due != 1 {
			t.Errorf("%s: %d versions due", when, due)
		}
		// Nothing is written, although the scope has no own segment so far.
		if n := s.d.unsent(); n == 0 || rep.Unwritten != n || rep.Written != 0 {
			t.Errorf("%s: written %d, not written %d of %d", when, rep.Written, rep.Unwritten, n)
		}
		if _, err := s.d.startOf(core, s.d.club.Chain()); !errors.Is(err, ErrScopeUnchecked) || !errors.Is(err, ErrScopeNotStarted) {
			t.Errorf("%s: checkpoint entry: %v", when, err)
		}
	}
	check("first sync")
	s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	check("restart")
	if !s.d.has(unsent) {
		t.Error("own change lost")
	}
	if reason := s.d.restoreBackup(backup); reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if p := s.d.pending(); len(p) == 0 {
		t.Error("the restore lifted the pending state")
	}
	check("restore")

	putBack()
	syncAll(s.d, s.a, s.b)
	if s.d.has(bad) || !s.d.has(later) {
		t.Errorf("after the rebuild: c's member %v, a's %v", s.d.has(bad), s.d.has(later))
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// A segment that cannot be checked holds the scope without losing anything,
// and the check alone lifts that again when it turns out fine.
func TestBranchLeftSegmentMissing(t *testing.T) {
	t.Parallel()
	t.Run("does not count", func(t *testing.T) {
		s, bad := promoted(t)
		putBack := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
		if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || !s.d.has(bad) {
			t.Fatalf("incomplete %v, data kept %v", rep.Incomplete, s.d.has(bad))
		}
		putBack()
		if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || s.d.has(bad) {
			t.Fatalf("rebuilt %v, still there %v", rep.Rebuilt, s.d.has(bad))
		}
		s.d.wantSettled()
	})
	t.Run("counts", func(t *testing.T) {
		s := newBranchClub(t, acl.RoleCoach)
		v := s.b.oldRaise(s.c, acl.RoleBoard) // no new epoch, so b's change counts
		s.b.member(2, "Fine", "Everywhere")
		s.follow(s.b, s.d)
		s.choose([]*acl.Version{v}, s.unchanged)
		putBack := s.remove(layout.SegmentPath(s.b.dev.ID, core, 1))
		if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
			t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
		}
		putBack()
		if rep := s.d.sync(); len(rep.Incomplete) != 0 || len(rep.Rebuilt) != 0 {
			t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
		}
		s.d.wantSettled()
	})
}

// The rebuild and the end of the check are one transaction: when it is
// aborted at its last step, nothing has changed and the next sync, also after
// a restart, does it again.
func TestBranchLeftAborted(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	s.d.exec(`CREATE TRIGGER aborted BEFORE UPDATE OF recheck ON sync_acl_branches WHEN NEW.recheck = 'done' BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
	s.d.refresh()
	before := s.d.dump()
	if _, err := s.d.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	if s.d.dump() != before || !s.d.has(bad) {
		t.Error("an aborted rebuild changed data")
	}
	if p := s.d.pending(); p[core].reason != StartRebuildFailed {
		t.Errorf("pending %+v", p)
	}
	s.d.exec(`DROP TRIGGER aborted`)
	s.d.eng = New(s.d.conn, s.d.club, s.d.tr)
	syncAll(s.d, s.a, s.b)
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// A device that left the branch with an app without the rebuild goes on with
// the invalid change; migration 45 marks its branch as due.
func TestBranchLeftBeforeUpdate(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	s.d.refresh()
	s.d.exec(`UPDATE sync_acl_branches SET recheck = NULL`)
	later := s.a.member(4, "After", "Decision").ID
	syncAll(s.a, s.d)
	if !s.d.has(bad) || !s.d.has(later) {
		t.Fatalf("before the update: c's member %v, a's %v", s.d.has(bad), s.d.has(later))
	}
	s.d.exec(`UPDATE sync_acl_branches SET recheck = 'due' WHERE left_at IS NOT NULL`)
	syncAll(s.d, s.a, s.b)
	if s.d.has(bad) || !s.d.has(later) {
		t.Errorf("after the update: c's member %v, a's %v", s.d.has(bad), s.d.has(later))
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// A backup from the time on the lost branch brings the change back after the
// rebuild; the restored data is checked again.
func TestBranchLeftThenRestored(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	bad := s.c.member(2, "Not", "Allowed").ID
	s.follow(s.c, s.b, s.d)
	backup := filepath.Join(t.TempDir(), "backup.db")
	s.d.exec(`VACUUM INTO ?`, backup)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.sync()
	s.d.wantSettled()
	if reason := s.d.restoreBackup(backup); reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if !s.d.has(bad) {
		t.Fatal("the backup does not hold c's member")
	}
	syncAll(s.d, s.a, s.b)
	if s.d.has(bad) {
		t.Error("c's member is back after the restore")
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.b, s.d)
}

// A purge accepted only on the lost branch erased the values of a member this
// device had written, also from its history. The rebuild takes them from its
// own segments, so that it ends with the same data as the others.
func TestBranchLeftPurgeUndone(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	m := s.d.member(2, "Erika", "Musterfrau")
	syncAll(s.d, s.a, s.b, s.c)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	s.mem.Put(layout.SegmentPath(s.c.dev.ID, core, 1), s.c.craft(craft{scope: core, seq: 1,
		ops: []op.Op{purgeOp("members", map[string]any{"id": m.ID}, hlcAt(time.Now(), 9))}}))
	s.d.sync()
	const named = `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`
	if s.d.count(named) != 0 {
		t.Fatal("the purge was not applied")
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	// While d's own segment is unreadable, the values would be lost: it waits.
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
	if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
		t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
	}
	putBack()
	syncAll(s.a, s.d)
	if s.d.count(named) != 1 {
		t.Error("the erased values are not back")
	}
	// Nor does a later rebuild need the segment for them.
	if n := s.d.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND op LIKE '%Musterfrau%'`, s.d.dev.ID); n != 1 {
		t.Errorf("%d history entries hold the values", n)
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.d)
}

// Changes that count on both branches, but were ordered by a clock epoch only
// the lost one had, are applied again with the right one (§12): on d, which
// received them, and on b, which made them, whether it had sent them or not. A
// later change of a then wins everywhere, and nothing is sent twice.
func TestBranchLeftClockEpoch(t *testing.T) {
	t.Parallel()
	s, sent, waiting := epochClub(t)
	// a and d accept b's segment as it is, before b did anything.
	syncAll(s.a, s.d)
	if n := s.d.raised(); n != 0 {
		t.Errorf("%d clocks of the lost branch left on d", n)
	}
	s.d.wantSettled()
	converged(t, nil, s.a, s.d)

	rep := s.b.sync()
	if !slices.Contains(rep.Rebuilt, core) || rep.Written != 1 || rep.Unwritten != 0 || len(rep.Incomplete) != 0 {
		t.Fatalf("rebuilt %v, written %d, not written %d, incomplete %v", rep.Rebuilt, rep.Written, rep.Unwritten, rep.Incomplete)
	}
	if n := s.b.raised(); n != 0 || s.b.unsent() != 0 || !s.b.settled() {
		t.Errorf("b: %d of the lost clock epoch left, %d unsent, settled %v", n, s.b.unsent(), s.b.settled())
	}
	s.b.wantSettled()
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.b, s.d} {
		if n.first(sent) != "Newer" || n.first(waiting) != "Newer" {
			t.Errorf("%s: names %s and %s", n.name, n.first(sent), n.first(waiting))
		}
	}
	if got := s.a.voids(s.b, core); got != "" {
		t.Errorf("void segments %q", got)
	}
	converged(t, nil, s.a, s.b, s.d)
	if rep := s.b.sync(); rep.Written != 0 || len(rep.Rebuilt) != 0 {
		t.Errorf("written %d, rebuilt %v again", rep.Written, rep.Rebuilt)
	}
}

// Data of a scope this device could read only on the lost branch cannot be
// checked. It is not used again until it is rebuilt, should the device be
// allowed to read the scope later.
func TestBranchLeftScopeNotReadable(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c)
	s.choose([]*acl.Version{v}, s.unchanged)
	rep := s.c.sync()
	if len(rep.Incomplete) != 0 {
		t.Fatalf("incomplete %v", rep.Incomplete)
	}
	if p := s.c.pending()[db.ScopeFinance]; p.reason != StartScopeUnread {
		t.Fatalf("finance: %+v", p)
	}
	if due, _ := s.c.recheck(); due != 0 {
		t.Errorf("%d versions due", due)
	}
	if _, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if rep := s.c.sync(); !slices.Contains(rep.Rebuilt, db.ScopeFinance) {
		t.Errorf("rebuilt %v", rep.Rebuilt)
	}
	s.c.wantSettled()
	syncAll(s.a, s.b, s.c)
	converged(t, nil, s.a, s.b, s.c)
}
