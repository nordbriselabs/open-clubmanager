package engine

import (
	"database/sql"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover what a snapshot that lacks changes, or may lack some, must
// not be used for (ADR 0015, sections 1 and 3, issue #997).

// without returns a change of a snapshot that leaves out the member with the given id.
func without(id string) func(*replica.Snapshot) {
	return func(s *replica.Snapshot) {
		s.Rows = slices.DeleteFunc(s.Rows, func(r replica.Row) bool { return r.PK["id"] == id })
	}
}

// A file that cannot be read for a while does not end the comparison with the only older
// snapshot: otherwise the device would start from made-up values for good.
func TestStartWaitsForAnUnreadableSegment(t *testing.T) {
	t.Parallel()
	t.Run("one with a change", func(t *testing.T) {
		t.Parallel()
		mem, a, b, stale, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		mustDelete(t, mem, good)
		forged := b.writeSnapshot(core, 1, rename("Bert", "Mallory"))
		c := a.pins(forged.path)
		c.wantContradiction(c.sync(), forged.path, stale, b, a)
		c.eng.Tr = &failingGet{Transport: mem, path: layout.SegmentPath(a.dev.ID, core, 2)}
		wantIncomplete(t, c, c.sync(), ScopeStart{Reason: StartReplayUnverified})
		c.eng.Tr = mem
		c.wantContradiction(c.sync(), forged.path, stale, b, a)
	})
	t.Run("one that leads to the cutoff", func(t *testing.T) {
		t.Parallel()
		c := newVoidClub(t, acl.RoleBoard)
		c.write("cc")
		gappy, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, c.at(2)) // r has none of it yet
		c.r.sync()
		forged, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 2), rename("X", "Mallory"), c.at(2))
		c.write("c")
		c.a.sync()
		c.remove(c.a.initialSnapshot(core))
		e := c.a.pins(forged)
		e.wantContradiction(e.sync(), forged, gappy, c.r, c.r)
		c.removeW()
		e.eng.Tr = &failingGet{Transport: c.mem, path: c.path(3)}
		wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
		e.eng.Tr = c.mem
		e.wantContradiction(e.sync(), forged, gappy, c.r, c.r)
	})
}

// What keeps a snapshot from being used is looked at anew each time: the file may be gone
// now and unreadable later.
func TestCompletenessBlockedByAFile(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cc")
	b := c.sealed(c.r, c.at(2)) // r has none of it yet
	c.write("c")
	c.a.sync()
	c.a.wantCheck(b, snapLacking, []uint64{1, 2}, nil)
	c.removeW()
	putBack := func() {}
	for i, missing := range []bool{true, false, true, false} {
		if missing {
			putBack = c.remove(c.path(3))
			c.a.eng.Tr = c.mem
		} else {
			putBack()
			c.a.eng.Tr = &failingGet{Transport: c.mem, path: c.path(3)}
		}
		found := c.a.complete(b)
		done := c.a.eng.withKeys()
		_, _, gone, err := c.a.eng.completedState(ctx, c.a.club.Chain(), core, b, found)
		done()
		if err != nil || gone == nil || gone.ref.seq != 3 || gone.unread == missing {
			t.Fatalf("look %d: waits for %+v, %v; missing %v", i+1, gone, err, missing)
		}
	}
	c.a.eng.Tr = c.mem
	c.a.wantCheck(b, snapLacking, []uint64{1, 2}, nil)
}

// The device completes the base it starts from, but the file of it lacks the changes still.
// So no other snapshot is measured by it: an honest one would count as wrong, and one that
// lacks the same as proven.
func TestLackingBaseProvesNothing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, below string
		first       bool // the first snapshot is there at the start
		unread      bool // segment 1 cannot be read at the start
		accepted    string
	}{
		{"over a void segment", "cvcc", true, false, baseProven},
		{"with a segment that could not be read", "ccc", false, true, baseAccepted},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newVoidClub(t, acl.RoleBoard)
			c.write(tc.below)
			c.r.sync()
			n := len(c.hashes)
			gappy, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), without("m3"), c.at(n))
			if !tc.first {
				c.remove(c.a.initialSnapshot(core))
			}
			e := c.a.pins(gappy)
			if tc.unread {
				e.eng.Tr = &failingGet{Transport: c.mem, path: c.path(1)}
			}
			rep := e.sync()
			if got := e.text(`SELECT accepted FROM sync_scopes WHERE scope = 'members.core'`); got != tc.accepted || e.coreBase() != gappy || !e.has("m3") || len(rep.Bases) != 1 {
				t.Fatalf("from %q (%s), starts %+v, notices %+v", e.coreBase(), got, rep.Starts, rep.Bases)
			}
			if tc.first {
				c.remove(c.a.initialSnapshot(core))
			}
			e.eng.Tr = c.mem
			c.write("vc")
			syncAll(e, c.r)
			// The complete ones written since would give a real proof.
			for _, d := range []*node{e, c.r} {
				for _, p := range d.snapshotsBy(core, d.dev.ID) {
					if p != gappy {
						c.remove(p)
					}
				}
			}
			for i, mutate := range []func(*replica.Snapshot){nil, without("m3")} {
				if got := c.voidSnapshot(e, i+1, mutate, c.at(n+2)); got != snapUnchecked {
					t.Errorf("lacks the change %v: issue %d, want unchecked", mutate != nil, got)
				}
			}
		})
	}
}

// What was proven by a base before it was found to lack changes is looked at again.
func TestLackingBaseDropsProof(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	c.r.sync()
	c.remove(c.a.initialSnapshot(core))
	gappy, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), without("m3"), c.at(3))
	e := c.a.pins(gappy)
	e.neverFills()
	e.believesComplete(gappy)
	e.sync()
	e.exec(`DELETE FROM sync_snapshot_verdicts`)
	c.write("vc")
	syncAll(e, c.r)
	later, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 2), without("m3"), c.at(5))
	if got := e.issueNow(later); got != snapOK {
		t.Fatalf("issue %d, want used: nothing was tested", got)
	}
	e.wantCheck(e.validSnapshot(gappy), snapLacking, []uint64{3}, nil)
	if got := e.issueNow(later); got != snapUnchecked {
		t.Errorf("issue %d, want unchecked", got)
	}
}

// A snapshot that names another branch of a removed device's stream than the one that
// leads to its cutoff is not complete, also if it follows from the first snapshot.
func TestStartFromAForkBelowTheCutoff(t *testing.T) {
	t.Parallel()
	for _, missing := range []bool{false, true} {
		c := newVoidClub(t, acl.RoleBoard)
		c.write("ccc")
		c.a.sync()
		c.w.take(c.path(2))
		fork := c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forked", hlcAt(time.Now(), 9), 99)}})
		c.mem.Put(c.path(2), fork)
		c.r.sync()
		path, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash(fork))}})
		c.removeW()
		want := OpenSegment{Device: c.w.dev.ID, Seq: 2, Reason: OpenCutoff}
		if missing {
			c.remove(c.path(3))
			want = OpenSegment{Device: c.w.dev.ID, Seq: 3, Reason: OpenMissing}
		}
		e := c.a.pins(path)
		rep := e.sync()
		if e.coreBase() != path {
			t.Fatalf("from %q, starts %+v", e.coreBase(), rep.Starts)
		}
		wantNotice(t, rep, BaseNotice{Scope: core, Path: path, Author: c.r.dev.ID, MayLack: true, Open: []OpenSegment{want}})
	}
}

// If the access list changed since the base was checked, the changes it lacks may not
// count any more: then the base is not loaded either.
func TestLoadCompletedBaseAfterAnACLChange(t *testing.T) {
	t.Parallel()
	_, a, _, stale, _ := corrected(t)
	c := a.pins(stale)
	b := c.validSnapshot(stale)
	done, err := c.eng.complete(ctx, c.club.Chain(), core, b)
	if err != nil || len(done.added) != 2 {
		t.Fatalf("completed with %+v, %v", done, err)
	}
	head := b.head
	b.head = "an older version"
	load := func() error {
		return c.eng.inTx(ctx, func(tx *sql.Tx) error { return c.eng.loadBase(ctx, tx, core, b) })
	}
	if err := load(); !errors.As(err, new(errGapLost)) {
		t.Errorf("loaded under another version: %v", err)
	}
	for _, table := range []string{"sync_scopes", "sync_streams", "sync_history", "sync_field_clock", "members"} {
		if n := c.count(`SELECT COUNT(*) FROM ` + table); n != 0 {
			t.Errorf("%d rows left in %s", n, table)
		}
	}
	b.head = head
	if err := load(); err != nil || !c.hasMember(3) {
		t.Errorf("under the same version: %v, member 3 %v", err, c.hasMember(3))
	}
}
