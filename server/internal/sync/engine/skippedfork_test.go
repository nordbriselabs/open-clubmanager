package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A search for a base that passes over a fork and finds another base behind it warns
// only with the rebuild. If that does not happen after all, because another scope has no
// base or an own segment is not there, the warning is stored and reported all the same.

// forkedClub is a club in which n has to rebuild all its scopes after an erasure stopped
// counting that took the values of its member. A fork of members.core is the oldest
// snapshot, and the honest one behind it can be used.
type forkedClub struct {
	*branchClub
	n            *node
	member, fork string
	// own is the segment of n with the values of the member.
	own string
}

// newForkedClub returns such a club, in which the eraser was revoked, or with branch set
// one in which it could erase only on a branch of the ACL that n left.
func newForkedClub(t *testing.T, branch bool) *forkedClub {
	t.Helper()
	s := &forkedClub{branchClub: newBranchClub(t, acl.RoleCoach)}
	s.n = s.a
	witness := s.d
	if branch {
		s.n, witness = s.d, s.a
	}
	// The segment of witness is gone later: only a snapshot that covers it is a base.
	witness.member(3, "Seen", "Before")
	syncAll(witness, s.a, s.b, s.d)
	streams := s.a.frontiers(core)
	s.a.writeSnapshotAt(core, 0, nil, streams)
	seen := streams[witness.dev.ID].Seq
	streams[witness.dev.ID] = segment.Frontier{Seq: seen, Hash: ptrTo(wire.Hash([]byte("other")))}
	s.fork, _ = s.a.sealSnapshot(core, "000000000000-0001", nil, streams)
	// Not covered by it, so that the search for a base does not need the own segment.
	s.member = s.n.former(2, "Musterfrau")
	syncAll(s.n, s.a, s.b, s.d)
	_, seq := s.n.stream(s.n.dev.ID, core)
	s.own = layout.SegmentPath(s.n.dev.ID, core, uint64(seq))

	if branch {
		v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
		if err != nil {
			t.Fatal(err)
		}
		s.follow(s.b, s.c, s.d)
		s.mem.Put(layout.SegmentPath(s.c.dev.ID, core, 1), s.c.craft(craft{scope: core, seq: 1,
			ops: []op.Op{purgeOp("members", map[string]any{"id": s.member}, hlcAt(time.Now(), 9))}}))
		s.d.sync()
		s.choose([]*acl.Version{v}, s.unchanged)
	} else {
		cutoffs := s.a.cutoffsAt(s.b)
		s.b.erase(s.member, "Musterfrau")
		syncAll(s.b, s.a)
		s.a.revokeAt(s.b, cutoffs)
	}
	if s.n.named("Musterfrau") != 0 {
		t.Fatal("the erasure was not applied")
	}
	s.remove(layout.SegmentPath(witness.dev.ID, core, seen))
	return s
}

// wantWaiting checks that nothing was rebuilt and that every scope of n is pending, with a
// warning or not.
func (s *forkedClub) wantWaiting(when string, warning bool) {
	s.t.Helper()
	rows, may := s.n.pending(), readable(s.n.club.Head(), s.n.dev.ID)
	if len(rows) != len(may) || s.n.named("Musterfrau") != 0 {
		s.t.Errorf("%s: pending %+v, want %v; member %d", when, rows, may, s.n.named("Musterfrau"))
	}
	for sc, r := range rows {
		if r.warning != warning || (warning && r.reason != StartRebuildBehind) {
			s.t.Errorf("%s: pending %s: %+v, want warning %v", when, sc, r, warning)
		}
	}
}

// wantDone checks that a sync of n makes up for the rebuild and lifts the state.
func (s *forkedClub) wantDone() {
	s.t.Helper()
	rep := s.n.sync()
	if !slices.Contains(rep.Rebuilt, core) || len(s.n.pending()) != 0 || s.n.named("Musterfrau") != 1 {
		s.t.Errorf("rebuilt %v, pending %+v, member %d", rep.Rebuilt, s.n.pending(), s.n.named("Musterfrau"))
	}
}

// n needs its own segment for the values the erasure took. Without it the warning is
// stored. It stays while the file cannot be read, also if the fork is gone; if the file is
// not there, or is another one, the next search decides anew.
func TestSkippedForkOwnSegmentGone(t *testing.T) {
	openPurgeGate(t)
	for name, c := range map[string]struct{ branch, missing, other bool }{
		"revoked, not readable":     {},
		"revoked, missing":          {missing: true},
		"revoked, too large":        {other: true},
		"branch left, not readable": {branch: true},
		"branch left, missing":      {branch: true, missing: true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newForkedClub(t, c.branch)
			tr := s.n.eng.Tr
			putBack := func() { s.n.eng.Tr = tr }
			switch {
			case c.missing:
				putBack = s.remove(s.own)
			case c.other:
				s.n.eng.Tr = limitedTransport{Transport: tr, path: s.own, err: transport.ErrTooLarge}
			default:
				s.n.eng.Tr = &failingGet{Transport: tr, path: s.own}
			}
			for range 2 {
				if rep := s.n.sync(); !warned(rep) || len(rep.Rebuilt) != 0 {
					t.Errorf("starts %+v, rebuilt %v", rep.Starts, rep.Rebuilt)
				}
				s.wantWaiting("with the fork", true)
			}
			s.remove(s.fork)
			for range 2 {
				if rep := s.n.sync(); warned(rep) || len(rep.Rebuilt) != 0 {
					t.Errorf("starts %+v, rebuilt %v", rep.Starts, rep.Rebuilt)
				}
				s.wantWaiting("without the fork", !c.missing && !c.other)
			}
			putBack()
			s.wantDone()
		})
	}
}

// An error of the database and the end of the sync are no files that cannot be read: they
// end the sync, and what is stored stays.
func TestSkippedForkOwnSegmentStopped(t *testing.T) {
	openPurgeGate(t)
	s := newForkedClub(t, false)
	tr := s.n.eng.Tr
	s.n.eng.Tr = &failingGet{Transport: tr, path: s.own}
	s.n.sync()
	s.wantWaiting("not readable", true)
	s.remove(s.fork)

	canceled, cancel := context.WithCancel(ctx)
	defer cancel()
	s.n.eng.Tr = &cancelsGet{Transport: tr, path: s.own, cancel: cancel}
	if _, err := s.n.eng.Sync(canceled); !errors.Is(err, context.Canceled) {
		t.Errorf("canceled: %v", err)
	}
	s.wantWaiting("canceled", true)

	s.n.eng.Tr = tr
	s.n.exec(`ALTER TABLE sync_uploads RENAME COLUMN data TO gone`)
	if _, err := s.n.eng.Sync(ctx); err == nil || unreadable(ctx, err) {
		t.Errorf("error of the database: %v", err)
	}
	s.n.exec(`ALTER TABLE sync_uploads RENAME COLUMN gone TO data`)
	s.wantWaiting("error of the database", true)
	s.wantDone()
}

// A base was found behind the fork of members.core, but then the rebuild fails: another
// scope has no base or its file cannot be read, or the transaction is aborted.
func TestSkippedForkOtherScopeFails(t *testing.T) {
	openPurgeGate(t)
	for _, waits := range []bool{false, true} {
		for name, reported := range map[string]bool{"no base": true, "not readable": false, "aborted": false} {
			t.Run(name+map[bool]string{true: ", pending before"}[waits], func(t *testing.T) {
				t.Parallel()
				s := newForkedClub(t, false)
				finance, tr := s.a.initialSnapshot(db.ScopeFinance), s.n.eng.Tr
				putBack := func() { s.n.eng.Tr = tr }
				switch name {
				case "no base":
					putBack = s.remove(finance)
				case "not readable":
					s.n.eng.Tr = &failingGet{Transport: tr, path: finance}
				case "aborted":
					s.n.exec(`CREATE TRIGGER aborted BEFORE DELETE ON members BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
					putBack = func() { s.n.exec(`DROP TRIGGER aborted`) }
				}
				try := func() {
					t.Helper()
					s.n.refresh()
					rep, err := s.n.eng.Sync(ctx)
					if (err == nil) != reported || (reported && (!warned(rep) || len(rep.Rebuilt) != 0)) {
						t.Errorf("%+v, %v", rep, err)
					}
				}
				if waits {
					// Found only later: the scopes wait for the same reason already.
					found := s.remove(s.fork)
					s.n.refresh()
					s.n.eng.Sync(ctx)
					s.wantWaiting("before the fork", false)
					found()
				}
				for range 2 {
					try()
					s.wantWaiting("with the fork", true)
				}
				putBack()
				s.wantDone()
			})
		}
	}
}

// The same while another base is looked for, for one that cannot be checked. Nothing is
// pending then, so the warning is only reported.
func TestReplaceBaseSkippedFork(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"other scope without a base", "only the due base left"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// The base cannot pass with its file if it may cover a void segment.
			onlyDue := name == "only the due base left"
			s := newDueClub(t, onlyDue, false)
			s.wantDue()
			if onlyDue {
				s.putBase()
			} else {
				s.a.transaction("Kept")
				s.a.sync()
				s.d.sync() // before, or it would write the missing one
				s.remove(s.a.initialSnapshot(db.ScopeFinance))
				s.putSecond()
			}
			lost, err := s.a.eng.lostBranches(ctx, s.a.club.Chain())
			if err != nil || lost.from < 2 {
				t.Fatalf("%+v, %v", lost, err)
			}
			streams := map[string]segment.Frontier{s.author.dev.ID: {Seq: 1, Hash: ptrTo(wire.Hash([]byte("other")))}}
			s.a.sealSnapshotFor(core, lost.from-1, "000000000000-0001", nil, streams)
			s.a.refresh()
			rep, err := s.a.eng.Sync(ctx)
			if err != nil || !warned(rep) || slices.Contains(rep.Rebuilt, core) || len(s.a.pending()) != 0 || s.a.basesDue() != 1 || s.a.coreBase() != s.base {
				t.Errorf("%+v, %v, pending %+v, %d due, base %s", rep, err, s.a.pending(), s.a.basesDue(), s.a.coreBase())
			}
		})
	}
}

// After a branch of the ACL was left, a file that cannot be read now keeps the scopes
// pending, unchecked. Once it can be read, nothing of that is left.
func TestBranchLeftReadError(t *testing.T) {
	t.Parallel()
	s, bad := promoted(t)
	// An older copy of the first snapshot, which only the search for a base reads.
	older, _ := s.a.sealSnapshotFor(core, 1, "000000000000-0001", nil, nil)
	tr := s.d.eng.Tr
	s.d.eng.Tr = &failingGet{Transport: tr, path: older}
	for range 2 {
		if err := s.d.syncStopped(); !unreadable(ctx, err) {
			t.Fatalf("%v, want the read error", err)
		}
		n, may := s.d.count(`SELECT COUNT(*) FROM sync_rebuild_pending WHERE acl_branch = 1 AND unchecked = 1`), readable(s.d.club.Head(), s.d.dev.ID)
		if n != len(may) || len(s.d.pending()) != n || !s.d.has(bad) {
			t.Fatalf("pending %+v, %d unchecked, want %v", s.d.pending(), n, may)
		}
	}
	s.d.eng.Tr = tr
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.d.has(bad) || len(s.d.pending()) != 0 {
		t.Errorf("rebuilt %v, incomplete %v, still there %v, pending %+v", rep.Rebuilt, rep.Incomplete, s.d.has(bad), s.d.pending())
	}
	s.d.wantSettled()
}
