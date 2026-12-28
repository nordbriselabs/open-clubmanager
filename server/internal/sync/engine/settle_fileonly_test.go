package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The tests of this file cover final erasures in void own segments that this
// device knows only from the file, as its history lacks them. They are never
// sent again by themselves, also not by an admin (takeBack).

// sentTwice returns the own changes n's history holds or would send twice.
func (n *node) sentTwice() string {
	n.t.Helper()
	return n.rows(`SELECT hlc FROM (SELECT hlc FROM sync_history WHERE device_id = ? UNION ALL SELECT hlc FROM sync_outbox) GROUP BY hlc HAVING COUNT(*) > 1`, n.dev.ID)
}

// interrupted lets n sync up to the first segment it would read back.
func (n *node) interrupted() {
	n.t.Helper()
	n.exec(`CREATE TRIGGER broken BEFORE UPDATE OF snapshot_owed ON sync_streams BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	n.refresh()
	if _, err := n.eng.Sync(ctx); err == nil {
		n.t.Fatal("sync succeeded")
	}
	n.exec(`DROP TRIGGER broken`)
}

// settledWithout lets n sync and leaves its database as if the stream had been settled,
// but the segment seq, which counts, not read back. If it holds a final erasure, only a
// database settled before issue #789 can be like that: now both happen at once.
func (n *node) settledWithout(seq int) {
	n.t.Helper()
	n.sync()
	if !n.settled() || !n.holdsOwn(seq) {
		n.t.Fatalf("settled %v, segment %d read back %v", n.settled(), seq, n.holdsOwn(seq))
	}
	n.exec(`DELETE FROM sync_history WHERE device_id = ? AND scope = ? AND seq = ?`, n.dev.ID, core, seq)
	n.exec(`UPDATE sync_streams SET settled_seq = ? WHERE device_id = ? AND scope = ?`, seq-1, n.dev.ID, core)
}

// d settled its stream after a restore and only noted the erasure, as it was no
// admin. The segment before it, which counts, was not read back: somebody holds
// its file back, or the sync ended before. So the void one is read once more
// after the next change of branch, in which d is an admin again. The erasure
// still needs a new confirmation.
func TestNotedPurgeNotSentWhileReadBackIsOpen(t *testing.T) {
	for name, settle := range map[string]func(s *branchClub) (after func()){
		"file held back": func(s *branchClub) func() {
			folder := s.d.eng.Tr
			first := layout.SegmentPath(s.d.dev.ID, core, 1)
			for reads := 0; !s.d.settled(); reads++ {
				if reads > 50 {
					s.t.Fatal("never settled")
				}
				s.d.eng.Tr = &fadingFile{folder, first, reads}
				s.d.sync()
			}
			s.d.eng.Tr = folder
			return s.remove(first)
		},
		"interrupted": func(s *branchClub) func() {
			s.d.interrupted()
			return func() {}
		},
	} {
		t.Run(name, func(t *testing.T) {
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
			other := s.d.member(3, "Other", "Change").ID
			s.d.erase(erased, "Musterfrau")
			s.d.sync()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.lowerRole(s.d, acl.RoleSecretary), nil })
			s.d.mustRestore(backup)
			after := settle(s)
			if !s.d.settled() || s.d.holdsOwn(1) || s.d.settledSeq() != 0 {
				t.Fatalf("settled %v up to %d, segment 1 read back %v", s.d.settled(), s.d.settledSeq(), s.d.holdsOwn(1))
			}

			s.b.refresh()
			if v, err = s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard); err != nil {
				t.Fatal(err)
			}
			s.d.refresh()
			s.choose([]*acl.Version{v}, func() (*acl.Version, error) { return s.a.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard) })
			after()
			syncAll(s.d, s.a, s.b, s.d)
			if !s.d.settled() || s.d.purgeOps() != 0 || s.d.unsent() != 0 || len(s.d.missing()) != 0 {
				t.Errorf("settled %v, %d erasures sent without a new confirmation, %d unsent, missing %v", s.d.settled(), s.d.purgeOps(), s.d.unsent(), s.d.missing())
			}
			for _, n := range []*node{s.a, s.b, s.d} {
				if n.named("Musterfrau") != 1 || !n.has(other) {
					t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(other))
				}
			}
			if twice := s.d.sentTwice(); twice != "" {
				t.Errorf("sent twice: %s", twice)
			}
			s.d.wantUndone(undoneMember(erased, true))
			converged(t, nil, s.a, s.b, s.d)
		})
	}
}

// b has erased a member and is an admin all the time. The history lost both
// copies of the erasure, but the local data still has it applied: the sync ended
// after settling, when the first copy counted, and in the branch selected last
// both are void. The erasure is undone here too, or b would go on without the
// values everybody else has.
func TestFileOnlyPurgeUndoneHere(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleBoard)
	erased := s.b.former(2, "Musterfrau")
	syncAll(s.b, s.a, s.c, s.d)
	start := s.b.club.Head().ACL.Version
	// c knows nothing of what follows and decides at the end.
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	member := s.b.member(3, "Sent", "Twice").ID
	s.b.erase(erased, "Musterfrau")
	syncAll(s.b, s.d)
	first := slices.Clone(s.b.club.Chain()[start:])
	s.choose(first, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.c.dev.ID, nil) })
	second := slices.Clone(s.a.club.Chain()[start:])
	syncAll(s.b, s.a, s.b)
	if got := s.a.voids(s.b, core); got != "2-2 wrong_epoch" || s.a.named("Musterfrau") != 0 {
		t.Fatalf("void %q, %d named on a: an admin sends what its history holds", got, s.a.named("Musterfrau"))
	}
	s.outvote(s.d, second)
	s.b.settledWithout(2)
	if !s.b.settled() || s.b.holdsOwn(2) || s.b.holdsOwn(3) || s.b.named("Musterfrau") != 0 {
		t.Fatalf("settled %v, segments %v %v, %d named", s.b.settled(), s.b.holdsOwn(2), s.b.holdsOwn(3), s.b.named("Musterfrau"))
	}

	all := slices.Clone(s.d.club.Chain()[start:])
	for _, v := range second {
		if !slices.ContainsFunc(all, func(w *acl.Version) bool { return w.Hash() == v.Hash() }) {
			all = append(all, v)
		}
	}
	s.selects(s.c, all)
	syncAll(s.b, s.c, s.b)
	if got := s.c.voids(s.b, core); got != "2-3 wrong_epoch" {
		t.Errorf("void %q", got)
	}
	for _, n := range []*node{s.b, s.c} {
		if n.named("Musterfrau") != 1 || !n.has(member) {
			t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(member))
		}
	}
	if !s.b.settled() || s.b.purgeOps() != 0 {
		t.Errorf("settled %v, %d erasures", s.b.settled(), s.b.purgeOps())
	}
	s.b.wantUndone(undoneMember(erased, true))
	converged(t, nil, s.b, s.c)
}

// As before, but the row of the erasure is missing on b: c created the member,
// and the revocation of c in the first two branches leaves out the segment that
// holds it. So the erasure waits for the row. It must not wait any longer once
// both copies are void, or b alone would erase the member when it arrives.
func TestFileOnlyPurgeWaitingHere(t *testing.T) {
	openPurgeGate(t)
	s := newBranchClub(t, acl.RoleBoard)
	const waiting = `SELECT COUNT(*) FROM sync_pending WHERE json_extract(op, '$.purge') IS NOT NULL`
	const noted = `SELECT COUNT(*) FROM sync_undone_purges WHERE own = 1`
	start := s.b.club.Head().ACL.Version
	erased := s.c.former(2, "Musterfrau")
	syncAll(s.c, s.b)
	s.b.erase(erased, "Musterfrau")
	// Neither d nor a has seen the member. c does not see that it is revoked.
	if _, err := s.d.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	member := s.b.member(3, "Sent", "Twice").ID
	syncAll(s.b, s.d)
	if s.b.has(erased) || s.b.count(waiting) != 1 || !s.b.holdsOwn(1) || s.b.holdsOwn(2) {
		t.Fatalf("member %v, %d erasures wait, segments %v %v", s.b.has(erased), s.b.count(waiting), s.b.holdsOwn(1), s.b.holdsOwn(2))
	}
	first := slices.Clone(s.b.club.Chain()[start:])
	s.choose(first, func() (*acl.Version, error) { return s.a.club.Revoke(ctx, s.c.dev.ID, nil) })
	second := slices.Clone(s.a.club.Chain()[start:])
	syncAll(s.b, s.a, s.b)
	if got := s.a.voids(s.b, core); got != "1-1 wrong_epoch" || !s.b.holdsOwn(2) {
		t.Fatalf("void %q, sent again %v", got, s.b.holdsOwn(2))
	}
	s.outvote(s.d, second)
	s.b.settledWithout(1)
	if !s.b.settled() || s.b.holdsOwn(1) || s.b.holdsOwn(2) || s.b.has(erased) || s.b.count(waiting) == 0 {
		t.Fatalf("settled %v, segments %v %v, member %v, %d erasures wait",
			s.b.settled(), s.b.holdsOwn(1), s.b.holdsOwn(2), s.b.has(erased), s.b.count(waiting))
	}

	// In the branch selected last c is not revoked. Its file is late.
	all := slices.Clone(s.d.club.Chain()[start:])
	for _, v := range second {
		if !slices.ContainsFunc(all, func(w *acl.Version) bool { return w.Hash() == v.Hash() }) {
			all = append(all, v)
		}
	}
	s.selects(s.c, all)
	arrive := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
	s.b.sync()
	if !s.b.settled() || s.b.has(erased) {
		t.Fatalf("settled %v, member %v", s.b.settled(), s.b.has(erased))
	}
	if s.b.count(waiting) != 0 || s.b.count(noted) != 1 || s.b.purgeOps() != 0 {
		t.Errorf("%d erasures wait, %d noted, %d sent or to send", s.b.count(waiting), s.b.count(noted), s.b.purgeOps())
	}

	arrive()
	syncAll(s.b, s.c, s.b)
	if got := s.c.voids(s.b, core); got != "1-2 wrong_epoch" {
		t.Errorf("void %q", got)
	}
	for _, n := range []*node{s.b, s.c} {
		if n.named("Musterfrau") != 1 || !n.has(member) {
			t.Errorf("%s: %d named, other member %v", n.name, n.named("Musterfrau"), n.has(member))
		}
	}
	if s.b.purgeOps() != 0 {
		t.Errorf("%d erasures", s.b.purgeOps())
	}
	s.b.wantUndone(undoneMember(erased, true))
	converged(t, nil, s.b, s.c)
}
