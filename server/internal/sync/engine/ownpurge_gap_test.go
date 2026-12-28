package engine

import (
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover a final erasure of this device that counts and can be
// read after a restore, while an older own segment is missing in the folder (#837).

// gapErasure is a club in which d changed a member (segment 1, waiting in the outbox of
// the backup), added another one (segment 2) and erased the first one for good (segment
// 3), before it was restored.
type gapErasure struct {
	*withheldErasure
	other string
}

// newGapErasure returns such a club. branch lets d leave a branch of the ACL without a
// void segment of its own.
func newGapErasure(t *testing.T, branch bool) *gapErasure {
	t.Helper()
	openPurgeGate(t)
	w := &gapErasure{withheldErasure: &withheldErasure{branchClub: newBranchClub(t, acl.RoleCoach), backups: map[string]string{}}}
	w.member = w.b.former(2, "Musterfrau")
	w.b.adjust(w.member, 5)
	syncAll(w.b, w.a, w.d)
	w.d.edit(w.member, 2, "Musterfrau", "Edited", nil)
	w.d.adjust(w.member, 7)
	w.backups[inTheOutbox] = w.d.backupOf()
	w.d.sync()
	w.other = w.d.member(3, "Other", "Change").ID
	w.d.sync()
	w.d.erase(w.member, "Musterfrau")
	w.d.sync()
	if _, last := w.d.stream(w.d.dev.ID, core); last != 3 || w.d.toSend() != 0 {
		t.Fatalf("%d segments, outbox %s", last, w.d.takenBack())
	}
	if branch {
		v, err := w.b.club.ChangeRole(ctx, w.b.dev.ID, acl.RoleBoard)
		if err != nil {
			t.Fatal(err)
		}
		w.d.sync()
		w.choose([]*acl.Version{v}, w.unchanged)
		w.d.sync()
	}
	w.goBack()
	return w
}

// goBack restores the backup.
func (w *gapErasure) goBack() {
	w.t.Helper()
	w.d.mustRestore(w.copyBackup(w.backups[inTheOutbox]))
	if w.d.named("Musterfrau") != 1 || w.d.holdsOwn(3) || w.d.count(heldInOutbox) != 2 {
		w.t.Fatal("the backup has the erasure")
	}
}

// without removes the own segment seq of d.
func (w *gapErasure) without(seq uint64) (putBack func()) {
	w.t.Helper()
	return w.remove(layout.SegmentPath(w.d.dev.ID, core, seq))
}

// syncWithout syncs d while its segment seq is missing.
func (w *gapErasure) syncWithout(seq uint64) *Report {
	w.t.Helper()
	putBack := w.without(seq)
	defer putBack()
	return w.d.sync()
}

// wantGap fails unless d has the erasure, but lacks the segment gap, and says so.
func (w *gapErasure) wantGap(gap uint64, rep *Report) {
	w.t.Helper()
	if w.d.settled() || !w.d.holdsOwn(3) || w.d.holdsOwn(int(gap)) || int(gap) <= w.d.settledSeq() {
		w.t.Errorf("settled %v up to %d, erasure read back %v, segment %d read back %v",
			w.d.settled(), w.d.settledSeq(), w.d.holdsOwn(3), gap, w.d.holdsOwn(int(gap)))
	}
	if !slices.Contains(w.d.missing(), core) || !slices.Contains(rep.Incomplete, core) {
		w.t.Errorf("missing %v, incomplete %v", w.d.missing(), rep.Incomplete)
	}
	if all, marked := w.d.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND seq = 3`, w.d.dev.ID), w.d.count(readEarly); marked == 0 || marked != all {
		w.t.Errorf("%d of %d entries of the erasure marked", marked, all)
	}
	if n := w.d.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ? AND snapshot_owed = 1`, w.d.dev.ID, core); n != 1 {
		w.t.Error("no snapshot owed")
	}
}

// wantDone lets all sync with every file and fails unless d is settled and all have the
// same data, without the values the erasure took.
func (w *gapErasure) wantDone() {
	w.t.Helper()
	syncAll(w.d, w.a, w.b, w.d)
	w.wantNoValues("all files there")
	nodes := []*node{w.a, w.b, w.d}
	wantCount(w.t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ? AND last_name = 'Change'`, w.other)
	wantCount(w.t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	_, last := w.d.stream(w.d.dev.ID, core)
	if !w.d.settled() || w.d.settledSeq() != last || w.d.toSend() != 0 || len(w.d.missing()) != 0 || w.d.count(readEarly) != 0 {
		w.t.Errorf("settled %v up to %d of %d, %d unsent, missing %v, %d marked",
			w.d.settled(), w.d.settledSeq(), last, w.d.toSend(), w.d.missing(), w.d.count(readEarly))
	}
	w.d.wantUndone()
	converged(w.t, nil, nodes...)
}

// The erasure takes its values out of the outbox before anything is sent. Other changes
// go out meanwhile, also after a restart. With the file back nothing is missing.
func TestOwnErasureActsAboveGap(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct {
		branch bool
		gap    uint64
	}{
		"the change itself":              {false, 1},
		"another change":                 {false, 2},
		"the change itself, branch left": {true, 1},
		"another change, branch left":    {true, 2},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			w := newGapErasure(t, c.branch)
			rep := w.syncWithout(c.gap)
			w.wantNoValues("first sync")
			w.wantGap(c.gap, rep)
			if rep.ReadBack != 1 {
				t.Errorf("read back %d segments", rep.ReadBack)
			}
			w.d.member(4, "Written", "Meanwhile")
			w.d.restart()
			if rep = w.syncWithout(c.gap); rep.Written != 1 || rep.Unwritten != 0 || rep.ReadBack != 0 {
				t.Errorf("%d segments written, %d changes not, %d read back", rep.Written, rep.Unwritten, rep.ReadBack)
			}
			w.wantGap(c.gap, rep)
			w.wantNoValues("second sync")
			w.wantDone()
		})
	}
}

// The history of the backup holds the changes of the missing file: d made the member
// itself. After a branch was left nothing can be settled without that file, but d goes on
// sending, and the erasure acts.
func TestOwnErasureActsAboveGapInHistory(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	member := s.d.former(2, "Musterfrau")
	s.d.adjust(member, 5)
	s.d.sync()
	s.d.edit(member, 2, "Musterfrau", "Edited", nil)
	s.d.adjust(member, 7)
	backup := s.d.backupOf()
	s.d.sync()
	s.d.erase(member, "Musterfrau")
	s.d.sync()
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.d.sync()
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.sync()
	s.d.mustRestore(backup)
	for i := range 3 {
		number := 10 + i
		s.d.member(number, "Written", "Meanwhile")
		putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
		rep := s.d.sync()
		putBack()
		if got := s.d.holding(2); len(got) != 0 || s.d.count(heldInOutbox) != 0 {
			t.Fatalf("sync %d: segments %v hold erased values, outbox %s", i, got, s.d.takenBack())
		}
		if s.d.settled() || !s.d.holdsOwn(3) || rep.Written != 1 || rep.Unwritten != 0 || !slices.Contains(rep.Incomplete, core) {
			t.Errorf("sync %d: settled %v, erasure read back %v, %d segments written, %d changes not, incomplete %v",
				i, s.d.settled(), s.d.holdsOwn(3), rep.Written, rep.Unwritten, rep.Incomplete)
		}
	}
	nodes := []*node{s.a, s.b, s.d}
	syncAll(s.d, s.a, s.b, s.d)
	wantCount(t, 0, nodes, heldInHistory)
	wantCount(t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	if !s.d.settled() || s.d.toSend() != 0 || len(s.d.missing()) != 0 || s.d.count(readEarly) != 0 {
		t.Errorf("settled %v, %d unsent, missing %v, %d marked", s.d.settled(), s.d.toSend(), s.d.missing(), s.d.count(readEarly))
	}
	converged(t, nil, nodes...)
}

// Only the erasure is missing in the history, and an older segment only in the folder.
// Once the erasure is read back, the history lacks nothing: the scope is not incomplete
// any more, though the stream still cannot be settled. No snapshot may come of that.
func TestOwnErasureAboveGapLeavesNothingMissing(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	member := s.d.former(2, "Musterfrau")
	s.d.adjust(member, 7)
	s.d.sync()
	s.d.member(3, "Other", "Change")
	s.d.sync()
	backup := s.d.backupOf()
	s.d.erase(member, "Musterfrau")
	s.d.sync()
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.d.sync()
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.sync()
	s.d.mustRestore(backup)
	if !s.d.holdsOwn(1) || !s.d.holdsOwn(2) || s.d.holdsOwn(3) {
		t.Fatal("the history lacks something else than the erasure")
	}
	s.d.eng.SnapshotSegments = 1
	before, upTo := len(s.d.snapshotsBy(core, s.d.dev.ID)), s.d.settledSeq()
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 1))
	for i := range 3 {
		if i > 0 {
			s.d.member(10+i, "Written", "Meanwhile")
		}
		rep := s.d.sync()
		if !s.d.holdsOwn(3) || len(s.d.missing()) != 0 || s.d.toSend() != 0 {
			t.Fatalf("sync %d: erasure read back %v, missing %v, %d unsent", i, s.d.holdsOwn(3), s.d.missing(), s.d.toSend())
		}
		if i > 0 && slices.Contains(rep.Incomplete, core) {
			t.Errorf("sync %d: incomplete %v", i, rep.Incomplete)
		}
		if s.d.settled() || s.d.settledSeq() != upTo {
			t.Errorf("sync %d: settled %v up to %d", i, s.d.settled(), s.d.settledSeq())
		}
		if n := len(s.d.snapshotsBy(core, s.d.dev.ID)); len(rep.Snapshots) != 0 || n != before {
			t.Errorf("sync %d: snapshots of %v written, %d in the folder, want %d", i, rep.Snapshots, n, before)
		}
		if _, err := s.d.startOf(core, s.d.club.Chain()); !errors.Is(err, ErrSnapshotOwed) {
			t.Errorf("sync %d: start for a new device: %v", i, err)
		}
	}
	putBack()
	// With the file the stream is settled, and the snapshot d owes is written.
	if rep := s.d.sync(); !s.d.settled() || !slices.Contains(rep.Snapshots, core) {
		t.Errorf("settled %v, snapshots of %v written", s.d.settled(), rep.Snapshots)
	}
	nodes := []*node{s.a, s.b, s.d}
	syncAll(s.d, s.a, s.b, s.d)
	wantCount(t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	converged(t, nil, nodes...)
}

// The same while the scope waits for a rebuild because of a revocation, which does not
// hold its changes back.
func TestOwnErasureActsAboveGapBeforeRebuild(t *testing.T) {
	w := newGapErasure(t, false)
	w.d.mustRebuild(w.b)
	w.syncWithout(1)
	w.wantNoValues("rebuild pending")
	w.wantDone()
}

// The app stopped after the check of the branch, before the stream was looked at. The
// next sync sends first.
func TestOwnErasureActsAboveGapAfterInterruption(t *testing.T) {
	w := newGapErasure(t, true)
	w.d.refresh()
	func() {
		defer w.d.eng.withKeys()()
		if err := w.d.eng.revalidate(ctx, w.d.club.Chain(), nil, &Report{}); err != nil {
			t.Fatal(err)
		}
	}()
	if due, _ := w.d.recheck(); due != 0 || w.d.holdsOwn(3) {
		t.Fatalf("%d versions due, erasure read back %v", due, w.d.holdsOwn(3))
	}
	w.d.restart()
	w.syncWithout(1)
	w.wantNoValues("synced again")
	w.wantDone()
}

// A segment of which only the key is missing is on the hash chain too: the erasure below
// it acts.
func TestOwnErasureBelowSegmentWithoutKey(t *testing.T) {
	w := newGapErasure(t, false)
	w.d.sync()
	if _, err := w.a.club.Revoke(ctx, w.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	w.d.refresh()
	w.d.member(4, "Written", "Later")
	w.d.sync() // segment 4, with a key of the new epoch
	w.goBack()
	keyBack := w.dropKey(w.d, 2)
	w.syncWithout(1)
	wantCount(t, 0, []*node{w.d}, heldInOutbox)
	if !w.d.holdsOwn(3) || w.d.holdsOwn(4) || w.d.holdsOwn(1) {
		t.Errorf("read back: erasure %v, the one without key %v, the gap %v", w.d.holdsOwn(3), w.d.holdsOwn(4), w.d.holdsOwn(1))
	}
	keyBack()
	w.wantDone()
}

// A file with other content is no part of the hash chain.
func TestForgedErasureTakesNothing(t *testing.T) {
	w := newGapErasure(t, false)
	path := layout.SegmentPath(w.d.dev.ID, core, 3)
	raw, err := w.mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	forged := slices.Clone(raw)
	forged[len(forged)-1] ^= 1
	putBack := w.remove(path)
	w.mem.Put(path, forged)
	w.d.refresh()
	func() {
		defer w.d.eng.withKeys()()
		if err := w.d.eng.readBackErasures(ctx, w.d.club.Chain(), nil, &Report{}); err != nil {
			t.Fatal(err)
		}
	}()
	if w.d.purgeOps() != 0 || w.d.named("Musterfrau") != 1 {
		t.Error("an erasure with other content was applied")
	}
	if err := w.mem.Delete(ctx, path); err != nil {
		t.Fatal(err)
	}
	putBack()
	w.syncWithout(1)
	w.wantNoValues("the file is back")
	w.wantDone()
}

// Behind a segment that every other device refuses, no erasure counts for them. One that
// is void stops nothing.
func TestErasureBehindRefusedSegment(t *testing.T) {
	w := newGapErasure(t, false)
	w.d.refresh()
	defer w.d.eng.withKeys()()
	chain := w.d.club.Chain()
	reachable := func(want int) {
		t.Helper()
		segs, err := w.d.eng.reachableErasures(ctx, chain, core)
		if err != nil || len(segs) != want {
			t.Errorf("%d segments, want %d (%v)", len(segs), want, err)
		}
	}
	reachable(1)
	for ref, c := range w.d.eng.checked {
		if ref.device == w.d.dev.ID && ref.scope == core && ref.seq == 2 {
			w.d.eng.checked[ref] = segmentCheck{void: true, prev: c.prev}
			reachable(1)
			w.d.eng.checked[ref] = segmentCheck{prev: c.prev}
			reachable(0)
			return
		}
	}
	t.Fatal("segment 2 was not checked")
}

// An erasure of a void segment takes nothing away, also not above a gap, and the changes
// go on.
func TestVoidErasureAboveGapTakesNothing(t *testing.T) {
	var backup string
	s, member := sentChange(t, false, func(s *branchClub, _ string) {
		s.d.member(3, "Other", "Change")
	}, func(s *branchClub, member string) {
		s.d.edit(member, 2, "Musterfrau", "Edited", nil)
		s.d.adjust(member, 7)
		backup = s.d.backupOf()
		s.d.sync()
		s.d.erase(member, "Musterfrau")
		s.d.sync()
	})
	s.d.mustRestore(backup)
	putBack := s.remove(layout.SegmentPath(s.d.dev.ID, core, 2))
	for range 2 {
		s.d.sync()
		if s.d.purgeOps() != 0 || s.d.named("Musterfrau") != 1 || s.d.count(heldInOutbox)+s.d.count(heldInHistory) < 2 {
			t.Fatalf("%d erasures, outbox %s", s.d.purgeOps(), s.d.takenBack())
		}
	}
	putBack()
	s.role(s.d, acl.RoleSecretary)
	nodes := []*node{s.a, s.b, s.d}
	syncAll(s.d, s.a, s.b, s.d)
	wantCount(t, 1, nodes, hasName, member, "Edited")
	wantCount(t, 1, nodes, hasYears, member, 7)
	converged(t, nil, nodes...)
}

// Nothing is lost for good: if a change of branch makes the erasure void later, the
// changes are complete once the file is back. The erasure was made on the branch that
// loses in the end, where d is an admin.
func TestOwnErasureAboveGapThatTurnsVoid(t *testing.T) {
	openPurgeGate(t)
	w := &gapErasure{withheldErasure: &withheldErasure{branchClub: newBranchClub(t, acl.RoleCoach), backups: map[string]string{}}}
	w.member = w.b.former(2, "Musterfrau")
	w.b.adjust(w.member, 5)
	syncAll(w.b, w.a, w.d)
	v, err := w.b.club.ChangeRole(ctx, w.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	w.follow(w.b, w.d)
	w.d.edit(w.member, 2, "Musterfrau", "Edited", nil)
	w.d.adjust(w.member, 7)
	backup := w.d.backupOf()
	w.d.sync()
	w.other = w.d.member(3, "Other", "Change").ID
	w.d.sync()
	w.d.erase(w.member, "Musterfrau")
	w.d.sync()
	w.d.mustRestore(backup)
	w.syncWithout(1)
	w.wantNoValues("the erasure counts")

	putBack := w.without(1)
	w.choose([]*acl.Version{v}, func() (*acl.Version, error) { return w.a.lowerRole(w.d, acl.RoleSecretary), nil })
	w.d.sync()
	w.d.sync()
	putBack()
	nodes := []*node{w.a, w.b, w.d}
	syncAll(w.d, w.a, w.b, w.d)
	wantCount(t, 1, nodes, hasName, w.member, "Edited")
	wantCount(t, 1, nodes, hasYears, w.member, 7)
	wantCount(t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ?`, w.other)
	if w.d.purgeOps() != 0 || w.d.toSend() != 0 || !w.d.settled() || len(w.d.missing()) != 0 {
		t.Errorf("%d erasures, %d unsent, settled %v, missing %v", w.d.purgeOps(), w.d.toSend(), w.d.settled(), w.d.missing())
	}
	converged(t, nil, nodes...)
}
