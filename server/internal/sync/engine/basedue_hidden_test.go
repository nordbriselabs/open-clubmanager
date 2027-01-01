package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The check of an old base also looks for effects that do not count: a covered
// segment that cannot be read may be void, and one known to be void may have left
// something in the base (§8.3, "Bases from before the rule").

// wantRefused checks that a admits no device and writes no snapshot of its state.
func (s *dueClub) wantRefused() {
	s.t.Helper()
	before := s.a.snapshotsBy(core, s.a.dev.ID)
	if e, err := s.approve(s.a); err == nil {
		e.sync()
		s.t.Errorf("approved, and the new device has the member: %v", e.has(s.member))
	} else if !errors.Is(err, ErrSnapshotUnchecked) && !errors.Is(err, ErrScopeNotStarted) {
		s.t.Errorf("approval: %v", err)
	}
	s.a.eng.SnapshotSegments = 1
	s.a.sync()
	s.a.eng.SnapshotSegments = 0
	if got := s.a.snapshotsBy(core, s.a.dev.ID); !slices.Equal(got, before) {
		s.t.Errorf("snapshots %v, want %v: nothing proves the state", got, before)
	}
}

// wantPassed checks that the base of a passes, and that a admits a device then.
func (s *dueClub) wantPassed() *node {
	s.t.Helper()
	if rep := s.a.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.base {
		s.t.Fatalf("rebuilt %v, incomplete %v, %d due, base %s", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase())
	}
	return s.admits()
}

// wantRecovered checks that a sync of a rebuilds the scope without the member, and
// that a admits a device then.
func (s *dueClub) wantRecovered() {
	s.t.Helper()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete)+len(s.a.pending()) != 0 || s.a.basesDue() != 0 || s.a.has(s.member) {
		s.t.Fatalf("rebuilt %v, incomplete %v, pending %+v, %d due, member %v", rep.Rebuilt, rep.Incomplete, s.a.pending(), s.a.basesDue(), s.a.has(s.member))
	}
	if e := s.admits(); e.has(s.member) {
		s.t.Error("the new device has the member")
	}
}

// admits lets a admit a new device, which has to start completely.
func (s *dueClub) admits() *node {
	s.t.Helper()
	e, err := s.approve(s.a)
	if err != nil {
		s.t.Fatal(err)
	}
	if rep := e.sync(); len(rep.Incomplete) != 0 {
		s.t.Errorf("new device: incomplete %v", rep.Incomplete)
	}
	return e
}

// goesOn lets the stream of c go on behind the void segment, whose file is missing,
// with one that counts, and a receive it. It returns the member of that one.
func (s *dueClub) goesOn() string {
	s.t.Helper()
	if _, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
		s.t.Fatal(err)
	}
	s.c.sync()
	counts := s.c.member(7, "After", "Base").ID
	s.c.sync()
	s.a.sync()
	if _, seq := s.a.stream(s.c.dev.ID, core); seq != 2 || !s.a.has(counts) {
		s.t.Fatalf("a holds c's stream at %d, member %v", seq, s.a.has(counts))
	}
	return counts
}

// startLater lets a start from a snapshot of its present state, which covers the
// void segment below one that counts, as an app version without the rules wrote it. It
// is due, and its file is there.
func (s *dueClub) startLater() {
	s.t.Helper()
	s.base, _ = s.a.sealSnapshot(core, "000000000003-0000", nil, s.positions())
	s.a.rebuildFrom(s.base)
	s.a.update()
	s.a.refresh()
	if !s.a.has(s.member) || s.a.coreBase() != s.base || s.a.basesDue() == 0 {
		s.t.Fatalf("member %v, base %s, %d due", s.a.has(s.member), s.a.coreBase(), s.a.basesDue())
	}
}

// Nothing in the folder shows the void segment any more, only the base is there. It
// neither passes nor replaces itself. The segment alone shows that the base is wrong,
// and with the first snapshot the scope recovers.
func TestBaseCheckHiddenVoid(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	putFirst := s.remove(s.a.initialSnapshot(core))
	s.putBase()
	own := s.a.member(20, "Own", "Change").ID
	for range 2 {
		s.wantDue()
		s.wantRefused()
		s.a.reopen()
	}
	s.putSegment()
	s.a.eng.SnapshotSegments = 1
	if n := s.a.written(2); n != 0 || s.a.basesDue() == 0 || s.a.coreBase() != s.base || len(s.a.pending()) == 0 {
		t.Errorf("%d snapshots written, %d due, base %s, pending %+v", n, s.a.basesDue(), s.a.coreBase(), s.a.pending())
	}
	// The only snapshot left is invalid now, so an approval names none.
	e, err := s.approve(s.a)
	if err != nil {
		t.Fatal(err)
	}
	if rep := e.sync(); e.has(s.member) || !slices.Contains(rep.Incomplete, core) {
		t.Errorf("new device: member %v, incomplete %v", e.has(s.member), rep.Incomplete)
	}
	putFirst()
	s.wantRecovered()
	if !s.a.has(own) {
		t.Error("the own change was lost")
	}
}

// The void segment lies below one that counts. Also once its file is back, the base
// stays due as long as no replay is possible. The record of the void segment alone
// would stop snapshots and approvals too, but the scope would not be rebuilt when the
// first snapshot is back.
func TestBaseCheckKnownVoidNoReplay(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	first := s.a.initialSnapshot(core)
	counts := s.goesOn()
	s.startLater()
	putFirst := s.remove(first)
	s.wantDue()
	s.wantRefused()
	s.putSegment()
	for range 2 {
		s.wantDue()
		s.wantRefused()
		s.a.reopen()
	}
	if s.a.voids(s.c, core) == "" {
		t.Error("the void segment is not recorded")
	}
	s.b.sync()
	putFirst()
	s.b.sync()
	s.remove(first)
	arrives(t, s.b, s.a)
	s.wantDue()
	putFirst()
	s.wantRecovered()
	if !s.a.has(counts) {
		t.Error("the member that counts was lost")
	}
}

// A base that covers a void segment but holds nothing of it passes by the replay.
func TestBaseCheckKnownVoidProven(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.goesOn()
	s.putSegment()
	if s.a.sync(); s.a.has(s.member) || s.a.basesDue() != 0 {
		t.Fatalf("member %v, %d due", s.a.has(s.member), s.a.basesDue())
	}
	var raw []byte
	s.base, raw = s.a.sealSnapshot(core, "000000000003-0000", nil, s.positions())
	s.a.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted', assumed = NULL WHERE scope = ?`, s.base, wire.Hash(raw), core)
	s.a.update()
	s.wantPassed()
}

// The device knows only the first version of the lost branch, and the author of the
// void segment got the right to write in the second one.
func TestBaseCheckHiddenVoidUnknownLostVersion(t *testing.T) {
	t.Parallel()
	s := newUnknownRightClub(t)
	s.remove(s.a.initialSnapshot(core))
	s.putBase()
	for range 2 {
		s.wantDue()
		s.wantRefused()
	}
}

// A missing segment of a device with the same rights on both branches is no
// suspicion, for good and also without the first snapshot.
func TestBaseCheckMissingFileOfTrustedDevice(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, true)
	s.remove(s.a.initialSnapshot(core))
	s.putBase()
	if e := s.wantPassed(); !e.has(s.member) {
		t.Error("the new device lacks the member")
	}
}

// It is one if the device had found that segment to be invalid while its file was
// there.
func TestBaseCheckRecordedInvalid(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, true)
	s.remove(s.a.initialSnapshot(core))
	s.putBase()
	s.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 1 FROM sync_scopes WHERE scope = ?`, s.b.dev.ID, core)
	for range 2 {
		s.wantDue()
	}
}

// That find is recorded for the base alone, but holds for every snapshot that covers
// the segment. So another one does not replace the base either, whether the file of
// the base is there or not. Once the segment can be read, it decides.
func TestBaseDueRecordedInvalidForAnother(t *testing.T) {
	t.Parallel()
	for _, there := range []struct{ base, first bool }{{false, false}, {true, false}, {false, true}, {true, true}} {
		t.Run(fmt.Sprintf("files there %+v", there), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, false, true)
			if !there.first {
				s.remove(s.a.initialSnapshot(core))
			}
			if there.base {
				s.putBase()
			}
			s.putSecond()
			s.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 1 FROM sync_scopes WHERE scope = ?`, s.b.dev.ID, core)
			for range 2 {
				s.wantDue()
				if !there.first {
					s.wantRefused()
				} else if e, err := s.approve(s.a); err != nil {
					t.Error(err)
				} else if rep := e.sync(); e.has(s.member) || !slices.Contains(rep.Incomplete, core) {
					// It starts from the first snapshot, and waits for the missing file.
					t.Errorf("new device: member %v, incomplete %v", e.has(s.member), rep.Incomplete)
				}
				s.a.reopen()
			}
			// It is valid after all, as if found on another branch.
			s.putSegment()
			if rep := s.a.sync(); len(rep.Incomplete)+len(s.a.pending()) != 0 || s.a.basesDue() != 0 || !s.a.has(s.member) {
				t.Fatalf("incomplete %v, pending %+v, %d due, member %v", rep.Incomplete, s.a.pending(), s.a.basesDue(), s.a.has(s.member))
			}
			if e := s.admits(); !e.has(s.member) {
				t.Error("the new device lacks the member")
			}
		})
	}
}

// A record of a segment behind what the other snapshot covers says nothing about it.
func TestBaseDueRecordedInvalidBeyondAnother(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, true)
	s.putSecond()
	s.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 2 FROM sync_scopes WHERE scope = ?`, s.b.dev.ID, core)
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.second {
		t.Errorf("rebuilt %v, incomplete %v, %d due, base %s", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase())
	}
}

// A missing segment of the own stream is no suspicion once that was settled: the
// device knows its void segments then.
func TestBaseCheckMissingOwnSegment(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.putBase()
	raw, err := s.mem.Get(ctx, s.base)
	if err != nil {
		t.Fatal(err)
	}
	f, err := segment.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		t.Fatal(err)
	}
	s.c.refresh()
	defer s.c.eng.withKeys()()
	chain := s.c.club.Chain()
	lost, err := s.c.eng.lostBranches(ctx, chain)
	if err != nil || !lost.left {
		t.Fatalf("%+v, %v", lost, err)
	}
	cv, err := s.c.eng.coveredVoids(ctx, chain, h, true)
	if err != nil || len(cv.lowest) != 0 || !slices.Contains(cv.unread, s.c.dev.ID) {
		t.Fatalf("%+v, %v", cv, err)
	}
	for _, settled := range []bool{false, true} {
		s.c.exec(`UPDATE sync_streams SET own_checked = ? WHERE device_id = ? AND scope = ?`, settled, s.c.dev.ID, core)
		if got, err := s.c.eng.suspectBase(ctx, chain, lost, h, wire.Hash(raw), cv); err != nil || got == settled {
			t.Errorf("settled %v: suspect %v, %v", settled, got, err)
		}
	}
	// A device not known to have left a branch has nothing to settle first.
	s.c.exec(`UPDATE sync_streams SET own_checked = 0 WHERE device_id = ? AND scope = ?`, s.c.dev.ID, core)
	lost.left = false
	if got, err := s.c.eng.suspectBase(ctx, chain, lost, h, wire.Hash(raw), cv); err != nil || got {
		t.Errorf("never left: suspect %v, %v", got, err)
	}
}

// While the file of a segment that may be void is missing, the scope goes on
// receiving and sending, and nothing is discarded. A snapshot of a device that is not
// affected does not help, as it does not reach the segment. The file does.
func TestBaseCheckHiddenVoidGoesOn(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.putBase()
	own := s.a.member(20, "Own", "Change").ID
	for range 2 {
		s.wantDue()
		s.a.reopen()
	}
	s.d.sync()
	if !s.d.has(own) || !s.a.has(s.member) {
		t.Errorf("own change arrived %v, member kept %v", s.d.has(own), s.a.has(s.member))
	}
	arrives(t, s.d, s.a)
	e, err := s.approve(s.d)
	if err != nil {
		t.Fatal(err)
	}
	if rep := e.sync(); len(rep.Incomplete) != 0 || e.has(s.member) || !e.has(own) {
		t.Errorf("new device: incomplete %v, member %v, a's change %v", rep.Incomplete, e.has(s.member), e.has(own))
	}
	s.wantDue()
	s.putSegment()
	s.wantRecovered()
	if !s.a.has(own) {
		t.Error("the own change was lost")
	}
}

// A revocation with a cutoff below what a has read rebuilds the scope. Without another
// base that is the one due, and it stays so, whether the void segment it covers cannot
// be read or is known.
func TestBaseDueKeptByRevocation(t *testing.T) {
	t.Parallel()
	for _, known := range []bool{false, true} {
		t.Run(fmt.Sprintf("void segment known %v", known), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, true, false)
			first := s.a.initialSnapshot(core)
			if known {
				s.goesOn()
			}
			s.putSegment()
			s.b.sync() // both files are there
			s.d.sync()
			if known {
				s.startLater()
			} else {
				s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
				s.putBase()
			}
			putFirst := s.remove(first)
			s.wantDue()
			beyond := s.d.member(30, "Beyond", "Cutoff").ID
			s.d.sync()
			if s.wantDue(); !s.a.has(beyond) {
				t.Fatal("d's member did not arrive")
			}
			s.b.refresh()
			s.b.revokeAt(s.d, s.b.cutoffsAt(s.d))
			rep := s.a.sync()
			if !slices.Contains(rep.Rebuilt, core) || !slices.Contains(rep.Incomplete, core) || s.a.has(beyond) || !s.a.has(s.member) ||
				s.a.coreBase() != s.base || s.a.basesDue() != 1 {
				t.Fatalf("rebuilt %v, incomplete %v, members %v %v, base %s, %d due", rep.Rebuilt, rep.Incomplete, s.a.has(beyond), s.a.has(s.member), s.a.coreBase(), s.a.basesDue())
			}
			s.wantDue()
			putFirst()
			s.putSegment()
			s.wantRecovered()
		})
	}
}
