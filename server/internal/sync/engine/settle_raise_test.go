package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover sync_streams.settled_seq when the history lacks
// own segments that count too, not only void ones.

// settledSeq returns the last segment of n's own stream of members.core up to
// which nothing of a void one is missing.
func (n *node) settledSeq() int {
	n.t.Helper()
	return n.count(`SELECT settled_seq FROM sync_streams WHERE device_id = ? AND scope = ?`, n.dev.ID, core)
}

// holdsOwn reports whether n's history holds its own segment seq of members.core.
func (n *node) holdsOwn(seq int) bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND scope = ? AND seq = ?`, n.dev.ID, core, seq) != 0
}

// leaveAgain is another change of branch that n's streams have to be checked
// for, with the same verdicts as before.
func (n *node) leaveAgain() {
	n.t.Helper()
	n.exec(`UPDATE sync_acl_branches SET recheck = 'due' WHERE recheck = 'done'`)
	n.exec(`UPDATE sync_streams SET own_checked = 0`)
}

// lostBoth lets b restore a backup from before its segments 1, which counts,
// and 2, which is void and whose key only the lost branch has.
func lostBoth(t *testing.T) (s *branchClub, counts, void string) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	backup := s.b.backupOf()
	counts = s.b.member(5, "Before", "Decision").ID
	s.b.sync()
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	void = s.b.member(2, "Raised", "Epoch").ID
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	s.b.mustRestore(backup)
	if s.b.has(counts) || s.b.has(void) {
		t.Fatal("the backup holds the changes")
	}
	return s, counts, void
}

// Once the segment that counts is read back too, nothing of the stream is
// missing: a later change of branch does not need the void segment again, whose
// changes were sent long ago, so its key may be gone.
func TestSettledOnceReadBack(t *testing.T) {
	t.Parallel()
	for _, older := range []bool{false, true} {
		s, counts, void := lostBoth(t)
		s.b.sync()
		syncAll(s.a, s.b, s.d)
		if older {
			// As an app version left it that did not raise the mark.
			s.b.exec(`UPDATE sync_streams SET settled_seq = 0`)
			s.b.sync()
		}
		s.dropKey(s.b, 2)
		s.b.leaveAgain()
		if rep := s.b.sync(); len(rep.MissingKeys) != 0 || len(rep.Incomplete) != 0 || !s.b.settled() || rep.Written != 0 {
			t.Errorf("older version %v: keys %v, incomplete %v, settled %v, written %d", older, rep.MissingKeys, rep.Incomplete, s.b.settled(), rep.Written)
		}
		for _, n := range []*node{s.a, s.b, s.d} {
			if !n.has(counts) || !n.has(void) {
				t.Errorf("%s: member that counts %v, void one %v", n.name, n.has(counts), n.has(void))
			}
		}
		converged(t, nil, s.a, s.b, s.d)
	}
}

// A final erasure this device only noted, as it was no admin, is not sent after
// a later change of branch either, although it is an admin again.
func TestNotedPurgeNotSentAfterReadBack(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleCoach)
	backup := s.d.backupOf()
	erased := s.d.former(2, "Musterfrau")
	syncAll(s.d, s.a, s.b)
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.d)
	s.d.erase(erased, "Musterfrau")
	s.d.sync()
	s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleSecretary), nil })
	s.d.mustRestore(backup)
	syncAll(s.d, s.a, s.b, s.d)
	s.d.wantUndone(undoneMember(erased, true))
	if !s.d.settled() || s.d.named("Musterfrau") != 1 {
		t.Fatalf("settled %v, %d named", s.d.settled(), s.d.named("Musterfrau"))
	}

	s.role(s.d, acl.RoleBoard)
	s.d.leaveAgain()
	syncAll(s.d, s.a, s.b)
	if !s.d.settled() || s.d.purgeOps() != 0 {
		t.Errorf("settled %v, %d erasures sent without a new confirmation", s.d.settled(), s.d.purgeOps())
	}
	for _, n := range []*node{s.a, s.b, s.d} {
		if n.named("Musterfrau") != 1 {
			t.Errorf("%s: %d named", n.name, n.named("Musterfrau"))
		}
	}
	s.d.wantUndone(undoneMember(erased, true))
	converged(t, nil, s.a, s.b, s.d)
}

// While the segment that counts cannot be read back, the mark stays below it, at
// whichever point of the sync its file or key goes. Nothing is lost.
func TestSettledStaysLowWhileReadBackIsIncomplete(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, n *node) {
		t.Helper()
		if n.settledSeq() > 0 && !n.holdsOwn(1) {
			t.Errorf("settled up to %d without segment 1", n.settledSeq())
		}
	}
	finish := func(t *testing.T, s *branchClub, counts, void string) {
		t.Helper()
		syncAll(s.b, s.a, s.d, s.b)
		if s.b.settledSeq() < 2 || len(s.b.missing()) != 0 {
			t.Errorf("settled up to %d, missing %v", s.b.settledSeq(), s.b.missing())
		}
		for _, n := range []*node{s.a, s.b, s.d} {
			if !n.has(counts) || !n.has(void) {
				t.Errorf("%s: member that counts %v, void one %v", n.name, n.has(counts), n.has(void))
			}
		}
		converged(t, nil, s.a, s.b, s.d)
	}
	t.Run("file", func(t *testing.T) {
		s, counts, void := lostBoth(t)
		folder := s.b.eng.Tr
		short := false // settled, but not read back
		for reads := 0; !s.b.holdsOwn(1); reads++ {
			if reads > 50 {
				t.Fatal("never read back")
			}
			s.b.eng.Tr = &fadingFile{folder, layout.SegmentPath(s.b.dev.ID, core, 1), reads}
			rep := s.b.sync()
			check(t, s.b)
			if !s.b.holdsOwn(1) && !slices.Contains(rep.Incomplete, core) {
				t.Errorf("%d reads: not incomplete", reads)
			}
			short = short || (s.b.settled() && !s.b.holdsOwn(1))
		}
		if !short {
			t.Error("the case of a settled stream that is not read back did not come up")
		}
		s.b.eng.Tr = folder
		finish(t, s, counts, void)
	})
	t.Run("key", func(t *testing.T) {
		s, counts, void := lostBoth(t)
		putBack := s.dropKey(s.b, 1)
		if rep := s.b.sync(); !slices.Contains(rep.Incomplete, core) {
			t.Errorf("incomplete %v", rep.Incomplete)
		}
		check(t, s.b)
		putBack()
		finish(t, s, counts, void)
	})
}

// A void segment, settled and sent again, counts after the next change of
// branch, and the one with the copy is void: the history lacks both until the
// first is read back. If the device leaves that branch before, for one on which
// both are void, neither counts as settled.
func TestSettledLoweredWhenVoidSegmentCounts(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	start := s.b.club.Head().ACL.Version
	// c knows nothing of what follows and decides at the end.
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	member := s.b.member(2, "Sent", "Twice").ID
	syncAll(s.b, s.d)
	first := slices.Clone(s.b.club.Chain()[start:])
	s.choose(first, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.c.dev.ID, nil) })
	second := slices.Clone(s.a.club.Chain()[start:])
	syncAll(s.b, s.a, s.b)
	if got := s.a.voids(s.b, core); got != "1-1 wrong_epoch" || !s.a.has(member) || !s.b.settled() {
		t.Fatalf("void %q, member %v, settled %v", got, s.a.has(member), s.b.settled())
	}

	// Back on the first branch, the sync ends before segment 1 is read back.
	s.outvote(s.d, second)
	s.b.exec(`CREATE TRIGGER broken BEFORE UPDATE OF snapshot_owed ON sync_streams BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	s.b.refresh()
	if _, err := s.b.eng.Sync(ctx); err == nil {
		t.Fatal("sync succeeded")
	}
	s.b.exec(`DROP TRIGGER broken`)
	if !s.b.settled() || s.b.holdsOwn(1) || s.b.holdsOwn(2) || s.b.unsent() != 0 {
		t.Fatalf("settled %v, segments %v %v, %d unsent", s.b.settled(), s.b.holdsOwn(1), s.b.holdsOwn(2), s.b.unsent())
	}

	all := slices.Clone(s.d.club.Chain()[start:])
	for _, v := range second {
		if !slices.ContainsFunc(all, func(w *acl.Version) bool { return w.Hash() == v.Hash() }) {
			all = append(all, v)
		}
	}
	s.selects(s.c, all)
	syncAll(s.b, s.c, s.b)
	if got := s.c.voids(s.b, core); got != "1-2 wrong_epoch" {
		t.Errorf("void %q", got)
	}
	if !s.c.has(member) || !s.b.has(member) || !s.b.settled() {
		t.Errorf("member on c %v, on b %v, settled %v", s.c.has(member), s.b.has(member), s.b.settled())
	}
	converged(t, nil, s.b, s.c)
}
