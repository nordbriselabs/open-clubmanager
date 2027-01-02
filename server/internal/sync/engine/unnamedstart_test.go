package engine

import (
	"fmt"
	"maps"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover the start of a scope the checkpoint does not name beside
// snapshots that lack changes (ADR 0015, sections 2 and 3, issue #998), and that a complete
// candidate is preferred to an older open one.

// unnamed admits a new device without a checkpoint entry for any scope, like one that joined
// before there were checkpoints.
func (n *node) unnamed() *node {
	n.t.Helper()
	e := newNode(n.t, "new", n.tr)
	n.admitPinned(e, acl.RoleBoard, nil)
	e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
	e.exec(`DELETE FROM sync_checkpoint_floors`)
	return e
}

// refuses checks that a new device without an entry does not start, with a warning that
// names path and other.
func (c *voidClub) refuses(path, other string, author, otherAuthor *node, open ...OpenSegment) {
	c.t.Helper()
	e := c.a.unnamed()
	for range 2 {
		e.wantContradiction(e.sync(), path, other, author, otherAuthor, open...)
	}
}

// wantBase checks that the member data of e started from path without a deviation and holds
// these members of w.
func (c *voidClub) wantBase(e *node, rep *Report, path string, members ...int) {
	c.t.Helper()
	if len(rep.Starts)+len(rep.Incomplete) != 0 || e.coreBase() != path {
		c.t.Fatalf("starts %+v, incomplete %v, from %q, want %q", rep.Starts, rep.Incomplete, e.coreBase(), path)
	}
	for _, m := range members {
		if !e.has(fmt.Sprintf("m%d", m)) {
			c.t.Errorf("member %d is missing", m)
		}
	}
}

// The first snapshot is gone and the incomplete one is the oldest. All segments are there, so
// it is loaded together with what it lacks.
func TestUnnamedStartFromAnIncompleteSnapshot(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, _ := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	e := a.unnamed()
	rep := e.sync()
	e.wantComplete(rep, stale)
	wantNotice(t, rep, BaseNotice{Scope: core, Path: stale, Author: a.dev.ID, Completed: true})
	syncAll(a, b, e)
	converged(t, []db.Scope{core}, a, b, e)
}

// If that fails, nothing of the scope is loaded, and the next sync starts over.
func TestUnnamedStartInOneStep(t *testing.T) {
	t.Parallel()
	mem, a, _, stale, _ := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	e := a.unnamed()
	e.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_history BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	if e.coreBase() != "" || e.count(`SELECT COUNT(*) FROM members`) != 0 {
		t.Fatal("the snapshot was loaded without the changes")
	}
	e.exec(`DROP TRIGGER test_stop`)
	e.wantComplete(e.sync(), stale)
}

// A segment with a change the oldest snapshot lacks is gone as well. Its author wrote the
// corrected one, which holds the change.
func TestUnnamedStartFromTheCorrectedOne(t *testing.T) {
	t.Parallel()
	mem, a, _, _, good := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	removeAll(t, mem, a.dev.ID, 2, 2)
	e := a.unnamed()
	rep := e.sync()
	if len(rep.Starts) != 0 || e.coreBase() != good || !e.hasMember(2) {
		t.Fatalf("starts %+v, from %q, want %q, member 2 %v", rep.Starts, e.coreBase(), good, e.hasMember(2))
	}
	wantNotice(t, rep, BaseNotice{Scope: core, Path: good, Author: a.dev.ID, MayLack: true,
		Open: []OpenSegment{{Device: a.dev.ID, Seq: 2, Reason: OpenMissing}}})
}

// All candidates are open. The oldest is used if nothing contradicts it.
func TestUnnamedStartFromAnOpenSnapshot(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	oldest := c.seals(c.r, 1, 2, lacks(3))
	c.seals(c.a, 2, 3, nil)
	c.remove(c.path(1))
	e := c.a.unnamed()
	rep := e.sync()
	c.wantBase(e, rep, oldest, 1, 2, 3)
	wantNotice(t, rep, BaseNotice{Scope: core, Path: oldest, Author: c.r.dev.ID, MayLack: true, Open: []OpenSegment{c.missing(1)}})
}

// A snapshot of another author holds what the oldest lacks. Nobody can tell which one is
// wrong, so the scope does not start, and both are named.
func TestUnnamedStartBetweenContradictingOnes(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	x := c.seals(c.r, 1, 3, lacks(2))
	good := c.seals(c.a, 2, 3, nil)
	c.remove(c.path(2))
	c.refuses(x, good, c.r, c.a, c.missing(2))
}

// G0 is from before a restore, and X by the same author names a later segment and lacks what
// G0 holds. So G0 is replaced, but X is no start either.
func TestUnnamedStartWithAReplacedOneByTheSameAuthor(t *testing.T) {
	t.Parallel()
	c := openClub(t, 4)
	g0 := c.seals(c.a, 1, 2, lacks(3, 4))
	x := c.seals(c.a, 2, 4, lacks(2, 3, 4))
	c.remove(c.path(2))
	c.remove(c.path(3))
	c.refuses(x, g0, c.a, c.a, c.missing(3))
}

// S0 of a holds change 2, whose segment is gone. P of r covers S0 and lacks it. G of a does
// not cover P. S0 is replaced by G and no start, but P is compared with it all the same.
func TestUnnamedStartComparesWithAReplacedOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	s0 := c.seals(c.a, 1, 2, lacks(3))
	p := c.seals(c.r, 2, 3, lacks(2))
	c.a.member(50, "Later", "A")
	c.a.sync()
	at := c.a.frontiers(core)
	at[c.w.dev.ID] = c.at(2)[c.w.dev.ID]
	c.a.sealSnapshot(core, hlcAt(time.Now().Add(3*time.Second), 3), lacks(3), at)
	c.remove(c.path(2))
	c.refuses(p, s0, c.r, c.a, c.missing(2))
}

// A replaced one holds a change whose segment is gone, and the oldest of the rest does not
// cover it, so nobody compares the two. The one that replaced it is used.
func TestUnnamedStartUsesNoneThatDoesNotCoverAReplacedOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	c.a.member(50, "Of", "A")
	c.a.sync()
	c.noneBy(c.a)
	at := func(seq int) map[string]segment.Frontier {
		out := maps.Clone(c.a.frontiers(core))
		out[c.w.dev.ID] = c.at(seq)[c.w.dev.ID]
		return out
	}
	hlc := func(after int) string { return hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0) }
	c.a.sealSnapshot(core, hlc(1), lacks(3), at(2))
	c.seals(c.r, 2, 3, lacks(2))
	n, _ := c.a.sealSnapshot(core, hlc(3), lacks(3), at(2))
	c.remove(c.path(2))
	e := c.a.unnamed()
	c.wantBase(e, e.sync(), n, 1, 2, 3)
}

// A file that cannot be read for a while loads nothing. The next sync starts over.
func TestUnnamedStartWaitsForAnUnreadableFile(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	oldest := c.seals(c.r, 1, 2, lacks(3))
	later := c.seals(c.a, 2, 3, nil)
	c.remove(c.path(1))
	e := c.a.unnamed()
	e.refresh()
	e.eng.Tr = &failingGet{Transport: c.mem, path: later}
	if _, err := e.eng.Sync(ctx); err == nil || e.coreBase() != "" {
		t.Fatalf("sync: %v, from %q", err, e.coreBase())
	}
	e.eng.Tr = c.mem
	c.wantBase(e, e.sync(), oldest, 1, 2, 3)
}

// The only snapshot is known to lack a change whose segment is gone since. The scope waits for
// the file, without a warning.
func TestUnnamedStartWithoutTheSegmentOfAKnownLack(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	x := c.seals(c.r, 1, 3, lacks(2))
	e := c.a.unnamed()
	e.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	e.exec(`DROP TRIGGER test_stop`)
	putBack := c.remove(c.path(2))
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
	putBack()
	c.wantBase(e, e.sync(), x, 1, 2, 3)
}

// remembers lets e check the snapshots at paths, as an earlier sync that did not get far.
func (n *node) remembers(paths ...string) {
	n.t.Helper()
	n.refresh()
	for _, path := range paths {
		if got := n.complete(n.validSnapshot(path)); !got.final() {
			n.t.Fatalf("%s is %+v", path, got)
		}
	}
}

// A of a is replaced by A2, and B of r does not get to the position of A. B names a position
// that does not count, as the device of that stream did not sign the file, or as it does not
// lead to the cutoff of a removed device. Nobody has to get there, so A2 is used.
func TestUnnamedStartPastAForeignPosition(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"signature", "cutoff"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c := openClub(t, 3)
			z := newNode(t, "z", c.mem)
			c.a.admit(z, acl.RoleBoard)
			z.sync()
			foreign := c.at(1)
			foreign[z.dev.ID] = segment.Frontier{Seq: 1, Hash: ptrTo(wire.Hash([]byte("made up")))}
			if kind == "signature" {
				c.mem.Put(layout.SegmentPath(z.dev.ID, core, 1), []byte("made up"))
			} else {
				for i := range 2 {
					z.member(50+i, "Of", "Z")
					z.sync()
				}
				c.a.sync()
				if at := c.a.frontiers(core)[z.dev.ID]; at.Seq != 2 {
					t.Fatalf("z stands at %+v", at)
				}
				if _, err := c.a.club.Revoke(ctx, z.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
				c.remove(layout.SegmentPath(z.dev.ID, core, 1))
			}
			syncAll(c.a, c.r)
			c.noneBy(c.a, c.r, z)
			hlc := func(after int) string { return hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0) }
			// Those of a do not name the stream of z, as if a had not read it yet.
			c.a.sealSnapshot(core, hlc(1), nil, c.at(3))
			c.r.sealSnapshot(core, hlc(2), lacks(2, 3), foreign)
			a2, _ := c.a.sealSnapshot(core, hlc(3), nil, c.at(3))
			c.remove(c.path(2))
			e := c.a.unnamed()
			c.wantBase(e, e.sync(), a2, 1, 2, 3)
		})
	}
}

// The oldest snapshot is known to lack a change whose segment is gone, and names a later
// segment that is gone too. Another one stops before that, so it is no start: nothing would say
// that a change is missing.
func TestUnnamedStartUsesNoneThatStopsBeforeAPassedOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	x := c.seals(c.a, 1, 3, lacks(2))
	c.seals(c.r, 2, 1, lacks(2, 3))
	e := c.a.unnamed()
	e.remembers(x)
	for seq := 1; seq <= 3; seq++ {
		c.remove(c.path(seq))
	}
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
}

// A snapshot that covers the oldest one lacks a change whose segment cannot be read now.
// Nothing is known then, so the scope waits without a warning.
func TestUnnamedStartWaitsForAnUnreadableSegment(t *testing.T) {
	t.Parallel()
	c := openClub(t, 4)
	oldest := c.seals(c.a, 1, 3, lacks(4))
	c.seals(c.r, 2, 4, lacks(2))
	c.remove(c.path(1))
	e := c.a.unnamed()
	// The first attempt finds what the other one lacks, and then fails.
	e.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	e.exec(`DROP TRIGGER test_stop`)
	e.eng.Tr = &failingGet{Transport: c.mem, path: c.path(2)}
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
	e.eng.Tr = c.mem
	c.wantBase(e, e.sync(), oldest, 1, 2, 3, 4)
}

// The oldest one is open. A later one is remembered to lack a single change, which is there.
// So it can be completed, although a segment below it is gone that it holds.
func TestUnnamedStartFromOneRememberedToLack(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	c.seals(c.a, 1, 1, lacks(1, 2, 3))
	x2 := c.seals(c.r, 2, 3, lacks(2))
	e := c.a.unnamed()
	e.remembers(x2)
	c.remove(c.path(1))
	c.wantBase(e, e.sync(), x2, 1, 2, 3)
}

// twoOfA lets a write two segments with a member each that r does not receive, and returns
// their positions and the ids of the members.
func (c *voidClub) twoOfA() (at [2]segment.Frontier, ids [2]string) {
	c.t.Helper()
	for i := range at {
		ids[i] = c.a.member(50+i, "Of", "A").ID
		c.a.sync()
		if at[i] = c.a.frontiers(core)[c.a.dev.ID]; at[i].Seq != uint64(i+1) {
			c.t.Fatalf("a stands at %+v", at[i])
		}
	}
	c.noneBy(c.a)
	return at, ids
}

// sealsAt lets n write a snapshot that names segment seq of w and the position of a.
func (c *voidClub) sealsAt(n *node, after, seq int, ofA segment.Frontier, edit func(*replica.Snapshot)) string {
	c.t.Helper()
	at := c.at(seq)
	at[c.a.dev.ID] = ofA
	path, _ := n.sealSnapshot(core, hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0), edit, at)
	return path
}

// r and a each wrote a new snapshot before they had read the last segment of the other one.
// Those of a stop before the missing segment, so they lack nothing, but are no start. Nobody
// has to cover them: that of r gets to their positions by the segments in the folder.
func TestUnnamedStartBesideAReplacedCompleteOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	ofA, ids := c.twoOfA()
	c.seals(c.r, 1, 3, nil)
	c.sealsAt(c.a, 2, 2, ofA[0], func(s *replica.Snapshot) {
		lacks(3)(s)
		without(ids[1])(s)
	})
	x2 := c.seals(c.r, 3, 3, nil)
	c.sealsAt(c.a, 4, 2, ofA[1], lacks(3))
	c.remove(c.path(3))
	e := c.a.unnamed()
	rep := e.sync()
	c.wantBase(e, rep, x2, 1, 2, 3)
	wantNotice(t, rep, BaseNotice{Scope: core, Path: x2, Author: c.r.dev.ID, MayLack: true, Open: []OpenSegment{c.missing(3)}})
	if !e.has(ids[0]) || !e.has(ids[1]) {
		t.Error("a change of a is missing")
	}
}

// The author of the oldest one, which is open, replaced it by a complete one. That one does
// not get to the position of a complete one of a in between, whose segment is gone. So none is
// used, until one gets to all of them.
func TestUnnamedStartWaitsForOneThatReachesAll(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	ofA, ids := c.twoOfA()
	c.seals(c.r, 1, 3, nil)
	between := c.sealsAt(c.a, 2, 2, ofA[1], lacks(3))
	complete := c.seals(c.r, 3, 3, nil)
	e := c.a.unnamed()
	e.believesComplete(between)
	e.believesComplete(complete)
	c.remove(c.path(3))
	c.remove(layout.SegmentPath(c.a.dev.ID, core, 1))
	c.remove(layout.SegmentPath(c.a.dev.ID, core, 2))
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
	all := c.sealsAt(c.a, 4, 3, ofA[1], nil)
	c.wantBase(e, e.sync(), all, 1, 2, 3)
	if !e.has(ids[0]) || !e.has(ids[1]) {
		t.Error("a change of a is missing")
	}
}

// searchingStarts are the ways to start that search for a snapshot, with the same choice.
var searchingStarts = map[string]func(c *voidClub) *node{
	"without an entry": func(c *voidClub) *node { return c.a.unnamed() },
	"streams":          func(c *voidClub) *node { return c.searches() },
	"replacement": func(c *voidClub) *node {
		named, _ := c.a.sealSnapshot(core, hlcAt(time.Now().Add(-time.Minute), 0), nil, map[string]segment.Frontier{})
		e := c.a.pins(named)
		c.remove(named)
		c.r.refresh() // a replacement names an ACL version from here on
		return e
	},
}

// searching runs check for each of them.
func searching(t *testing.T, check func(t *testing.T, start func(c *voidClub) *node)) {
	for name, start := range searchingStarts {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			check(t, start)
		})
	}
}

// wantFrom checks that e started the member data from path. A replacement is reported as
// such, and nothing else is.
func (c *voidClub) wantFrom(e *node, path string) {
	c.t.Helper()
	rep := e.sync()
	if e.coreBase() != path || len(rep.Starts) > 1 {
		c.t.Fatalf("from %q, want %q, starts %+v", e.coreBase(), path, rep.Starts)
	}
	if len(rep.Starts) == 1 {
		wantStarts(c.t, rep, ScopeStart{Scope: core, Reason: StartPinnedMissing, Replacement: path})
	}
}

// The oldest snapshot is open, and a later one is known to be complete. That one is used.
func TestSearchPrefersACompleteOne(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 3)
		e := start(c)
		c.seals(c.r, 1, 2, lacks(3))
		complete := c.seals(c.a, 2, 3, nil)
		c.remove(c.path(1))
		e.believesComplete(complete)
		c.wantFrom(e, complete)
		if !e.has("m1") || !e.has("m3") {
			t.Error("a change is missing")
		}
	})
}

// The complete one stops before a change only the open one still holds: its segment is gone.
// Nothing else would say so, as it was the last one of its stream.
func TestSearchKeepsWhatOnlyTheOpenOneHolds(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 3)
		e := start(c)
		open := c.seals(c.r, 1, 3, nil)
		c.seals(c.a, 2, 2, lacks(3))
		c.remove(c.path(3))
		c.wantFrom(e, open)
		if !e.has("m3") {
			t.Error("the change is missing")
		}
	})
}

// A complete one that does not get to the position of the open one holds a change of a whose
// segment is gone. A later complete one lacks that change and covers only the open one. It is
// not used, as nothing would say that the change is missing.
func TestSearchKeepsWhatASkippedCompleteOneHolds(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 3)
		m := c.a.member(50, "Of", "A")
		c.a.sync()
		ofA := c.a.frontiers(core)[c.a.dev.ID]
		if ofA.Seq != 1 {
			t.Fatalf("a stands at %+v", ofA)
		}
		c.noneBy(c.a)
		e := start(c)
		open := c.seals(c.a, 1, 3, without(m.ID))
		at := c.at(2)
		at[c.a.dev.ID] = ofA
		skipped, _ := c.a.sealSnapshot(core, hlcAt(time.Now().Add(2*time.Second), 0), lacks(3), at)
		later := c.seals(c.r, 3, 3, nil) // r has not received the change of a
		e.believesComplete(skipped)
		e.believesComplete(later)
		c.remove(c.path(3))
		c.remove(layout.SegmentPath(c.a.dev.ID, core, 1))
		rep := e.sync()
		if e.coreBase() != open || len(rep.Bases) != 1 || !rep.Bases[0].MayLack {
			t.Errorf("from %q, want %q, notices %+v", e.coreBase(), open, rep.Bases)
		}
	})
}

// A later open one holds a change whose segment is gone. A complete one after that lacks it
// and is not used: nothing would say that the change is missing.
func TestSearchKeepsTheNoticeBesideALaterOpenOne(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 3)
		e := start(c)
		oldest := c.seals(c.r, 1, 2, lacks(3))
		c.seals(c.a, 2, 3, nil)
		e.believesComplete(c.seals(c.a, 3, 2, lacks(3)))
		c.remove(c.path(1))
		c.remove(c.path(3))
		rep := e.sync()
		if e.coreBase() != oldest || len(rep.Bases) != 1 || !rep.Bases[0].MayLack {
			t.Errorf("from %q, want %q, notices %+v", e.coreBase(), oldest, rep.Bases)
		}
	})
}

// So it is if the one that holds the change is older and could not be used, as it is known to
// lack another one whose segment is gone.
func TestSearchKeepsTheNoticeBesideAnUnusableOne(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"streams", "replacement"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := openClub(t, 3)
			e := searchingStarts[name](c)
			unusable := c.seals(c.a, 1, 3, lacks(2))
			open := c.seals(c.r, 2, 2, lacks(3))
			e.remembers(unusable)
			e.believesComplete(c.seals(c.a, 3, 2, lacks(3)))
			for seq := 1; seq <= 3; seq++ {
				c.remove(c.path(seq))
			}
			rep := e.sync()
			if e.coreBase() != open || len(rep.Bases) != 1 || !rep.Bases[0].MayLack {
				t.Errorf("from %q, want %q, notices %+v, starts %+v", e.coreBase(), open, rep.Bases, rep.Starts)
			}
		})
	}
}

// The oldest one names a segment the device of the stream did not sign, and holds its change.
// Only the author of the snapshot vouches for that. An honest one is used instead.
func TestSearchPrefersACompleteOneToAnUnsignedSegment(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 2)
		e := start(c)
		made := []byte("not signed by w")
		c.mem.Put(layout.SegmentPath(c.w.dev.ID, core, 3), made)
		c.r.sealSnapshot(core, hlcAt(time.Now().Add(time.Second), 0), func(s *replica.Snapshot) { renamed("Mallory", "0000019a1b2c-0100")(s) },
			map[string]segment.Frontier{c.w.dev.ID: {Seq: 3, Hash: ptrTo(wire.Hash(made))}})
		honest := c.seals(c.a, 2, 2, nil)
		e.sync()
		if e.coreBase() != honest || e.named("Mallory") != 0 {
			t.Errorf("from %q, want %q", e.coreBase(), honest)
		}
	})
}

// The complete one differs from an older one it covers, so it is no better than the open one
// that was accepted. Without an entry nothing starts then.
func TestSearchPrefersNoneThatIsContradicted(t *testing.T) {
	t.Parallel()
	searching(t, func(t *testing.T, start func(c *voidClub) *node) {
		c := openClub(t, 3)
		e := start(c)
		open := c.seals(c.r, 1, 2, lacks(3))
		complete := c.seals(c.a, 2, 3, lacks(1))
		c.remove(c.path(1))
		e.believesComplete(complete)
		rep := e.sync()
		if len(rep.Starts) != 1 || !rep.Starts[0].warns() || e.coreBase() != "" {
			t.Errorf("starts %+v, from %q; %q and %q differ", rep.Starts, e.coreBase(), open, complete)
		}
	})
}

// With many old snapshots over one missing segment, each is read, but no segment for each.
func TestUnnamedStartReadsNoSegmentForEachSnapshot(t *testing.T) {
	t.Parallel()
	const n = 8
	c := openClub(t, n+1)
	for seq := 1; seq <= n; seq++ {
		above := make([]int, 0, n)
		for s := seq + 1; s <= n+1; s++ {
			above = append(above, s)
		}
		c.seals(c.a, seq, seq, lacks(above...))
	}
	last := c.seals(c.a, n+1, n+1, nil)
	c.remove(c.path(1))
	e := c.a.unnamed()
	e.refresh()
	reads := &folderReads{Transport: e.eng.Tr}
	e.eng.Tr = reads
	rep, err := e.eng.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.wantBase(e, rep, last, 1, n+1)
	t.Logf("%d snapshots and %d segments read", reads.snapshots, reads.segments)
	if reads.snapshots > 6*n+20 || reads.segments > 6*n+20 {
		t.Errorf("%d snapshots and %d segments read for %d old snapshots", reads.snapshots, reads.segments, n)
	}
}
