package engine

import (
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// What a scope marked as unverified does and does not (ADR 0014, section 5, "What the
// mark does"). Nothing sets the mark yet, so the tests do.

// setMark marks scope s of n for reason, or takes the mark away with "".
func (n *node) setMark(s db.Scope, reason string) {
	n.t.Helper()
	n.exec(`INSERT INTO sync_scope_marks (scope, mark) VALUES (?1, NULLIF(?2, ''))
		ON CONFLICT (scope) DO UPDATE SET mark = excluded.mark`, s, reason)
}

// wantUnverified checks that n still has the mark of the member data and that rep
// names it and no other scope, in the words of the report, with device.
func (n *node) wantUnverified(rep *Report, reason, device string) {
	n.t.Helper()
	if want := []UnverifiedScope{{Scope: core, Reason: reason, Device: device}}; !slices.Equal(rep.Unverified, want) || n.mark() != reason {
		n.t.Errorf("%s: reported %+v, want %+v; mark %q", n.name, rep.Unverified, want, n.mark())
	}
}

// wantNoWord checks that n vouches for nothing in the member data: a snapshot is due,
// but n writes none, and its state is not settled.
func (n *node) wantNoWord() {
	n.t.Helper()
	before := n.eng.SnapshotSegments
	n.eng.SnapshotSegments = 1
	defer func() { n.eng.SnapshotSegments = before }()
	if got := n.written(2); got != 0 {
		n.t.Errorf("%s wrote %d snapshots", n.name, got)
	}
	if b := n.settledCore(); b != nil {
		n.t.Errorf("%s: settled state %+v", n.name, b)
	}
}

// settledCore returns the settled state of the member data of n, or nil.
func (n *node) settledCore() *ownBase {
	n.t.Helper()
	defer n.eng.withKeys()()
	b, err := n.eng.settledState(ctx, n.club.Chain(), core)
	if err != nil {
		n.t.Fatal(err)
	}
	return b
}

// A marked scope is used like any other, and the mark stays, also over a restart and
// with new ACL versions. Only snapshots of it are missing until the mark is gone.
func TestMarkedScopeWorks(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(core, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	if rep := j.sync(); len(rep.Unverified) != 0 {
		t.Fatalf("reported %+v without a mark", rep.Unverified)
	}
	j.setMark(core, MarkHandover)
	arrives(t, a, j)
	arrives(t, j, a)
	rep := j.sync()
	if len(rep.Incomplete)+len(rep.Starts)+len(rep.Rebuilt) != 0 {
		t.Errorf("report %+v, want complete: every floor is reached", rep)
	}
	j.wantUnverified(rep, MarkHandover, a.dev.ID)
	converged(t, []db.Scope{core}, a, j)

	j.reopen()
	j.wantUnverified(j.sync(), MarkHandover, a.dev.ID)
	a.admit(newNode(t, "x", a.tr), acl.RoleSecretary)
	version := j.club.Head().ACL.Version
	j.wantUnverified(j.sync(), MarkHandover, a.dev.ID)
	if j.club.Head().ACL.Version == version {
		t.Fatal("no new ACL version")
	}
	arrives(t, a, j)
	j.wantNoWord()

	j.setMark(core, "")
	if j.settledCore() == nil {
		t.Error("not settled without the mark")
	}
	j.eng.SnapshotSegments = 1
	if got := j.written(1); got != 1 {
		t.Errorf("wrote %d snapshots without the mark, want 1", got)
	}
}

// The report tells the reasons apart. Only a handover has a device it came from, and a
// scope with an open floor is incomplete as well.
func TestMarkedScopeReported(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(core, 1, nil)
	a.member(4, "Mia", "Muster")
	a.sync()
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, map[string]checkpoint.Floor{a.dev.ID: segmentFloor(t, a, 4)}))
	putBack := (&branchClub{t: t, mem: a.tr.(*transport.Memory)}).remove(layout.SegmentPath(a.dev.ID, core, 4))
	j.sync()
	j.setMark(core, MarkOtherBase)
	rep := j.sync()
	j.wantUnverified(rep, MarkOtherBase, "")
	wantCoreIncomplete(t, rep)
	putBack()
	rep = j.sync()
	j.wantUnverified(rep, MarkOtherBase, "")
	if len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v with every floor reached", rep.Incomplete)
	}

	// A scope the device may not read is not reported, but keeps the mark. The checkpoint
	// names no snapshot of this one, so there is no device.
	j.setMark(core, "")
	j.setMark(db.ScopeFinance, MarkHandover)
	if rep := j.sync(); len(rep.Unverified) != 1 || rep.Unverified[0] != (UnverifiedScope{Scope: db.ScopeFinance, Reason: MarkHandover}) {
		t.Errorf("reported %+v, want finance", rep.Unverified)
	}
	a.lowerRole(j, acl.RoleCoach)
	if rep := j.sync(); len(rep.Unverified) != 0 {
		t.Errorf("reported %+v without the right to read", rep.Unverified)
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_scope_marks WHERE scope = ? AND mark = ?`, db.ScopeFinance, MarkHandover); n != 1 {
		t.Error("the mark is gone with the right to read")
	}
}

// Nor does the device write a snapshot it owes, and it goes on owing it.
func TestMarkedScopeOwesSnapshot(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.setMark(core, MarkOtherBase)
	a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`, a.dev.ID, core)
	const owed = `SELECT COUNT(*) FROM sync_streams WHERE snapshot_owed = 1`
	if got := a.written(2); got != 0 || a.count(owed) != 1 {
		t.Errorf("wrote %d snapshots, %d owed", got, a.count(owed))
	}
	a.wantNotApproved(a.tr.(*transport.Memory), ErrScopeUnverified)
	a.setMark(core, "")
	if got := a.written(1); got != 1 || a.count(owed) != 0 {
		t.Errorf("without the mark: wrote %d snapshots, %d owed", got, a.count(owed))
	}
}

// What the device wrote from a settled state does not vouch for anything while the
// scope is marked: its own snapshot over a void segment is as little checkable as that
// of another device.
func TestMarkedScopeOwnSnapshot(t *testing.T) {
	t.Parallel()
	c := unprovable(t)
	own := c.ownSnapshot(c.r)
	if got := c.r.issueOf(own); got != snapOK {
		t.Fatalf("issue %d, want used", got)
	}
	c.r.setMark(core, MarkOtherBase)
	if got := c.r.issueOf(own); got != snapUnchecked {
		t.Errorf("issue %d with the mark, want unchecked", got)
	}
	c.r.wantNoWord()
	c.r.setMark(core, "")
	if got := c.r.issueOf(own); got != snapOK {
		t.Errorf("issue %d without the mark, want used", got)
	}
}

// The base of a marked scope proves and refutes no other snapshot, also as an ordinary
// one that lies in the folder and is the oldest there. What the engine found with it
// before counts no more, neither once the mark is set nor once the scope rests on it.
func TestMarkedScopeBaseNoReplayBase(t *testing.T) {
	t.Parallel()
	t.Run("without a void segment", func(t *testing.T) {
		t.Parallel()
		a := replayClub(t)
		first := a.coreBase()
		honest := a.writeSnapshot(core, 2, nil)
		forged := a.writeSnapshot(core, 3, mallory)
		for _, reason := range []string{"", MarkOtherBase, ""} {
			a.setMark(core, reason)
			for c, want := range map[*base]ReplayVerdict{honest: ReplayEqual, forged: ReplayDifferent} {
				base := first
				if reason != "" {
					// The next one in the folder is taken, if c is not that one itself.
					base, want = honest.path, ReplayDifferent
					if c == honest {
						base = forged.path
					}
				}
				if res := a.compareReplay(c); res.Verdict != want || res.Base != base {
					t.Errorf("mark %q: %+v, want verdict %d with %s", reason, res, want, base)
				}
			}
		}
	})
	t.Run("proof", func(t *testing.T) {
		t.Parallel()
		c := newVoidClub(t, acl.RoleBoard)
		c.write("cvc")
		syncAll(c.a, c.r)
		first := c.r.coreBase()
		same, _ := c.a.sealSnapshot(core, "0000019a1b2d-0004", nil, c.at(3))
		other, _ := c.a.sealSnapshot(core, "0000019a1b2d-0005", func(s *replica.Snapshot) {
			for i := range s.Rows {
				if cell, ok := s.Rows[i].Cells["last_name"]; ok {
					cell.V = "Changed"
					s.Rows[i].Cells["last_name"] = cell
				}
			}
		}, c.at(3))
		want := func(s, o snapIssue) {
			t.Helper()
			if gotS, gotO := c.r.issueNow(same), c.r.issueNow(other); gotS != s || gotO != o {
				t.Errorf("same state: issue %d, want %d; other state: %d, want %d", gotS, s, gotO, o)
			}
		}
		want(snapOK, snapInvalid)
		c.r.setMark(core, MarkHandover)
		want(snapUnchecked, snapUnchecked)
		// A snapshot that is not the base may still prove another one.
		c.r.exec(`UPDATE sync_scopes SET hash = 'sha256:x' WHERE scope = ?`, core)
		want(snapOK, snapInvalid)
		c.r.exec(`UPDATE sync_scopes SET hash = ? WHERE scope = ?`, c.fileHash(first), core)
		want(snapUnchecked, snapUnchecked)
		c.r.setMark(core, "")
		want(snapOK, snapInvalid)
	})
}

// An approval is refused for the mark, with a reason of its own and before anything is
// written, whatever start the usual rules would find. Without the mark it is found.
func TestApproveMarkedScope(t *testing.T) {
	t.Parallel()
	refused := func(t *testing.T, n *node) {
		t.Helper()
		for _, reason := range []string{MarkHandover, MarkOtherBase} {
			n.setMark(core, reason)
			n.wantNotApproved(n.tr.(*transport.Memory), ErrScopeUnverified)
		}
	}
	t.Run("snapshot of another device", func(t *testing.T) {
		t.Parallel()
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		j.sync()
		refused(t, j)
		// Resumed, it is refused alike.
		if _, err := j.startOf(core, j.club.Chain()); !errors.Is(err, ErrScopeUnverified) {
			t.Errorf("start: %v", err)
		}
		j.setMark(core, "")
		wantPinned(t, a.tr, j.joins(j.tr.(*transport.Memory)).Scopes[core], c.path)
	})
	t.Run("older own snapshot", func(t *testing.T) {
		t.Parallel()
		c := unprovable(t)
		own := c.ownSnapshot(c.r)
		c.ownSnapshot(c.a) // newer, and not checkable for r
		refused(t, c.r)
		c.r.setMark(core, "")
		wantPinned(t, c.mem, c.r.joins(c.mem).Scopes[core], own)
	})
	t.Run("streams", func(t *testing.T) {
		t.Parallel()
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		a.cannotWrite(core)
		refused(t, a)
		a.setMark(core, "")
		if sc := a.mustStart(core); sc.Kind != checkpoint.KindStreams {
			t.Errorf("entry %+v, want streams", sc)
		}
	})
	t.Run("new snapshot", func(t *testing.T) {
		t.Parallel()
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		refused(t, a)
		if n := len(a.snapshotsBy(core, a.dev.ID)); n != 0 {
			t.Errorf("%d snapshots", n)
		}
		a.setMark(core, "")
		if a.mustStart(core).Kind != checkpoint.KindSnapshot {
			t.Error("no snapshot written without the mark")
		}
	})
	// Another scope would need a new snapshot first, and is looked at before.
	t.Run("another scope", func(t *testing.T) {
		t.Parallel()
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		a.setMark(db.ScopeInventory, MarkHandover)
		a.wantNotApproved(a.tr.(*transport.Memory), ErrScopeUnverified)
		// A device that may not read the scope is approved.
		a.setMark(db.ScopeInventory, "")
		a.setMark(db.ScopeFinance, MarkHandover)
		x := newNode(t, "x", a.tr)
		if _, err := a.eng.Approve(ctx, x.dev.ID, a.request(x, acl.RoleCoach)); err != nil {
			t.Fatal(err)
		}
		if _, named := a.finish(x).Scopes[db.ScopeFinance]; named {
			t.Error("the coach may read the finances")
		}
	})
}

// The short cuts of recheckBase let a base pass, which clears base_due. The mark does
// not depend on that, nor on how the base was accepted.
func TestMarkOutlastsBaseCheck(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, n *node) {
		t.Helper()
		n.setMark(core, MarkOtherBase)
		n.exec(`UPDATE sync_scopes SET base_due = 1, accepted = 'unproven' WHERE scope = ?`, core)
		base := n.coreBase()
		for range 2 {
			rep := n.sync()
			if len(rep.Incomplete)+len(rep.Rebuilt) != 0 || n.basesDue() != 0 || n.coreBase() != base {
				t.Errorf("incomplete %v, rebuilt %v, %d due, base %s", rep.Incomplete, rep.Rebuilt, n.basesDue(), n.coreBase())
			}
			n.wantUnverified(rep, MarkOtherBase, "")
			n.reopen()
		}
		n.exec(`UPDATE sync_scopes SET accepted = 'own', assumed = '{}' WHERE scope = ?`, core)
		n.wantNoWord()
		n.wantNotApproved(n.tr.(*transport.Memory), ErrScopeUnverified)
	}
	t.Run("no lost version known", func(t *testing.T) {
		t.Parallel()
		check(t, newBranchClub(t, acl.RoleBoard).a)
	})
	t.Run("base from before the fork", func(t *testing.T) {
		t.Parallel()
		s, _ := promoted(t)
		syncAll(s.a, s.b, s.d)
		check(t, s.b)
	})
	t.Run("file gone, covers nothing", func(t *testing.T) {
		t.Parallel()
		s, _ := promoted(t)
		syncAll(s.a, s.b, s.d)
		s.remove(s.a.initialSnapshot(core))
		check(t, s.b)
	})
}

// A marked device leaves a branch of the ACL, which settles all bases, with and without
// a rebuild.
func TestMarkOutlastsBranchLeft(t *testing.T) {
	t.Parallel()
	t.Run("rebuilt", func(t *testing.T) {
		t.Parallel()
		s, bad := promoted(t)
		s.d.setMark(core, MarkHandover)
		s.d.exec(`UPDATE sync_scopes SET base_due = 1, accepted = 'unproven' WHERE scope = ?`, core)
		rep := s.d.sync()
		if !slices.Contains(rep.Rebuilt, core) || s.d.has(bad) {
			t.Fatalf("rebuilt %v, c's member %v", rep.Rebuilt, s.d.has(bad))
		}
		s.wantMarkedAfterBranch()
	})
	t.Run("not rebuilt", func(t *testing.T) {
		t.Parallel()
		s := newBranchClub(t, acl.RoleCoach)
		v := s.b.oldRaise(s.c, acl.RoleBoard) // no new epoch, so b's change counts
		s.b.member(2, "Fine", "Everywhere")
		s.follow(s.b, s.d)
		s.choose([]*acl.Version{v}, s.unchanged)
		s.d.setMark(core, MarkHandover)
		s.d.exec(`UPDATE sync_scopes SET base_due = 1, accepted = 'unproven' WHERE scope = ?`, core)
		if rep := s.d.sync(); len(rep.Rebuilt) != 0 {
			t.Fatalf("rebuilt %v", rep.Rebuilt)
		}
		s.wantMarkedAfterBranch()
	})
}

// wantMarkedAfterBranch checks that d is done with the branch it left, and its member
// data still marked as handed over. Its checkpoint names positions only, so there is no
// device to report.
func (s *branchClub) wantMarkedAfterBranch() {
	s.t.Helper()
	s.d.wantSettled()
	if n := s.d.basesDue(); n != 0 {
		s.t.Errorf("%d bases due", n)
	}
	rep := s.d.sync()
	s.d.wantUnverified(rep, MarkHandover, "")
	if len(rep.Incomplete)+len(rep.Rebuilt) != 0 {
		s.t.Errorf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
	}
	s.d.wantNoWord()
	s.d.wantNotApproved(s.mem, ErrScopeUnverified)
	arrives(s.t, s.b, s.d)
}

// A rebuild for a revocation keeps the mark, and the device still vouches for nothing.
func TestMarkOutlastsRebuild(t *testing.T) {
	t.Parallel()
	a, b, j, c := rebuildClub(t, false)
	j.setMark(core, MarkHandover)
	own := ownChange(j)
	revoke(t, a, b)
	rep := j.sync()
	wantRebuilt(t, j, rep, c.path, own)
	j.wantUnverified(rep, MarkHandover, a.dev.ID)
	j.wantNoWord()
}

// The check of old bases takes another base as soon as one is there, but not for a
// marked scope: that would be rebuilt again and again. Nor is it incomplete for that.
func TestReplaceBasesLeavesMarked(t *testing.T) {
	t.Parallel()
	s, path, members := lacking(t)
	s.remove(path) // so that the base cannot be checked
	s.d.update()
	s.d.setMark(core, MarkOtherBase)
	for range 2 {
		rep := s.d.sync()
		if len(rep.Rebuilt)+len(rep.Incomplete) != 0 || s.d.coreBase() != path || s.d.basesDue() != 1 {
			t.Fatalf("rebuilt %v, incomplete %v, base %s, %d due", rep.Rebuilt, rep.Incomplete, s.d.coreBase(), s.d.basesDue())
		}
		s.d.wantUnverified(rep, MarkOtherBase, "")
	}
	arrives(t, s.b, s.d)

	// A scope that is not marked is replaced all the same. With the member data every
	// scope is rebuilt, once, and a mark of another one stays.
	s.d.setMark(core, "")
	s.d.setMark(db.ScopeFinance, MarkHandover)
	s.d.exec(`UPDATE sync_scopes SET base_due = 1 WHERE scope = ?`, db.ScopeFinance)
	rep := s.d.sync()
	if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || !s.d.has(members[0]) || !s.d.has(members[1]) {
		t.Errorf("rebuilt %v, incomplete %v, members %v %v", rep.Rebuilt, rep.Incomplete, s.d.has(members[0]), s.d.has(members[1]))
	}
	for range 2 {
		if len(rep.Unverified) != 1 || rep.Unverified[0].Scope != db.ScopeFinance {
			t.Errorf("reported %+v, want finance", rep.Unverified)
		}
		if rep = s.d.sync(); len(rep.Rebuilt) != 0 {
			t.Errorf("rebuilt again: %v", rep.Rebuilt)
		}
	}
}

// Reaching all floors is not recorded for a scope the device may not read: its state
// does not follow the folder. What is recorded stays, and goes on once it may read again.
func TestFloorsReachedNotReadable(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	a.admitPinned(j, acl.RoleBoard, nil)
	j.sync()
	reached := func(s db.Scope) bool {
		t.Helper()
		return j.count(`SELECT COUNT(*) FROM sync_scope_marks WHERE scope = ? AND floors_reached = 1`, s) == 1
	}
	if !reached(db.ScopeFinance) || !reached(db.ScopeMembersBank) {
		t.Fatal("not recorded after the start")
	}
	j.exec(`DELETE FROM sync_scope_marks WHERE scope = ?`, db.ScopeMembersBank)
	a.lowerRole(j, acl.RoleCoach)
	for range 2 {
		j.sync()
		if !reached(db.ScopeFinance) || reached(db.ScopeMembersBank) {
			t.Errorf("finance recorded %v, want it kept; bank data recorded %v, want it left out", reached(db.ScopeFinance), reached(db.ScopeMembersBank))
		}
	}
	if _, err := a.club.ChangeRole(ctx, j.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if j.sync(); !reached(db.ScopeMembersBank) {
		t.Error("not recorded with the right to read")
	}
}

// A removal lowers a floor to a position above 0. Until a base follows, the rebuild
// waits and the floor is checked anew, but that all were reached once stays recorded. A
// device that never had reached them records nothing then.
func TestFloorsReachedOutlastsLoweredFloor(t *testing.T) {
	t.Parallel()
	for _, before := range []bool{true, false} {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		j.sync()
		wantFloor(t, j, b.dev.ID, 2, true)
		if !j.allReached() {
			t.Fatal("not recorded after the start")
		}
		if !before {
			j.exec(`UPDATE sync_scope_marks SET floors_reached = 0 WHERE scope = ?`, core)
		}
		revokeOnX(t, x, b)
		// Another file in the place of the segment there keeps the new floor open.
		path := layout.SegmentPath(b.dev.ID, core, 1)
		raw := a.take(path)
		a.put(path, []byte("damaged"))
		j.sync()
		wantFloor(t, j, b.dev.ID, 1, false)
		if _, waits := j.pending()[core]; !waits || j.allReached() != before {
			t.Errorf("waits %v, recorded %v, want %v", waits, j.allReached(), before)
		}
		a.put(path, raw)
		r := replacementOnX(t, a, x, b, "")
		wantCutoffState(t, j, j.sync(), r)
		if !j.allReached() {
			t.Error("not recorded after the rebuild")
		}
	}
}
