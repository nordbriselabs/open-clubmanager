package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// While the base of a scope is due to be checked, the positions taken from it are
// no evidence for another snapshot of the lost branch (ADR 0010, section 4), and the
// device writes no periodic snapshot of it (§15.1).

// dueClub is a club in which a started from the snapshot base of the lost branch
// that covers segment 1 of author. That file and the one of the base are gone, and
// the base is due. second is another snapshot of the same state, also gone.
type dueClub struct {
	*branchClub
	author       *node
	member       string // of the segment
	base, second string
	// put back the files of the base, of the segment and of second.
	putBase, putSegment, putSecond func()
}

// newDueClub returns such a club. With void set the author is c, whose segment is
// void on the selected chain; otherwise it is b, who may write on both branches.
// second is older than the first snapshot of the club, or newer with newer set.
func newDueClub(t *testing.T, void, newer bool) *dueClub {
	t.Helper()
	s := &dueClub{branchClub: newBranchClub(t, acl.RoleCoach)}
	// Without a new epoch, which alone would make the snapshots invalid.
	v := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.c)
	if s.author = s.b; void {
		s.author = s.c
	}
	s.member = s.author.member(2, "Of", "Segment").ID
	s.follow(s.c, s.b)
	at := "000000000002-0000"
	if newer {
		at = hlcAt(time.Now(), 0)
	}
	s.base = s.b.writeSnapshotHLC(core, "000000000001-0000", nil, s.b.frontiers(core)).path
	s.second = s.b.writeSnapshotHLC(core, at, nil, s.b.frontiers(core)).path
	s.putSecond = s.remove(s.second)
	s.choose([]*acl.Version{v}, s.unchanged)
	s.start()
	return s
}

// start lets a start from base without the file of the segment, and makes the base
// due without its file.
func (s *dueClub) start() {
	t := s.t
	t.Helper()
	s.putSegment = s.remove(layout.SegmentPath(s.author.dev.ID, core, 1))
	s.a.sync()
	s.a.rebuildFrom(s.base)
	s.putBase = s.remove(s.base)
	s.a.update()
	s.a.refresh()
	if !s.a.has(s.member) || s.a.basesDue() == 0 {
		t.Fatalf("member %v, %d due", s.a.has(s.member), s.a.basesDue())
	}
}

// wantDue checks that a sync of a rebuilds nothing, and that the base stays due.
func (s *dueClub) wantDue() {
	s.t.Helper()
	rep := s.a.sync()
	if !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt)+len(s.a.pending()) != 0 || s.a.coreBase() != s.base || s.a.basesDue() != 1 {
		s.t.Errorf("incomplete %v, rebuilt %v, pending %+v, base %s, %d due", rep.Incomplete, rep.Rebuilt, s.a.pending(), s.a.coreBase(), s.a.basesDue())
	}
}

// positions returns the positions a holds, also of segments whose files are gone.
func (s *dueClub) positions() map[string]segment.Frontier {
	s.t.Helper()
	pos, err := s.a.eng.ownPositions(ctx, s.a.club.Head(), core)
	if err != nil {
		s.t.Fatal(err)
	}
	for d, fr := range pos {
		if fr.Seq == 0 {
			delete(pos, d)
		}
	}
	return pos
}

// approve lets n admit a new device and returns it.
func (s *dueClub) approve(n *node) (*node, error) {
	s.t.Helper()
	e := newNode(s.t, "e", s.mem)
	safety := n.request(e, acl.RoleBoard)
	if _, err := n.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		return nil, err
	}
	n.finish(e)
	return e, nil
}

// Another snapshot of the lost branch does not replace the base, however far the
// stream went on since.
func TestBaseDueNoEvidenceForAnother(t *testing.T) {
	t.Parallel()
	for _, on := range []bool{false, true} {
		t.Run(fmt.Sprintf("stream went on %v", on), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, true, false)
			if on {
				if _, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard); err != nil {
					t.Fatal(err)
				}
				s.c.sync()
				s.c.member(7, "After", "Base")
				s.c.sync()
				s.a.sync()
				if _, seq := s.a.stream(s.c.dev.ID, core); seq < 2 {
					t.Fatalf("a holds c's stream at %d", seq)
				}
			}
			s.putSecond()
			s.wantDue()
			if !on {
				if e, err := s.approve(s.a); err == nil {
					// It starts from the first snapshot, and waits for the missing file.
					if rep := e.sync(); e.has(s.member) || !slices.Contains(rep.Incomplete, core) {
						t.Errorf("new device: member %v, incomplete %v", e.has(s.member), rep.Incomplete)
					}
				}
			}
		})
	}
}

// Nor does the base replace itself, should its file arrive between its check and
// the search for another one.
func TestBaseDueNotReplacedByItself(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.putBase()
	defer s.a.eng.withKeys()()
	rep := &Report{}
	if err := s.a.eng.replaceBases(ctx, s.a.club.Chain(), nil, rep); err != nil {
		t.Fatal(err)
	}
	// The other scopes are due as well here, and start from good snapshots.
	due, err := DueBaseScopes(ctx, s.a.conn)
	if err != nil || slices.Contains(rep.Rebuilt, core) || !slices.Contains(rep.Incomplete, core) || !slices.Equal(due, []db.Scope{core}) {
		t.Errorf("rebuilt %v, incomplete %v, due %v, %v", rep.Rebuilt, rep.Incomplete, due, err)
	}
}

// A rebuild that a revocation asks for may still use the base: without another one
// the scope would stop. The base stays due.
func TestBaseDueKeptByOtherRebuild(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.putBase()
	chain := s.a.club.Chain()
	defer s.a.eng.withKeys()()
	b, st, err := s.a.eng.chooseBase(ctx, chain, nil, core, chain[len(chain)-1])
	if err != nil || b == nil || b.path != s.base || !b.stillDue {
		t.Fatalf("base %+v, %+v, %v", b, st, err)
	}
	if err := s.a.eng.inTx(ctx, func(tx *sql.Tx) error {
		return s.a.eng.rebuildScopes(ctx, tx, chain[len(chain)-1], []db.Scope{core}, map[db.Scope]*base{core: b})
	}); err != nil {
		t.Fatal(err)
	}
	if n := s.a.count(`SELECT base_due FROM sync_scopes WHERE scope = ?`, core); n != 1 || !s.a.has(s.member) {
		t.Errorf("due %d, member %v", n, s.a.has(s.member))
	}
}

// A missing file alone is no suspicion: if its author may write on both branches,
// the club goes on from another good snapshot, for good without the files.
func TestBaseDueMissingFileOfTrustedDevice(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, true)
	s.putSecond()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.second {
		t.Fatalf("rebuilt %v, incomplete %v, %d due, base %s", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase())
	}
	e, err := s.approve(s.a)
	if err != nil {
		t.Fatal(err)
	}
	if rep := e.sync(); len(rep.Incomplete) != 0 || !e.has(s.member) {
		t.Errorf("incomplete %v, member %v", rep.Incomplete, e.has(s.member))
	}
}

// Nor is a device that had the right on the selected chain and lost it before the
// version the snapshot names: the missing segment may be from before.
func TestBaseDueMissingFileFromBeforeLowering(t *testing.T) {
	t.Parallel()
	s := &dueClub{branchClub: newBranchClub(t, acl.RoleBoard)}
	s.author = s.c
	s.member = s.c.member(2, "Of", "Segment").ID
	s.follow(s.c, s.b)
	s.a.lowerRole(s.c, acl.RoleCoach)
	s.b.refresh()
	lost, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.base = s.b.writeSnapshotHLC(core, "000000000001-0000", nil, s.b.frontiers(core)).path
	s.second = s.b.writeSnapshotHLC(core, hlcAt(time.Now(), 0), nil, s.b.frontiers(core)).path
	s.putSecond = s.remove(s.second)
	s.choose([]*acl.Version{lost}, s.unchanged)
	s.start()
	s.putSecond()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.coreBase() != s.second || !s.a.has(s.member) {
		t.Errorf("rebuilt %v, incomplete %v, %d due, base %s, member %v", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.coreBase(), s.a.has(s.member))
	}
}

// A device that never followed the lost branch knows only its first version. If the
// author of the segment got the right to write in the second one, it still shows that
// the selected chain never gave it that.
func TestBaseDueRightFromUnknownLostVersion(t *testing.T) {
	t.Parallel()
	s := &dueClub{branchClub: newBranchClub(t, acl.RoleCoach)}
	s.author = s.c
	first, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	lost := []*acl.Version{first, s.b.oldRaise(s.c, acl.RoleBoard)}
	s.follow(s.b, s.c)
	s.member = s.c.member(2, "Of", "Segment").ID
	s.follow(s.c, s.b)
	s.base = s.b.writeSnapshotHLC(core, "000000000001-0000", nil, s.b.frontiers(core)).path
	// The newest one, which an approval would name.
	s.second = s.b.writeSnapshotHLC(core, hlcAt(time.Now(), 0), nil, s.b.frontiers(core)).path
	s.putSecond = s.remove(s.second)
	s.choose(lost, s.unchanged)
	s.start()
	if n, known := s.a.count(`SELECT COUNT(*) FROM sync_acl_branches`), s.a.count(`SELECT COUNT(*) FROM sync_acl_branches WHERE hash = ?`, first.Hash()); n != 1 || known != 1 {
		t.Fatalf("a knows %d lost versions, the first one: %d", n, known)
	}
	s.putSecond()
	s.wantDue()
	// Refused, or the new device starts from the first snapshot and waits.
	if e, err := s.approve(s.a); err == nil {
		if rep := e.sync(); e.has(s.member) || !slices.Contains(rep.Incomplete, core) {
			t.Errorf("new device: member %v, incomplete %v", e.has(s.member), rep.Incomplete)
		}
	}
}

// A lost version above the head may explain the segment. That does not change because
// the chain reaches its number. The author could write before the fork, so only that
// version speaks against it.
func TestBaseDueChainReachesLostVersion(t *testing.T) {
	t.Parallel()
	s := &dueClub{branchClub: newBranchClub(t, acl.RoleBoard)}
	s.author = s.c
	s.a.lowerRole(s.c, acl.RoleCoach)
	s.b.refresh()
	before := s.b.club.Head().ACL.Version
	var lost []*acl.Version
	for range 2 {
		v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
		if err != nil {
			t.Fatal(err)
		}
		lost = append(lost, v)
	}
	raised := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.c)
	s.d.refresh() // so it knows all three
	s.member = s.c.member(2, "Of", "Segment").ID
	s.follow(s.c, s.b)
	// As of a device that left the branch for a shorter one, but kept its data.
	s.base, _ = s.b.sealSnapshotFor(core, before+2, "000000000001-0000", nil, s.b.frontiers(core))
	s.second, _ = s.b.sealSnapshotFor(core, before+2, "000000000002-0000", nil, s.b.frontiers(core))
	s.putSecond = s.remove(s.second)
	s.choose(append(lost, raised), s.unchanged)
	s.a, s.d = s.d, s.a // d is the one affected
	s.start()
	if head := s.a.club.Head().ACL.Version; head != before+2 || raised.ACL.Version != before+3 {
		t.Fatalf("head %d, lost version %d", head, raised.ACL.Version)
	}
	s.putSecond()
	s.wantDue()
	if _, err := s.d.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	s.wantDue()
	if head := s.a.club.Head().ACL.Version; head != before+3 {
		t.Fatalf("head %d", head)
	}
	// A snapshot from before the fork holds nothing of the lost branch.
	for version, want := range map[uint64]int{before: 0, before + 1: 1} {
		h := &segment.SnapshotHeader{Scope: core, Epoch: 1, ACLVersion: version}
		if got, err := s.a.eng.mayHoldVoid(ctx, s.a.club.Chain(), before+1, h, []string{s.c.dev.ID}); err != nil || len(got) != want {
			t.Errorf("version %d: doubted %v, %v", version, got, err)
		}
	}
	// The doubt was right: the segment does not count.
	s.putSegment()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 || s.a.has(s.member) {
		t.Errorf("rebuilt %v, incomplete %v, %d due, member %v", rep.Rebuilt, rep.Incomplete, s.a.basesDue(), s.a.has(s.member))
	}
}

// While the file of a segment that may be void is missing, the scope goes on
// receiving and sending, nothing is discarded, and an admin device that is not
// affected admits devices. Once the file is back, the scope recovers.
func TestBaseDueGoesOnAndRecovers(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.putSecond()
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
	// What d wrote for the approval does not reach the segment: a would discard it.
	s.wantDue()
	s.putSegment()
	if rep := s.a.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.a.basesDue() != 0 {
		t.Errorf("rebuilt %v, incomplete %v, %d due", rep.Rebuilt, rep.Incomplete, s.a.basesDue())
	}
	if s.a.has(s.member) || !s.a.has(own) {
		t.Errorf("member %v, own change %v", s.a.has(s.member), s.a.has(own))
	}
}

// All admin devices are affected and the files never come back. With the recovery
// kit a fresh device starts from the first snapshot of the club, as long as that is
// there: it never saw the unchecked state, and admits devices. Without that
// snapshot no device can admit another for now; nothing is lost.
func TestBaseDueAllAffectedKit(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		t.Run(fmt.Sprintf("first snapshot there %v", first), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, true, true)
			s.a.sync()
			s.putSecond()
			own := s.a.member(20, "Own", "Change").ID
			s.wantDue()
			if !first {
				s.remove(s.a.initialSnapshot(core))
			}
			n := newNode(t, "n", s.mem)
			c, _, err := club.RecoverNew(ctx, n.conn, n.dev, s.mem, s.a.kit, "Person n", "Laptop", "")
			if err != nil {
				t.Fatal(err)
			}
			n.attach(c)
			rep := n.sync()
			if !first {
				if !slices.Contains(rep.Incomplete, core) {
					t.Error("the fresh device started without a checked snapshot")
				}
				return
			}
			if len(rep.Incomplete) != 0 || n.has(s.member) || !n.has(own) {
				t.Fatalf("incomplete %v, member %v, a's change %v", rep.Incomplete, n.has(s.member), n.has(own))
			}
			e, err := s.approve(n)
			if err != nil {
				t.Fatal(err)
			}
			if rep := e.sync(); len(rep.Incomplete) != 0 || e.has(s.member) || !e.has(own) {
				t.Errorf("incomplete %v, member %v, a's change %v", rep.Incomplete, e.has(s.member), e.has(own))
			}
			// Nothing is discarded on the affected device, which stays affected.
			s.wantDue()
			if !s.a.has(s.member) {
				t.Error("the affected device lost data")
			}
		})
	}
}

// If the search for another base fails, the sync goes on, but writes no snapshot of
// the scope: an approval could name it later.
func TestBaseDueNoPeriodicAfterError(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, false)
	s.putSecond()
	s.d.member(30, "Other", "Change")
	s.d.sync()
	s.a.member(20, "Own", "Change")
	s.a.eng.SnapshotSegments = 1
	s.a.exec(`CREATE TRIGGER aborted BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'aborted'); END`)
	before := len(s.a.snapshotsBy(core, s.a.dev.ID))
	for range 2 {
		s.a.refresh()
		if _, err := s.a.eng.Sync(ctx); err == nil {
			t.Fatal("no error")
		}
	}
	defer s.a.eng.withKeys()()
	if due, err := s.a.eng.snapshotDue(ctx, s.a.club.Chain(), core); err != nil || !due {
		t.Errorf("due %v, %v: nothing was tested", due, err)
	}
	if got := len(s.a.snapshotsBy(core, s.a.dev.ID)) - before; got != 0 || s.a.basesDue() == 0 {
		t.Errorf("%d snapshots written, %d bases due", got, s.a.basesDue())
	}
}

// What a proof by replay from the base would show rests on it as well: a known void
// segment further up in the stream does not hide that one below cannot be read.
func TestBaseDueNoReplayFromIt(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.a.sync()
	s.putBase()
	defer s.a.eng.withKeys()()
	chain := s.a.club.Chain()
	if b, err := s.a.eng.replayFromOwnBase(ctx, chain, core); err != nil || b != nil {
		t.Errorf("the base serves as S0: %+v, %v", b, err)
	}
	s.a.exec(`UPDATE sync_scopes SET base_due = 0`)
	if b, err := s.a.eng.replayFromOwnBase(ctx, chain, core); err != nil || b == nil {
		t.Errorf("a base that is not due is no S0: %v", err)
	}
}

// An approval names no such snapshot that lies in the folder already, whoever
// wrote it. Nor one of the device itself that waited for upload when the base
// became due: the approval uploads it first.
func TestBaseDueNotPinned(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ own, queued bool }{{}, {own: true}, {own: true, queued: true}} {
		t.Run(fmt.Sprintf("own %v, queued %v", tc.own, tc.queued), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, true, true)
			s.a.sync()
			// Or a would name that one, which holds nothing of the segment.
			s.remove(s.a.initialSnapshot(core))
			if tc.own {
				path, raw := s.a.sealSnapshot(core, hlcAt(time.Now(), 0), nil, s.positions())
				if tc.queued {
					s.a.exec(`INSERT INTO sync_uploads (path, data) VALUES (?, ?)`, path, raw)
					defer func() {
						if _, err := s.mem.Get(ctx, path); err != nil {
							t.Errorf("the snapshot was not uploaded, so nothing was tested: %v", err)
						}
					}()
				} else {
					s.mem.Put(path, raw)
				}
				s.a.exec(`INSERT INTO sync_own_snapshots (path, scope, hash, assumed) VALUES (?, ?, ?, '{}')`, path, core, wire.Hash(raw))
			} else {
				s.putSecond()
			}
			version := s.a.club.Head().ACL.Version
			e, err := s.approve(s.a)
			if err == nil {
				e.sync()
				t.Fatalf("approved, and the new device has the member: %v", e.has(s.member))
			}
			if !errors.Is(err, ErrSnapshotUnchecked) {
				t.Error(err)
			}
			if s.a.refresh(); s.a.club.Head().ACL.Version != version {
				t.Error("the refused approval wrote an ACL version")
			}
			s.wantDue()
		})
	}
}

// A snapshot the device owes as well (owedSnapshot) waits until the base passed the
// check. The debt stays until then.
func TestBaseDueOwedSnapshot(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, false, false)
	s.a.member(20, "Own", "Change")
	s.a.sync()
	s.a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`, s.a.dev.ID, core)
	before := s.a.snapshotsBy(core, s.a.dev.ID)
	for range 2 {
		s.wantDue()
		// Also without the report of the same sync that the scope is incomplete.
		rep, err := s.a.periodic(s.a.club.Chain())
		if err != nil || slices.Contains(rep.Snapshots, core) {
			t.Fatalf("snapshots %v, %v", rep.Snapshots, err)
		}
		s.a.exec(`DELETE FROM sync_uploads`) // of the other scopes
		if got := s.a.snapshotsBy(core, s.a.dev.ID); !slices.Equal(got, before) || !s.a.owed() {
			t.Fatalf("snapshots %v, want %v; owed %v", got, before, s.a.owed())
		}
	}
	e := newNode(t, "e", s.mem)
	if _, err := s.a.eng.Approve(ctx, e.dev.ID, s.a.request(e, acl.RoleBoard)); !errors.Is(err, ErrSnapshotOwed) {
		t.Errorf("approval: %v", err)
	}

	s.putBase()
	s.putSegment()
	if rep := s.a.sync(); len(rep.Rebuilt)+len(rep.Incomplete) != 0 || !slices.Equal(rep.Snapshots, []db.Scope{core}) || s.a.owed() || s.a.basesDue() != 0 {
		t.Fatalf("rebuilt %v, incomplete %v, snapshots %v, owed %v, %d due", rep.Rebuilt, rep.Incomplete, rep.Snapshots, s.a.owed(), s.a.basesDue())
	}
	s.d.sync()
	for _, p := range s.a.snapshotsBy(core, s.a.dev.ID) {
		if !slices.Contains(before, p) && s.d.issueOf(p) != snapOK {
			t.Errorf("another device does not use the snapshot: issue %d", s.d.issueOf(p))
		}
	}
	if rep := s.a.sync(); len(rep.Snapshots) != 0 {
		t.Errorf("snapshots %v without a debt", rep.Snapshots)
	}
}

// The other scopes still get theirs, and the scope itself once its base passed.
func TestBaseDuePeriodicOfOthers(t *testing.T) {
	t.Parallel()
	a := newBranchClub(t, acl.RoleCoach).a
	// Without any snapshot in the folder each scope needs one.
	for _, sc := range db.Scopes {
		for _, p := range a.snapshotsBy(sc, a.dev.ID) {
			if err := a.tr.Delete(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
	}
	a.exec(`UPDATE sync_scopes SET base_due = 1 WHERE scope = ?`, core)
	chain := a.club.Chain()
	others := slices.DeleteFunc(slices.Clone(readable(chain[len(chain)-1], a.dev.ID)), func(sc db.Scope) bool { return sc == core })
	rep, err := a.periodic(chain)
	if err != nil || len(others) == 0 || !slices.Equal(rep.Snapshots, others) {
		t.Errorf("snapshots %v, want %v: %v", rep.Snapshots, others, err)
	}
	a.exec(`UPDATE sync_scopes SET base_due = 0 WHERE scope = ?`, core)
	a.exec(`DELETE FROM sync_uploads`)
	if rep, err = a.periodic(chain); err != nil || !slices.Contains(rep.Snapshots, core) {
		t.Errorf("snapshots %v once the base passed: %v", rep.Snapshots, err)
	}
}
