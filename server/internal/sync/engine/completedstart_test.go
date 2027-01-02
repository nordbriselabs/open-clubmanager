package engine

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover a start by the checkpoint beside or from a snapshot that
// lacks changes (ADR 0015, sections 2 and 3, issue #997).

// pins admits a new device to the club of n with the snapshot at path pinned for the
// member data, before its first sync.
func (n *node) pins(path string) *node {
	n.t.Helper()
	c := newNode(n.t, "new", n.tr)
	n.admitPinned(c, acl.RoleBoard, pinSnapshot(n.t, n.tr, n.validSnapshot(path), nil))
	return c
}

// believesComplete lets n take the snapshot at path as it is, like an app version from
// before #997: it has the check of its own segments behind it and found nothing missing.
func (n *node) believesComplete(path string) {
	n.t.Helper()
	n.refresh()
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	tx, err := n.conn.BeginTx(ctx, nil)
	if err != nil {
		n.t.Fatal(err)
	}
	defer tx.Rollback()
	if err := rememberComplete(ctx, tx, n.club.Head(), core, path, wire.Hash(raw)); err != nil {
		n.t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		n.t.Fatal(err)
	}
}

// wantComplete checks that n, with the sync rep, started the member data from path with
// members 1 to 3 and without a deviation, and that nothing was left for fillBelow.
func (n *node) wantComplete(rep *Report, path string) {
	n.t.Helper()
	if len(rep.Starts) != 0 || rep.Filled != 0 {
		n.t.Errorf("starts %+v, %d segments filled afterwards", rep.Starts, rep.Filled)
	}
	wantStarted(n.t, n, rep, path)
}

// wantNotice checks that rep reports exactly want about the base of the member data.
func wantNotice(t *testing.T, rep *Report, want ...BaseNotice) {
	t.Helper()
	if !reflect.DeepEqual(rep.Bases, want) {
		t.Errorf("notices %+v, want %+v", rep.Bases, want)
	}
}

// wantContradiction checks that the member data of n did not start, with a warning that
// names both snapshots and the segments open below them.
func (n *node) wantContradiction(rep *Report, refused, older string, author, olderAuthor *node, open ...OpenSegment) {
	n.t.Helper()
	wantIncomplete(n.t, n, rep, ScopeStart{Reason: StartReplayDifferent, SecurityWarning: true, Author: author.dev.ID,
		Contradiction: &Contradiction{Path: refused, Author: author.dev.ID, BasePath: older, BaseAuthor: olderAuthor.dev.ID, Open: open}})
}

// The first snapshot of the club is gone and the incomplete one of an older app is the
// oldest. The corrected one is no contradiction to it, and lacks nothing itself.
func TestStartBesideAnIncompleteSnapshot(t *testing.T) {
	t.Parallel()
	mem, a, b, _, good := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	c := a.pins(good)
	rep := c.sync()
	c.wantComplete(rep, good)
	wantNotice(t, rep)
	syncAll(a, b, c)
	converged(t, []db.Scope{core}, a, b, c)
}

// An approving device with an old app named the incomplete snapshot. The new device starts
// from it with the changes of its segments, whether or not there is an older snapshot, and
// says so. The changes have their clocks and are in the history.
func TestStartFromAnIncompleteSnapshot(t *testing.T) {
	t.Parallel()
	for _, first := range []bool{true, false} {
		mem, a, b, stale, _ := corrected(t)
		if !first {
			mustDelete(t, mem, a.initialSnapshot(core))
		}
		c := a.pins(stale)
		rep := c.sync()
		c.wantComplete(rep, stale)
		wantNotice(t, rep, BaseNotice{Scope: core, Path: stale, Author: a.dev.ID, Completed: true})
		if n := c.count(`SELECT COUNT(DISTINCT seq) FROM sync_history WHERE device_id = ? AND scope = ?`, a.dev.ID, core); n != 2 {
			t.Errorf("first %v: %d segments in the history, want 2", first, n)
		}
		syncAll(a, b, c)
		converged(t, []db.Scope{core}, a, b, c)
	}
}

// Loading the snapshot and adding the changes is one transaction: if that fails, nothing of
// the scope is loaded, and the next sync starts over.
func TestStartFromAnIncompleteSnapshotInOneStep(t *testing.T) {
	t.Parallel()
	_, a, _, stale, _ := corrected(t)
	c := a.pins(stale)
	c.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_history BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	c.refresh()
	if _, err := c.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "stop") {
		t.Fatalf("sync: %v", err)
	}
	if c.coreBase() != "" || c.count(`SELECT COUNT(*) FROM members`) != 0 {
		t.Fatal("the snapshot was loaded without the changes")
	}
	c.exec(`DROP TRIGGER test_stop`)
	c.wantComplete(c.sync(), stale)
}

// A device that had started from the incomplete snapshot wrote one that lacks the same
// changes. Both say the same, and the new device still gets what both lack.
func TestStartFromTheSnapshotOfAFollower(t *testing.T) {
	t.Parallel()
	mem, a, _, stale, good := corrected(t)
	f := newNode(t, "f", a.tr)
	a.join(f, acl.RoleBoard)
	f.sync()
	mustDelete(t, mem, good)
	raw, err := mem.Get(ctx, stale)
	if err != nil {
		t.Fatal(err)
	}
	f.startsAgainFrom(stale)
	f.neverFills() // as an app version before #996
	f.staleSnapshot()
	own := f.newestOwn()
	mem.Put(stale, raw)
	c := f.pins(own)
	rep := c.sync()
	c.wantComplete(rep, own)
	wantNotice(t, rep, BaseNotice{Scope: core, Path: own, Author: f.dev.ID, Completed: true})
}

// A covered segment is missing. The device adds what it can read, and says what it could
// not check. Without another snapshot nothing contradicts that.
func TestStartFromAnIncompleteSnapshotWithAGap(t *testing.T) {
	t.Parallel()
	mem, a, _, stale, good := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	mustDelete(t, mem, good)
	c := a.pins(stale)
	putBack := removeAll(t, mem, a.dev.ID, 2, 2)
	rep := c.sync()
	wantNotice(t, rep, BaseNotice{Scope: core, Path: stale, Author: a.dev.ID, Completed: true, MayLack: true,
		Open: []OpenSegment{{Device: a.dev.ID, Seq: 2, Reason: OpenMissing}}})
	if len(rep.Starts) != 0 || c.coreBase() != stale || c.hasMember(2) || !c.hasMember(3) {
		t.Fatalf("starts %+v, from %q, member 2 %v, 3 %v", rep.Starts, c.coreBase(), c.hasMember(2), c.hasMember(3))
	}
	putBack()
	if c.sync(); !c.hasMember(2) {
		t.Error("the change is missing although its file is back")
	}
}

// A snapshot that is known to lack a change is not used once the segment is gone, neither
// as the pinned one nor to compare another one with.
func TestStartWithoutTheSegmentOfAKnownLack(t *testing.T) {
	t.Parallel()
	for _, pinned := range []bool{true, false} {
		mem, a, _, stale, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		path := good
		if pinned {
			path = stale
		}
		c := a.pins(path)
		// The first attempt finds the lack, and then fails.
		c.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
		c.refresh()
		if _, err := c.eng.Sync(ctx); err == nil {
			t.Fatal("sync went through")
		}
		c.exec(`DROP TRIGGER test_stop`)
		putBack := removeAll(t, mem, a.dev.ID, 3, 3)
		if pinned {
			wantIncomplete(t, c, c.sync(), ScopeStart{Reason: StartReplayUnverified})
			putBack()
		}
		rep := c.sync()
		if len(rep.Incomplete) != 0 || len(rep.Starts) != 0 || c.coreBase() != path || !c.hasMember(3) {
			t.Errorf("pinned %v: incomplete %v, starts %+v, from %q", pinned, rep.Incomplete, rep.Starts, c.coreBase())
		}
	}
}

// What no segment explains stays a contradiction, also beside an incomplete snapshot and
// if the made-up values are in the older one. The warning names both snapshots.
func TestStartContradictionNamesBoth(t *testing.T) {
	t.Parallel()
	t.Run("the pinned one is made up", func(t *testing.T) {
		t.Parallel()
		mem, a, b, stale, _ := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		forged := b.writeSnapshot(core, 1, rename("Bert", "Mallory"))
		c := a.pins(forged.path)
		c.wantContradiction(c.sync(), forged.path, stale, b, a)
	})
	t.Run("the incomplete one holds a made-up value too", func(t *testing.T) {
		t.Parallel()
		mem, a, b, stale, good := corrected(t)
		x := a.validSnapshot(stale)
		for _, p := range []string{a.initialSnapshot(core), stale} {
			mustDelete(t, mem, p)
		}
		forged, _ := b.sealSnapshot(core, x.hdr.HLC, func(s *replica.Snapshot) {
			*s = *x.state
			rename("Anna", "Mallory")(s)
		}, x.hdr.Streams)
		c := a.pins(good)
		c.wantContradiction(c.sync(), good, forged, a, b)
	})
	t.Run("back-dated without positions", func(t *testing.T) {
		t.Parallel()
		a, j := pinnedClub(t)
		b := newNode(t, "b", a.tr)
		a.admit(b, acl.RoleBoard)
		b.sync()
		good := a.writeSnapshot(core, 1, nil)
		forged, _ := b.sealSnapshot(core, hlcAt(time.Now().Add(-time.Hour), 0), rename("Erika", "Mallory"), map[string]segment.Frontier{})
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, good, nil))
		j.wantContradiction(j.sync(), good.path, forged, a, b)
	})
}

// A rebuild of a scope of the checkpoint from the incomplete snapshot adds the changes in
// its own transaction, and keeps those of the device itself.
func TestRebuildFromAnIncompletePinnedSnapshot(t *testing.T) {
	t.Parallel()
	_, a, b, stale, _ := corrected(t)
	c := a.pins(stale)
	c.sync()
	c.member(4, "Dora", "D")
	c.sync()
	cp, err := c.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer c.eng.withKeys()()
		rep := &Report{}
		if ok, err := c.eng.replaceBase(ctx, c.club.Chain(), cp, []db.Scope{core}, rep); err != nil || !ok || len(rep.Starts) != 0 {
			t.Fatalf("rebuilt %v, starts %+v: %v", ok, rep.Starts, err)
		}
	}()
	if c.coreBase() != stale {
		t.Errorf("rebuilt from %q", c.coreBase())
	}
	for m := 1; m <= 4; m++ {
		if !c.hasMember(m) {
			t.Errorf("member %d is missing after the rebuild", m)
		}
	}
	syncAll(a, b, c)
	converged(t, []db.Scope{core}, a, b, c)
}

// A segment that is remembered as invalid ends its stream, also while its file is gone:
// what lies above it is not added.
func TestCompletenessAboveARememberedInvalidSegment(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cxc")
	b := c.sealed(c.r, c.at(3))
	c.remove(c.path(2))
	c.a.wantCheck(b, snapLacking, []uint64{3}, []uint64{2})
	c.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) VALUES (?, 'another base', ?, 2)`, core, c.w.dev.ID)
	c.a.exec(`DELETE FROM sync_snapshot_verdicts`)
	c.a.restart()
	c.a.wantCheck(b, snapOpen, nil, []uint64{2})
}

// A final erasure among the changes added is listed with the author of its segment, not
// with that of the snapshot.
func TestStartListsAddedErasures(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	gone := a.former(2, "Musterfrau")
	syncAll(a, b)
	old := b.stateNow()
	a.erase(gone, "Musterfrau")
	syncAll(a, b)
	stale, _ := b.sealSnapshot(core, hlcAt(time.Now(), 1), func(s *replica.Snapshot) { *s = *old }, b.frontiers(core))
	c := a.pins(stale)
	rep := c.sync()
	if c.coreBase() != stale || rep.Filled != 0 || c.named("Musterfrau") != 0 {
		t.Fatalf("starts %+v, from %q, %d filled", rep.Starts, c.coreBase(), rep.Filled)
	}
	e := findPurge(purgeListOf(t, c), "members", gone)
	if e == nil || e.Source != replica.PurgeSourceOp || e.Author != a.dev.ID || !e.RowKnown {
		t.Errorf("listed %+v", e)
	}
	converged(t, []db.Scope{core}, a, c)
}

// A snapshot that was found complete does not stay so once a device is removed whose stream
// it names on another branch than the one that counts: that may hold what it lacks.
func TestCompletenessAfterARemoval(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	c.a.sync()
	good, err := c.mem.Get(ctx, c.path(2))
	if err != nil {
		t.Fatal(err)
	}
	fork := c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forked", hlcAt(time.Now(), 9), 99)}})
	back3 := removeAll(t, c.mem, c.w.dev.ID, 3, 3)
	c.mem.Put(layout.SegmentPath(c.w.dev.ID, core, 2), fork)
	c.r.sync()
	at := map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash(fork))}}
	forked := c.sealed(c.r, at)
	c.a.wantCheck(forked, snapComplete, nil, nil)

	c.mem.Put(c.path(2), good)
	back3()
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	c.a.refresh()
	if got := c.a.complete(forked); got.verdict != snapOpen {
		t.Errorf("%s after the removal, want open", got.verdict)
	}
	// Nor does another one count as complete because it follows from that one.
	if got := c.a.complete(c.sealed(c.r, at)); got.verdict != snapOpen {
		t.Errorf("a later one is %s, want open", got.verdict)
	}
	if n := slices.Compact(strings.Split(c.a.verdicts(), "; ")); len(n) != 1 {
		t.Errorf("stored %v", n)
	}
}
