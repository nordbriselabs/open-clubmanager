package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
)

// The tests of this file cover a final erasure of this device that counts, while its
// segment is held back after a restore (#789). Older changes of the row, which only a
// void segment holds, come back without the values it took.

// withheldErasure is a club in which d changed a member on a lost branch of the ACL
// (sentEdit: segment 1, void) and erased it for good before the changes were sent again
// (segment 2, counts).
type withheldErasure struct {
	*branchClub
	member string
	// backups are those of d from before the changes, after them, and from when they
	// waited in the outbox again. None has the erasure.
	backups map[string]string
}

const (
	beforeChanges = "before the changes"
	inTheHistory  = "changes in the history"
	inTheOutbox   = "changes in the outbox"
)

// newWithheldErasure returns such a club. admin lets d administer again, which d only
// needs to refresh for.
func newWithheldErasure(t *testing.T, admin func(s *branchClub)) *withheldErasure {
	t.Helper()
	w := &withheldErasure{backups: map[string]string{}}
	w.branchClub, w.member = sentChange(t, false, func(s *branchClub, member string) {
		w.backups[beforeChanges] = s.d.backupOf()
		s.d.edit(member, 2, "Musterfrau", "Edited", nil)
		s.d.adjust(member, 7)
	}, func(s *branchClub, _ string) { w.backups[inTheHistory] = s.d.backupOf() })
	w.d.sync()
	if w.d.count(heldInOutbox) != 2 {
		t.Fatalf("outbox: %s", w.d.takenBack())
	}
	w.backups[inTheOutbox] = w.d.backupOf()
	admin(w.branchClub)
	w.d.refresh()
	w.d.erase(w.member, "Musterfrau")
	if rep := w.d.sync(); rep.Written != 1 || w.d.toSend() != 0 {
		t.Fatalf("%d segments written, outbox %s", rep.Written, w.d.takenBack())
	}
	return w
}

// toSend returns the number of changes n still has to send.
func (n *node) toSend() int {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back != ?`, replica.OutboxEmpty)
}

func (w *withheldErasure) restore(backup string) {
	w.t.Helper()
	w.d.mustRestore(w.copyBackup(w.backups[backup]))
	if w.d.named("Musterfrau") != 1 || w.d.holdsOwn(2) {
		w.t.Fatal("the backup has the erasure")
	}
}

// withhold takes the segment of the erasure out of the folder.
func (w *withheldErasure) withhold() (putBack func()) {
	w.t.Helper()
	return w.remove(layout.SegmentPath(w.d.dev.ID, core, 2))
}

// settleOnly does what a sync does between sending twice: the check after a change of
// branch, with only set no more than that, and settling.
func (n *node) settleOnly(only bool) {
	n.t.Helper()
	n.refresh()
	defer n.eng.withKeys()()
	chain, rep := n.club.Chain(), &Report{}
	if err := n.eng.setClockEpochs(ctx, chain[len(chain)-1]); err != nil {
		n.t.Fatal(err)
	}
	n.eng.branches = branchCheck{}
	if err := n.eng.revalidate(ctx, chain, nil, rep); err != nil {
		n.t.Fatal(err)
	}
	if only {
		if !slices.Contains(rep.Rebuilt, core) {
			n.t.Fatalf("rebuilt %v", rep.Rebuilt)
		}
		return
	}
	_, epochs, _, err := n.eng.settleOwn(ctx, chain)
	if err != nil {
		n.t.Fatal(err)
	}
	if _, err := n.eng.settleEpochs(ctx, chain, nil, epochs, rep); err != nil {
		n.t.Fatal(err)
	}
	if !n.settled() {
		n.t.Fatal("not settled")
	}
}

// mustRebuild lets the next sync of n rebuild members.core.
func (n *node) mustRebuild(cause *node) {
	n.t.Helper()
	n.exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES (?1, ?2, ?1, ?3)`, core, cause.dev.ID, StartRebuildFailed)
}

// wantNoValues fails if d still has a value the erasure took: in its data, its outbox
// or a segment after the first. All its files have to be in the folder.
func (w *withheldErasure) wantNoValues(when string) {
	w.t.Helper()
	d := []*node{w.d}
	wantCount(w.t, 0, d, `SELECT COUNT(*) FROM members WHERE first_name = 'Edited' OR last_name = 'Musterfrau'`)
	wantCount(w.t, 0, d, `SELECT COUNT(*) FROM member_membership WHERE years_adjust = 7`)
	wantCount(w.t, 0, d, heldInOutbox)
	wantCount(w.t, 0, d, heldInHistory)
	if got := w.d.holding(1); len(got) != 0 {
		w.t.Errorf("segments %v hold erased values", got)
	}
	if w.t.Failed() {
		w.t.Fatal(when)
	}
}

// whileWithheld syncs d several times without the segment, also after a restart and
// with another rebuild. Other changes go out meanwhile. With the segment back, all have
// the same data. While the own stream is not settled, the rebuild waits: no snapshot
// can be used without the file.
func (w *withheldErasure) whileWithheld() {
	w.t.Helper()
	settled := w.d.settled()
	sync := func(when string) *Report {
		w.t.Helper()
		putBack := w.withhold()
		rep := w.d.sync()
		putBack()
		w.wantNoValues(when)
		return rep
	}
	sync("first sync")
	other := w.d.member(3, "Other", "Change").ID
	if rep := sync("second sync"); rep.Written != 1 {
		w.t.Errorf("%d segments written, want the change of the other row", rep.Written)
	}
	w.d.restart()
	sync("restarted")
	w.d.mustRebuild(w.b)
	if rep := sync("another rebuild"); slices.Contains(rep.Rebuilt, core) != settled || (!settled && !slices.Contains(rep.Incomplete, core)) {
		w.t.Errorf("settled %v, rebuilt %v, incomplete %v", settled, rep.Rebuilt, rep.Incomplete)
	}
	syncAll(w.d, w.a, w.b, w.d)
	w.wantNoValues("the segment is back")
	nodes := []*node{w.a, w.b, w.d}
	wantCount(w.t, 1, nodes, `SELECT COUNT(*) FROM members WHERE id = ?`, other)
	wantCount(w.t, 0, nodes, `SELECT COUNT(*) FROM members WHERE last_name = 'Musterfrau'`)
	if !w.d.settled() || w.d.toSend() != 0 || len(w.d.missing()) != 0 || w.d.settledSeq() < 2 {
		w.t.Errorf("settled %v up to %d, %d unsent, missing %v", w.d.settled(), w.d.settledSeq(), w.d.toSend(), w.d.missing())
	}
	w.d.wantUndone()
	converged(w.t, nil, nodes...)
}

func adminAgain(s *branchClub) { s.role(s.d, acl.RoleBoard) }

// The device settles its stream while it can read all files. Then somebody holds the
// segment of the erasure back, before it is read back.
func TestWithheldErasureCountsWhenSettled(t *testing.T) {
	openPurgeGate(t)
	for _, backup := range []string{beforeChanges, inTheHistory, inTheOutbox} {
		t.Run(backup, func(t *testing.T) {
			t.Parallel()
			w := newWithheldErasure(t, adminAgain)
			w.restore(backup)
			w.d.settleOnly(false)
			w.wantNoValues("settled")
			w.whileWithheld()
		})
	}
}

// The same with a rebuild before the stream is settled, which completes the changes that
// wait in the outbox (completeOutbox).
func TestWithheldErasureCountsWhenRebuilt(t *testing.T) {
	w := newWithheldErasure(t, adminAgain)
	w.restore(inTheOutbox)
	w.d.mustRebuild(w.b)
	w.d.settleOnly(true)
	if w.d.settled() {
		t.Fatal("settled already")
	}
	w.wantNoValues("rebuilt")
	w.whileWithheld()
}

// The device left a branch, but none of its segments is void. The changes wait in the
// outbox of the backup and were sent since, before the erasure.
func TestWithheldErasureWithoutVoidSegment(t *testing.T) {
	openPurgeGate(t)
	w := &withheldErasure{branchClub: newBranchClub(t, acl.RoleCoach), backups: map[string]string{}}
	w.member = w.b.former(2, "Musterfrau")
	w.b.adjust(w.member, 5)
	syncAll(w.b, w.a, w.d)
	w.d.edit(w.member, 2, "Musterfrau", "Edited", nil)
	w.d.adjust(w.member, 7)
	w.backups[inTheOutbox] = w.d.backupOf()
	w.d.sync()
	w.d.erase(w.member, "Musterfrau")
	w.d.sync()
	v, err := w.b.club.ChangeRole(ctx, w.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	w.d.sync()
	w.choose([]*acl.Version{v}, w.unchanged)
	w.d.sync()
	w.restore(inTheOutbox)
	w.d.settleOnly(false)
	if got := w.d.count(`SELECT COUNT(*) FROM sync_void_runs WHERE device_id = ?`, w.d.dev.ID); got != 0 {
		t.Fatalf("%d runs of void segments", got)
	}
	w.wantNoValues("settled")
	w.whileWithheld()
}

// Reading the segment of the erasure back and taking the changes back is one
// transaction: after an interruption neither has happened.
func TestWithheldErasureInterrupted(t *testing.T) {
	w := newWithheldErasure(t, adminAgain)
	w.restore(beforeChanges)
	w.d.interrupted()
	if w.d.settled() || w.d.holdsOwn(2) || w.d.waiting() != 0 {
		t.Fatalf("settled %v, erasure read back %v, outbox %s", w.d.settled(), w.d.holdsOwn(2), w.d.takenBack())
	}
	if rep := w.d.sync(); rep.ReadBack != 1 {
		t.Errorf("read back %d", rep.ReadBack)
	}
	w.wantNoValues("synced again")
}

// Whenever during a sync the segment goes, nothing of the changes gets out. Those of
// the outbox of a backup do if it was never there: then nothing tells of the erasure.
func TestWithheldErasureAtAnyTime(t *testing.T) {
	openPurgeGate(t)
	for _, backup := range []string{beforeChanges, inTheHistory} {
		t.Run(backup, func(t *testing.T) {
			t.Parallel()
			w := newWithheldErasure(t, adminAgain)
			for reads := 0; ; reads++ {
				if reads > 50 {
					t.Fatal("never read back")
				}
				w.restore(backup)
				folder := w.d.eng.Tr
				w.d.eng.Tr = &fadingFile{folder, layout.SegmentPath(w.d.dev.ID, core, 2), reads}
				rep := w.d.sync()
				w.d.eng.Tr = folder
				if got := w.d.holding(1); len(got) != 0 {
					t.Errorf("%d reads: segments %v hold erased values, %d written", reads, got, rep.Written)
				}
				wantCount(t, 0, []*node{w.d}, `SELECT COUNT(*) FROM sync_outbox WHERE op LIKE '%Edited%'`)
				if w.d.settled() && !w.d.holdsOwn(2) {
					t.Errorf("%d reads: settled without the erasure", reads)
				}
				if t.Failed() {
					t.FailNow()
				}
				if w.d.holdsOwn(2) && len(w.d.missing()) == 0 {
					break
				}
			}
			w.wantNoValues("read back")
		})
	}
}

// Nothing is lost for good: if another change of branch makes the erasure void after
// all, the changes are complete again and reach everybody.
func TestWithheldErasureThatTurnsVoid(t *testing.T) {
	openPurgeGate(t)
	for _, backup := range []string{beforeChanges, inTheHistory, inTheOutbox} {
		t.Run(backup, func(t *testing.T) {
			t.Parallel()
			var v *acl.Version
			w := newWithheldErasure(t, func(s *branchClub) {
				syncAll(s.a, s.b)
				var err error
				if v, err = s.b.club.ChangeRole(ctx, s.d.dev.ID, acl.RoleBoard); err != nil {
					t.Fatal(err)
				}
			})
			w.restore(backup)
			w.d.settleOnly(false)
			putBack := w.withhold()
			w.d.sync()
			putBack()
			w.wantNoValues("withheld")
			if n := w.d.count(`SELECT COUNT(*) FROM sync_outbox WHERE taken_back >= 2 AND taken_from = 1`); n != 2 {
				t.Errorf("outbox: %s", w.d.takenBack())
			}
			w.choose([]*acl.Version{v}, func() (*acl.Version, error) { return w.a.lowerRole(w.d, acl.RoleCoach), nil })
			w.role(w.d, acl.RoleSecretary)
			syncAll(w.d, w.a, w.b, w.d)
			nodes := []*node{w.a, w.b, w.d}
			wantCount(t, 1, nodes, hasName, w.member, "Edited")
			wantCount(t, 1, nodes, hasYears, w.member, 7)
			if w.d.purgeOps() != 0 || w.d.toSend() != 0 || !w.d.settled() {
				t.Errorf("%d erasures, %d unsent, settled %v", w.d.purgeOps(), w.d.toSend(), w.d.settled())
			}
			if !slices.Contains(w.d.undone(), undoneMember(w.member, true)) {
				t.Errorf("undone erasures %+v", w.d.undone())
			}
			converged(t, nil, nodes...)
		})
	}
}
