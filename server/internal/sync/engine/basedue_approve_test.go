package engine

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// While the base of a scope is due to be checked, the device does not vouch for
// its state of the scope: an approval writes no snapshot of it (ADR 0010, section
// 4, §15.1 "Own snapshots").

// hiddenVoid returns a club in which a started from a snapshot of the lost branch
// that holds the member bad of a void segment. Its file, that of the segment and
// the first snapshot are gone before a learned of the segment, so that nothing
// shows the effect. The newest snapshot cannot be checked, so that an approval by a
// needs one of its own.
func hiddenVoid(t *testing.T) (s *branchClub, bad string, putBack func()) {
	t.Helper()
	s = newBranchClub(t, acl.RoleCoach)
	// Without a new epoch, which alone would make the snapshots invalid. Not to an admin,
	// which could have written snapshots (mayHoldForged, lostadmin_test.go).
	v := s.b.oldRaise(s.c, acl.RoleSecretary)
	s.follow(s.b, s.c)
	bad = s.c.member(2, "Not", "Allowed").ID
	s.follow(s.c, s.b)
	base := s.b.writeSnapshotHLC(core, "000000000001-0000", nil, s.b.frontiers(core)).path
	s.b.member(3, "Not", "Arrived")
	s.b.sync()
	newest := s.remove(s.b.writeSnapshot(core, 0, nil).path) // or a would write its own at once
	s.choose([]*acl.Version{v}, s.unchanged)
	void := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
	s.remove(layout.SegmentPath(s.b.dev.ID, core, 1))
	s.a.sync()
	s.a.rebuildFrom(base)
	s.remove(base)
	newest()
	first := s.remove(s.a.initialSnapshot(core))
	s.a.update()
	if rep := s.a.sync(); !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 {
		t.Fatalf("incomplete %v, rebuilt %v", rep.Incomplete, rep.Rebuilt)
	}
	if !s.a.has(bad) || s.a.voids(s.c, core) != "" || s.a.coreBase() != base || s.a.basesDue() != 1 {
		t.Fatalf("member %v, void segments %q, base %s, %d due", s.a.has(bad), s.a.voids(s.c, core), s.a.coreBase(), s.a.basesDue())
	}
	return s, bad, func() { void(); first() }
}

// An approval fails before anything is written instead of handing on a state that
// could not be checked, and succeeds once the scope was rebuilt.
func TestApproveBaseDue(t *testing.T) {
	t.Parallel()
	s, bad, putBack := hiddenVoid(t)
	e := newNode(t, "e", s.mem)
	safety := s.a.request(e, acl.RoleBoard)
	version := s.a.club.Head().ACL.Version
	if ap, err := s.a.eng.Approve(ctx, e.dev.ID, safety); err == nil {
		s.a.finish(e)
		e.sync()
		t.Fatalf("approved, and the new device has c's member: %v", e.has(bad))
	} else if ap != nil || !errors.Is(err, ErrSnapshotUnchecked) {
		t.Errorf("approval %+v, %v", ap, err)
	}
	if s.a.refresh(); s.a.club.Head().ACL.Version != version {
		t.Error("the refused approval wrote an ACL version")
	}
	if got := s.a.snapshotsBy(core, s.a.dev.ID); len(got) != 0 {
		t.Errorf("snapshots written: %v", got)
	}
	if n := s.a.count(`SELECT (SELECT COUNT(*) FROM sync_own_snapshots) + (SELECT COUNT(*) FROM sync_uploads)`); n != 0 {
		t.Errorf("%d records and files left", n)
	}

	putBack()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || s.a.basesDue() != 0 || s.a.has(bad) {
		t.Fatalf("rebuilt %v, %d due, member %v", rep.Rebuilt, s.a.basesDue(), s.a.has(bad))
	}
	if _, err := s.a.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	s.a.finish(e)
	e.sync()
	if e.has(bad) || e.count(`SELECT COUNT(*) FROM members`) != 1 {
		t.Errorf("the new device has c's member: %v", e.has(bad))
	}
}

// Only the mark keeps the state from being settled and the snapshot from being
// written, however the base was accepted.
func TestBaseDueNotSettled(t *testing.T) {
	t.Parallel()
	for _, accepted := range []string{"", baseAccepted} {
		t.Run("accepted "+accepted, func(t *testing.T) {
			t.Parallel()
			s, _, _ := hiddenVoid(t)
			s.a.exec(`UPDATE sync_scopes SET accepted = NULLIF(?1, ''), assumed = CASE WHEN ?1 != '' THEN assumed END WHERE scope = ?2`, accepted, core)
			chain := s.a.club.Chain()
			defer s.a.eng.withKeys()()
			for _, due := range []bool{true, false} {
				s.a.exec(`UPDATE sync_scopes SET base_due = ? WHERE scope = ?`, due, core)
				if b, err := s.a.eng.settledState(ctx, chain, core); err != nil || (b == nil) != due {
					t.Errorf("due %v: settled state %+v, %v", due, b, err)
				}
				before := len(s.a.snapshotsBy(core, s.a.dev.ID))
				wrote, err := s.a.eng.writeToPin(ctx, chain, core, "", false)
				if n := len(s.a.snapshotsBy(core, s.a.dev.ID)) - before; err != nil || wrote == due || (n == 0) != due {
					t.Errorf("due %v: wrote %v (%d files), %v", due, wrote, n, err)
				}
			}
		})
	}
}

// Once the base passed the check, the device approves again.
func TestApproveBasePassed(t *testing.T) {
	t.Parallel()
	s, _, members := omitted(t)
	syncAll(s.a, s.d, s.b)
	good := s.a.writeSnapshot(core, 0, nil).path
	raw, err := s.mem.Get(ctx, good)
	if err != nil {
		t.Fatal(err)
	}
	covered, err := json.Marshal(assumedOf(s.a.frontiers(core)))
	if err != nil {
		t.Fatal(err)
	}
	s.d.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted', assumed = ? WHERE scope = ?`, good, wire.Hash(raw), string(covered), core)
	putBack := s.remove(s.a.snapshotsBy(core, s.a.dev.ID)[0])
	s.d.update()
	s.d.sync()
	e := newNode(t, "e", s.mem)
	safety := s.d.request(e, acl.RoleBoard)
	if ap, err := s.d.eng.Approve(ctx, e.dev.ID, safety); ap != nil || !errors.Is(err, ErrSnapshotUnchecked) || s.d.basesDue() != 1 {
		t.Fatalf("approval %+v, %v, %d due", ap, err, s.d.basesDue())
	}
	putBack()
	if rep := s.d.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 || s.d.basesDue() != 0 {
		t.Fatalf("rebuilt %v, incomplete %v, %d due", rep.Rebuilt, rep.Incomplete, s.d.basesDue())
	}
	if _, err := s.d.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	s.d.finish(e)
	if rep := e.sync(); len(rep.Incomplete) != 0 || !e.has(members[0]) || !e.has(members[1]) {
		t.Errorf("incomplete %v, members %v %v", rep.Incomplete, e.has(members[0]), e.has(members[1]))
	}
}
