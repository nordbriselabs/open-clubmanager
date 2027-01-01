package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A rebuild fails at the first scope without a base. What is known of the scopes behind
// it must not get lost by that: whoever can remove files from the folder could otherwise
// take a security warning back.

// removeSnapshots takes all snapshots of scope away and returns what puts them back.
func (s *branchClub) removeSnapshots(scope db.Scope) (putBack func()) {
	s.t.Helper()
	files, err := s.a.eng.snapshotFiles(ctx, scope)
	if err != nil || len(files) == 0 {
		s.t.Fatalf("snapshots of %s: %v, %v", scope, files, err)
	}
	var back []func()
	for _, f := range files {
		back = append(back, s.remove(f.path))
	}
	return func() {
		for _, fn := range back {
			fn()
		}
	}
}

// forkAt seals an old snapshot of finance that names segment seq of device with the hash
// of another one. The file of that segment has to be gone, or it would show that the
// snapshot is not valid. putSegment puts it back.
func (s *branchClub) forkAt(aclVersion uint64, device string, seq int) (path string, putSegment func()) {
	s.t.Helper()
	path, _ = s.a.sealSnapshotFor(db.ScopeFinance, aclVersion, "000000000000-0001", nil,
		map[string]segment.Frontier{device: {Seq: uint64(seq), Hash: ptrTo(wire.Hash([]byte("other")))}})
	return path, s.remove(layout.SegmentPath(device, db.ScopeFinance, uint64(seq)))
}

// startsOf returns the entries of rep for scope.
func startsOf(rep *Report, scope db.Scope) []ScopeStart {
	return slices.DeleteFunc(slices.Clone(rep.Starts), func(st ScopeStart) bool { return st.Scope != scope })
}

// laterForkClub returns a club in which a has to rebuild all scopes, as b was revoked at
// a cutoff a is beyond. A fork of finance is there, and failing has no snapshot, so that
// the rebuild fails.
func laterForkClub(t *testing.T, failing db.Scope) (s *branchClub, fork string, putFailing func()) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	s.d.transaction("Seen")
	syncAll(s.d, s.a, s.b)
	// The base behind the fork, unless finance is to have none.
	s.a.writeSnapshotAt(db.ScopeFinance, 0, nil, s.a.frontiers(db.ScopeFinance))
	putSnapshots := s.removeSnapshots(failing)
	_, seq := s.a.stream(s.d.dev.ID, db.ScopeFinance)
	fork, putSegment := s.forkAt(s.a.club.Head().ACL.Version, s.d.dev.ID, seq)
	putFailing = func() { putSnapshots(); putSegment() }
	cutoffs := s.a.cutoffsAt(s.b)
	s.b.member(3, "Beyond", "Cutoff")
	syncAll(s.b, s.a)
	s.a.revokeAt(s.b, cutoffs)
	return s, fork, putFailing
}

// The warning of a fork in finance stays when members.core, which comes first, loses its
// base, also while the file of the fork cannot be read. It goes once the fork is gone,
// although members.core is still without a base.
func TestPendingWarningOfLaterScope(t *testing.T) {
	t.Parallel()
	for name, failing := range map[string]db.Scope{"no base behind the fork": db.ScopeFinance, "base behind the fork": db.ScopeInventory} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s, fork, putFailing := laterForkClub(t, failing)
			// try syncs twice and checks what is stored for all scopes, and whether the
			// fork is reported.
			try := func(when, reason string, warning, reported bool) {
				t.Helper()
				for range 2 {
					rep := s.a.sync()
					rows, may := s.a.pending(), readable(s.a.club.Head(), s.a.dev.ID)
					if len(rows) != len(may) || len(rep.Incomplete) != len(may) || len(rep.Rebuilt) != 0 {
						t.Errorf("%s: pending %+v, incomplete %v, rebuilt %v, want %v", when, rows, rep.Incomplete, rep.Rebuilt, may)
					}
					for sc, r := range rows {
						if r.reason != reason || r.warning != warning {
							t.Errorf("%s: pending %s: %+v, want reason %s, warning %v", when, sc, r, reason, warning)
						}
					}
					st := startsOf(rep, db.ScopeFinance)
					if found := len(st) == 1 && st[0].SecurityWarning && st[0].Replacement == ""; found != reported || (!reported && len(st) != 0) {
						t.Errorf("%s: starts %+v, want the fork %v", when, rep.Starts, reported)
					}
				}
			}
			try("fork found", StartRebuildBehind, true, true)
			putCore := s.removeSnapshots(core)
			try("members.core without a base", StartRebuildBehind, true, true)
			tr := s.a.eng.Tr
			s.a.eng.Tr = &failingGet{Transport: tr, path: fork}
			try("fork not readable", StartRebuildBehind, true, false)
			s.a.eng.Tr = tr
			s.remove(fork)
			try("fork gone", StartNoBase, false, false)

			putCore()
			putFailing()
			if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(s.a.pending()) != 0 || len(rep.Incomplete) != 0 {
				t.Errorf("rebuilt %v, incomplete %v, pending %+v", rep.Rebuilt, rep.Incomplete, s.a.pending())
			}
		})
	}
}

// An error of the database while the later scopes are looked through ends the sync, and
// what is stored stays.
func TestPendingWarningOfLaterScopeStopped(t *testing.T) {
	t.Parallel()
	s, fork, _ := laterForkClub(t, db.ScopeFinance)
	s.a.sync()
	s.removeSnapshots(core)
	s.a.refresh()
	repair := s.a.breakAfter(fork)
	if _, err := s.a.eng.Sync(ctx); err == nil || unreadable(ctx, err) {
		t.Errorf("error of the database: %v", err)
	}
	repair()
	rows := s.a.pending()
	if len(rows) == 0 {
		t.Error("nothing pending")
	}
	for sc, r := range rows {
		if r.reason != StartRebuildBehind || !r.warning {
			t.Errorf("pending %s: %+v, want the warning", sc, r)
		}
	}
}

// While another base is looked for, a fork of finance is met twice if members.core is due
// as well: in the rebuild of all scopes and in that of finance alone. It is one fork and
// reported once. If finance then starts from a base behind it, the entry names that.
func TestReplaceBasesForkReportedOnce(t *testing.T) {
	t.Parallel()
	const finance = db.ScopeFinance
	for name, behind := range map[string]bool{"no base behind the fork": false, "base behind the fork": true} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, false, false)
			s.b.transaction("Seen")
			syncAll(s.b, s.a)
			s.d.sync() // before, or it would write the missing ones
			_, seq := s.a.stream(s.b.dev.ID, finance)
			if seq == 0 {
				t.Fatal("nothing of b in finance")
			}
			s.removeSnapshots(finance)
			s.a.exec(`UPDATE sync_scopes SET base_due = 1, assumed = NULL WHERE scope = ?`, finance)
			lost, err := s.a.eng.lostBranches(ctx, s.a.club.Chain())
			if err != nil || lost.from < 2 {
				t.Fatalf("%+v, %v", lost, err)
			}
			replacement := ""
			if behind {
				s.removeSnapshots(db.ScopeInventory)
				replacement, _ = s.a.sealSnapshotFor(finance, lost.from-1, "000000000000-0002", nil, s.a.frontiers(finance))
			}
			s.forkAt(lost.from-1, s.b.dev.ID, seq)
			s.putSecond()
			rep := s.a.sync()
			if slices.Contains(rep.Rebuilt, core) || slices.Contains(rep.Rebuilt, finance) != behind || !slices.Contains(rep.Incomplete, core) {
				t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
			}
			if st := startsOf(rep, finance); len(st) != 1 || st[0].Reason != StartRebuildBehind || !st[0].SecurityWarning || st[0].Replacement != replacement {
				t.Errorf("starts %+v, want one fork of finance, replacement %q", rep.Starts, replacement)
			}
		})
	}
}
