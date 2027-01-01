package engine

import (
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// While the base of a scope is due to be checked, the device writes no periodic
// snapshot of it (§15.1).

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
	s.putSegment = s.remove(layout.SegmentPath(s.author.dev.ID, core, 1))
	s.a.sync()
	s.a.rebuildFrom(s.base)
	s.putBase = s.remove(s.base)
	s.a.update()
	s.a.refresh()
	if !s.a.has(s.member) || s.a.basesDue() == 0 {
		t.Fatalf("member %v, %d due", s.a.has(s.member), s.a.basesDue())
	}
	return s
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
