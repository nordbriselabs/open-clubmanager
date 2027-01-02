package engine

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover a device that started from a snapshot that lacks changes,
// and takes them from the segments below its positions (ADR 0015, section 6, issue #996).

// startedLacking is corrected after b started from the incomplete snapshot of a, which
// stays the only one in the folder. b is at a's segment 3 and lacks members 2 and 3.
func startedLacking(t *testing.T) (mem *transport.Memory, a, b *node, stale string) {
	t.Helper()
	mem, a, b, stale, _ = corrected(t)
	b.startsAgainFrom(stale)
	if b.hasMember(2) || b.hasMember(3) || !b.hasMember(1) {
		t.Fatal("b did not start from the incomplete snapshot")
	}
	return mem, a, b, stale
}

// neverFills lets n believe that it looked for missing changes already, in every scope it
// has and every one it starts from now on. So it behaves like an app version from before
// #996, until before68, a restore or a change of branch.
func (n *node) neverFills() {
	n.t.Helper()
	n.exec(`UPDATE sync_scopes SET filled_acl = (SELECT acl_hash FROM sync_club), fill_gap = 0`)
	n.exec(`CREATE TRIGGER IF NOT EXISTS never_fills AFTER INSERT ON sync_scopes BEGIN
		UPDATE sync_scopes SET filled_acl = (SELECT acl_hash FROM sync_club) WHERE scope = NEW.scope; END`)
}

// filled returns what n has stored about the member data.
func (n *node) filled() filled {
	n.t.Helper()
	st, err := n.eng.filledState(ctx, n.club.Chain(), core)
	if err != nil {
		n.t.Fatal(err)
	}
	return st
}

// fill makes only the step of a sync that looks for missing changes.
func (n *node) fill() int {
	n.t.Helper()
	defer n.eng.withKeys()()
	rep := &Report{}
	if err := n.eng.fillScopes(ctx, n.club.Chain(), rep); err != nil {
		n.t.Fatal(err)
	}
	return rep.Filled
}

// stateNow returns n's member data as a snapshot holds it.
func (n *node) stateNow() *replica.Snapshot {
	n.t.Helper()
	tx, err := n.conn.BeginTx(ctx, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	defer tx.Rollback()
	st, err := replica.ReadState(ctx, tx, core)
	if err != nil {
		n.t.Fatal(err)
	}
	return st
}

// startsFromState lets n start from a snapshot of author with the state old, which names
// all segments in the folder.
func (n *node) startsFromState(author *node, old *replica.Snapshot) {
	n.t.Helper()
	path, _ := author.sealSnapshot(core, hlcAt(time.Now(), 1), func(s *replica.Snapshot) { *s = *old }, author.frontiers(core))
	n.startsAgainFrom(path)
}

// The next sync brings the changes back with their own clocks. Positions stay, and the
// device writes exactly one snapshot, from which on its own ones count.
func TestFillBelowBase(t *testing.T) {
	t.Parallel()
	_, a, b, _ := startedLacking(t)
	b.staleSnapshot()
	before := b.newestOwn()
	_, seq := b.stream(a.dev.ID, core)
	if rep := b.sync(); rep.Filled != 2 || !slices.Equal(rep.Snapshots, []db.Scope{core}) {
		t.Errorf("filled %d segments, snapshots %v", rep.Filled, rep.Snapshots)
	}
	if !b.hasMember(2) || !b.hasMember(3) {
		t.Fatal("the changes of the segments below the base are still missing")
	}
	converged(t, []db.Scope{core}, a, b)
	if _, got := b.stream(a.dev.ID, core); got != seq {
		t.Errorf("position %d, want %d", got, seq)
	}
	own := b.newestOwn()
	if own == before || b.owed() || b.floor() != hlcOf(t, own) {
		t.Fatalf("newest snapshot %s, owed %v, floor %q", own, b.owed(), b.floor())
	}
	b.wantCheck(b.validSnapshot(own), snapComplete, nil, nil)

	// Nothing is read or written again, also after a restart.
	for range 2 {
		b.restart()
		reads := &folderReads{Transport: b.tr}
		b.eng.Tr = reads
		if n := b.fill(); n != 0 || reads.segments != 0 {
			t.Errorf("filled %d again, %d segments read", n, reads.segments)
		}
		b.eng.Tr = b.tr
		if n := b.written(1); n != 0 {
			t.Errorf("%d more snapshots", n)
		}
	}
}

// A device that has segments of others only from its base on and lacks nothing writes
// nothing, and its history stays as it is.
func TestFillNothingMissing(t *testing.T) {
	t.Parallel()
	_, a, b, _, good := corrected(t)
	b.startsAgainFrom(good)
	rows := b.count(`SELECT COUNT(*) FROM sync_history`)
	if rep := b.sync(); rep.Filled != 0 || b.owed() || len(rep.Snapshots) != 0 {
		t.Errorf("filled %d, owed %v, snapshots %v", rep.Filled, b.owed(), rep.Snapshots)
	}
	if st := b.filled(); !st.done || st.gap || b.count(`SELECT COUNT(*) FROM sync_history`) != rows {
		t.Errorf("state %+v, or the history changed", st)
	}
	converged(t, []db.Scope{core}, a, b)
}

// Until the device looked for missing changes it writes no snapshot. An approval does
// that first, and names the snapshot written then.
func TestFillBeforeApproval(t *testing.T) {
	t.Parallel()
	_, _, b, _ := startedLacking(t)
	func() {
		defer b.eng.withKeys()()
		if key, err := b.eng.snapshotKey(ctx, b.club.Chain(), core, false); err != nil || key != nil {
			t.Errorf("a snapshot could be written before: %v", err)
		}
	}()
	b.staleSnapshot()
	before := b.newestOwn()
	sc := b.mustStart(core)
	if !b.hasMember(2) || !b.hasMember(3) || b.newestOwn() == before {
		t.Fatal("the approval named a snapshot of a state that lacks changes")
	}
	wantPinned(t, b.tr, sc, b.newestOwn())
}

// With a file missing the device takes what lies above it, goes on writing and approves.
// It looks again only once the file is there, or after a restart, and takes the rest then.
// A file that is there and cannot be read counts as missing.
func TestFillWithAGap(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"missing", "not readable"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			mem, a, b, _ := startedLacking(t)
			var folder transport.Transport = mem
			putBack := func() { folder = mem }
			if kind == "missing" {
				putBack = removeAll(t, mem, a.dev.ID, 2, 2)
			} else {
				folder = &failingGet{Transport: mem, path: layout.SegmentPath(a.dev.ID, core, 2)}
			}
			b.eng.Tr = folder
			if rep := b.sync(); rep.Filled != 1 || len(rep.Incomplete) != 0 || len(rep.Snapshots) != 1 {
				t.Errorf("filled %d, incomplete %v, snapshots %v", rep.Filled, rep.Incomplete, rep.Snapshots)
			}
			if st := b.filled(); b.hasMember(2) || !b.hasMember(3) || !st.done || !st.gap {
				t.Errorf("member 2 %v, 3 %v, %+v", b.hasMember(2), b.hasMember(3), st)
			}
			b.member(4, "Dora", "D")
			if rep := b.sync(); rep.Written != 1 {
				t.Errorf("%d segments written, want 1", rep.Written)
			}
			b.mustStart(core)

			again := func(want int) {
				t.Helper()
				reads := &folderReads{Transport: folder}
				b.eng.Tr = reads
				if n := b.fill(); n != 0 || reads.segments != want {
					t.Errorf("filled %d, %d segments read, want %d", n, reads.segments, want)
				}
				b.eng.Tr = folder
			}
			once := 0
			if kind != "missing" {
				once = 1 // only the one that cannot be read
			}
			again(once)
			b.restart()
			again(4) // down to the gap, for the state and for its base
			again(once)

			putBack()
			b.eng.Tr = folder
			if rep := b.sync(); rep.Filled != 1 || !b.hasMember(2) || len(rep.Snapshots) != 1 {
				t.Errorf("filled %d with the file, snapshots %v", rep.Filled, rep.Snapshots)
			}
			if st := b.filled(); !st.done || st.gap {
				t.Errorf("still %+v", st)
			}
			syncAll(a, b)
			converged(t, []db.Scope{core}, a, b)
		})
	}
}

// A newer change of the device itself stays, also while it waits in the outbox, and is
// sent. A number that was given to another member later is no conflict. That is so too if
// the changes are applied in several steps.
func TestFillKeepsNewerChanges(t *testing.T) {
	t.Parallel()
	for _, limit := range []int{0, 1} {
		t.Run(fmt.Sprintf("limit %d", limit), func(t *testing.T) {
			t.Parallel()
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create()
			a.admit(b, acl.RoleBoard)
			m := a.member(1, "Anna", "Old")
			syncAll(a, b)
			old := a.stateNow()
			update := func(n *node, id string, number int, first, last string) {
				t.Helper()
				if _, err := n.store.UpdateMember(ctx, id, store.MemberInput{Number: number, FirstName: first, LastName: last}); err != nil {
					t.Fatal(err)
				}
			}
			update(a, m.ID, 1, "Anne", "FromA")
			other := a.member(2, "Bert", "B")
			a.sync()
			update(a, other.ID, 5, "Bert", "B")
			a.sync()
			a.member(2, "Cleo", "C")
			syncAll(a, b)

			b.startsFromState(a, old)
			update(b, m.ID, 1, "Anna", "FromB")
			waiting := b.rows(`SELECT hlc, op FROM sync_outbox`)
			b.eng.keepBytes = limit
			if n := b.fill(); n != 3 {
				t.Errorf("filled %d, want 3", n)
			}
			name := b.text(`SELECT first_name || ' ' || last_name FROM members WHERE number = 1`)
			if got := b.rows(`SELECT hlc, op FROM sync_outbox`); name != "Anne FromB" || waiting == "" || got != waiting {
				t.Errorf("name %q, outbox %q, want %q", name, got, waiting)
			}
			if n := b.count(`SELECT COUNT(*) FROM sync_conflicts`); n != 0 {
				t.Errorf("%d conflicts", n)
			}
			syncAll(b, a)
			converged(t, []db.Scope{core}, a, b)
			if got := a.text(`SELECT first_name || ' ' || last_name FROM members WHERE number = 1`); got != "Anne FromB" {
				t.Errorf("a has %q", got)
			}
		})
	}
}

// If the transaction fails, nothing of it stays, and the scope is still to be looked at.
// With several of them the ones before stay whole. No snapshot is written in between, and
// the next sync takes the rest.
func TestFillInterrupted(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		limit int
		first bool // member 2 is there after the failure
	}{{0, false}, {1, true}} {
		t.Run(fmt.Sprintf("limit %d", tc.limit), func(t *testing.T) {
			t.Parallel()
			_, a, b, _ := startedLacking(t)
			b.eng.keepBytes = tc.limit
			b.exec(`CREATE TRIGGER stop BEFORE INSERT ON members WHEN NEW.number = 3 BEGIN SELECT RAISE(ABORT, 'stop'); END`)
			b.refresh()
			if rep, err := b.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "stop") {
				t.Fatalf("%+v, %v", rep, err)
			}
			if b.hasMember(2) != tc.first || b.owed() != tc.first || b.filled().done || len(b.snapshotsBy(core, b.dev.ID)) != 0 {
				t.Errorf("member 2 %v, owed %v, %+v", b.hasMember(2), b.owed(), b.filled())
			}
			b.exec(`DROP TRIGGER stop`)
			b.restart()
			if rep := b.sync(); len(rep.Snapshots) != 1 || b.owed() {
				t.Errorf("snapshots %v, owed %v", rep.Snapshots, b.owed())
			}
			converged(t, []db.Scope{core}, a, b)
		})
	}
}

// A marked scope is completed too. The mark stays, and no ordinary snapshot is written.
func TestFillMarkedScope(t *testing.T) {
	t.Parallel()
	_, a, b, _ := startedLacking(t)
	b.setMark(core, MarkHandover)
	if rep := b.sync(); rep.Filled != 2 || len(rep.Snapshots) != 0 || b.mark() != MarkHandover || !b.owed() {
		t.Errorf("filled %d, snapshots %v, mark %q, owed %v", rep.Filled, rep.Snapshots, b.mark(), b.owed())
	}
	converged(t, []db.Scope{core}, a, b)
}

// A backup of the state that lacks changes may say that it was looked at. That is not
// believed after a restore.
func TestFillAfterRestore(t *testing.T) {
	t.Parallel()
	_, a, b, _ := startedLacking(t)
	b.neverFills()
	old := b.backupOf()
	b.exec(`UPDATE sync_scopes SET filled_acl = ''`)
	b.sync()
	b.mustRestore(old)
	if b.hasMember(2) || b.filled().done {
		t.Fatalf("member 2 %v, %+v", b.hasMember(2), b.filled())
	}
	b.sync()
	converged(t, []db.Scope{core}, a, b)
}

// What a device found on a branch of the access list it left says nothing about the
// selected one. Later versions on the same chain change nothing.
func TestFillAfterABranchWasLeft(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	v := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.d)
	s.d.neverFills() // under v
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.refresh()
	if s.d.filled().done {
		t.Fatal("what was found under the lost version still counts")
	}
	s.d.sync()
	if !s.d.filled().done {
		t.Fatal("not looked at again")
	}
	if _, err := s.a.club.ChangeRole(ctx, s.a.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if s.d.refresh(); !s.d.filled().done {
		t.Error("a later version ended it")
	}
}

// Void segments below the base are passed over and recorded, and what counts is taken.
func TestFillPassesVoidSegments(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	path, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, c.at(3)) // r has none of them
	c.a.startsAgainFrom(path)
	c.a.sync()
	c.want(c.a, 3, "2-2 no_write", 1, 3)
	// The record is enough to get past them, without the file.
	c.w.take(c.path(2))
	c.a.exec(`DELETE FROM sync_history WHERE device_id = ? AND seq = 1`, c.w.dev.ID)
	c.a.exec(`UPDATE sync_scopes SET filled_acl = ''`)
	c.a.fill()
	if st := c.a.filled(); !st.done || st.gap {
		t.Errorf("%+v without the file of a recorded segment", st)
	}
}

// Nothing is taken from another branch of the stream of a removed device than the one
// that leads to its cutoff.
func TestFillForkOfARemovedDevice(t *testing.T) {
	t.Parallel()
	c, fork, _, names := forkClub(t)
	c.removeW()
	c.mem.Put(c.path(2), fork)
	c.a.exec(`UPDATE sync_streams SET seq = 2, hash = ? WHERE device_id = ?`, *names[c.w.dev.ID].Hash, c.w.dev.ID)
	c.a.exec(`DELETE FROM sync_history WHERE device_id = ?`, c.w.dev.ID)
	c.a.exec(`UPDATE sync_scopes SET filled_acl = ''`)
	if n := c.a.fill(); n != 0 || c.a.count(`SELECT COUNT(*) FROM members WHERE id = 'forked'`) != 0 {
		t.Errorf("took %d segments of the fork", n)
	}
	if st := c.a.filled(); !st.done || !st.gap {
		t.Errorf("%+v, want a gap", st)
	}
}

// The device clock follows the segments, so that a later local change counts as later.
func TestFillMovesTheClock(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	ahead := hlcAt(time.Now().Add(2*time.Minute), 7)
	raw := c.w.craft(craft{scope: core, seq: 1, ops: []op.Op{memberOp("m1", ahead, 1)}})
	c.mem.Put(c.path(1), raw)
	path, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, map[string]segment.Frontier{c.w.dev.ID: {Seq: 1, Hash: ptrTo(wire.Hash(raw))}})
	c.a.startsAgainFrom(path)
	if c.a.fill(); !c.a.hasMember(1) {
		t.Fatal("not filled")
	}
	if got := c.a.text(`SELECT hlc FROM sync_device`); got < ahead {
		t.Errorf("clock at %s, want at least %s", got, ahead)
	}
}

// A device without own segments of the scope owes the snapshot as well.
func TestFillWithoutAnOwnStream(t *testing.T) {
	t.Parallel()
	_, _, b, _ := startedLacking(t)
	if n := b.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ?`, b.dev.ID, core); n != 0 {
		t.Fatal("b has a stream already")
	}
	if b.fill(); !b.owed() {
		t.Fatal("no snapshot owed")
	}
	b.restart()
	b.sync()
	if own := b.snapshotsBy(core, b.dev.ID); len(own) != 1 || b.owed() || b.floor() != hlcOf(t, own[0]) {
		t.Errorf("snapshots %v, owed %v, floor %q", own, b.owed(), b.floor())
	}
	b.member(4, "Dora", "D")
	if b.sync(); b.count(`SELECT seq FROM sync_streams WHERE device_id = ? AND scope = ?`, b.dev.ID, core) != 1 {
		t.Error("the first own segment is not segment 1")
	}
}

// A final erasure that is taken later is listed like a received one, with the device that
// wrote it. One the base held already is not listed once more.
func TestFillListsErasures(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	gone := a.former(2, "Musterfrau")
	syncAll(a, b)
	old := a.stateNow()
	a.erase(gone, "Musterfrau")
	later := a.member(7, "With", "TheErasure")
	syncAll(a, b)

	b.startsFromState(a, old)
	b.exec(`DELETE FROM sync_purge_list`)
	if b.sync(); b.named("Musterfrau") != 0 || !b.hasMember(7) {
		t.Fatal("the erasure is still missing")
	}
	e := findPurge(purgeListOf(t, b), "members", gone)
	if e == nil || e.Source != replica.PurgeSourceOp || e.Author != a.dev.ID || !e.RowKnown {
		t.Errorf("listed %+v", e)
	}
	converged(t, []db.Scope{core}, a, b)
	if n := b.count(`SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Musterfrau%'`); n != 0 {
		t.Errorf("%d erased values in the history", n)
	}

	// The base has the erasure, but lacks another change of the same segment.
	now := a.stateNow()
	now.Rows = slices.DeleteFunc(now.Rows, func(r replica.Row) bool { return r.PK["id"] == later.ID })
	b.startsFromState(a, now)
	b.exec(`DELETE FROM sync_purge_list`)
	if b.sync(); !b.hasMember(7) {
		t.Fatal("member 7 is still missing")
	}
	if list := purgeListOf(t, b); len(list) != 0 {
		t.Errorf("listed again: %+v", list)
	}
}
