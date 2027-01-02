package engine

import (
	"maps"
	"reflect"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// The tests of this file cover what the search for a base does after it passed over a
// candidate, and a rebuild beside open snapshots (ADR 0015, section 3, issue #997).

// searches admits a new device whose checkpoint names no snapshot of the member data.
func (c *voidClub) searches() *node {
	c.t.Helper()
	e := newNode(c.t, "new", c.mem)
	c.a.admitPinned(e, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		cp.Scopes[core] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
	})
	return e
}

// backDated lets r write a snapshot with a made-up value and the positions at, older than all
// others.
func (c *voidClub) backDated(at map[string]segment.Frontier) string {
	c.t.Helper()
	path, _ := c.r.sealSnapshot(core, hlcAt(time.Now().Add(-time.Hour), 0), rename("X", "Mallory"), at)
	return path
}

// noneBy removes the snapshots of the member data these nodes wrote on their own.
func (c *voidClub) noneBy(nodes ...*node) {
	c.t.Helper()
	for _, n := range nodes {
		for _, path := range n.snapshotsBy(core, n.dev.ID) {
			c.remove(path)
		}
	}
}

// spoil replaces segment seq of w by a file nobody can read.
func (c *voidClub) spoil(seq int) {
	c.mem.Put(c.path(seq), []byte("no segment"))
}

// differs is the contradiction between two snapshots with segment 1 of w missing.
func (c *voidClub) differs(path, other string, author, otherAuthor *node) Contradiction {
	return Contradiction{Path: path, Author: author.dev.ID, BasePath: other, BaseAuthor: otherAuthor.dev.ID, Open: []OpenSegment{c.missing(1)}}
}

// issueOf is what is reported of a candidate that contradicts another snapshot, if it is not
// the first deviation.
func issueOf(d Contradiction) ReplacementIssue {
	return ReplacementIssue{Path: d.Path, Reason: StartReplayDifferent, SecurityWarning: true, Author: d.Author, Contradiction: &d}
}

// a wrote F, which contradicts the back-dated X of r, and N later, so F is passed over. N holds
// the same values as F, and so contradicts X as well. Somebody who can only write to the
// folder must not hide that by making a segment between F and N unreadable.
func TestSearchRemembersWhatAPassedOneContradicts(t *testing.T) {
	t.Parallel()
	for _, spoiled := range []bool{false, true} {
		c := openClub(t, 5)
		x := c.backDated(map[string]segment.Frontier{})
		f := c.seals(c.a, 1, 2, lacks(3, 4, 5))
		n := c.seals(c.a, 2, 4, lacks(5))
		c.remove(c.path(1))
		passed := c.differs(f, x, c.a, c.r)
		want := ScopeStart{Reason: StartReplayUnverified, SecurityWarning: true,
			ReplacementIssues: []ReplacementIssue{issueOf(passed)}}
		if spoiled {
			c.spoil(3)
		} else {
			named := c.differs(n, x, c.a, c.r)
			want.Reason, want.Author, want.Contradiction = StartReplayDifferent, c.a.dev.ID, &named
		}
		e := c.searches()
		for range 2 {
			wantIncomplete(t, e, e.sync(), want)
		}
	}
}

// As above, in the search for a replacement of a named snapshot that is gone. X names
// segment 1 and is what F is replayed from.
func TestReplacementRemembersWhatAPassedOneContradicts(t *testing.T) {
	t.Parallel()
	c := openClub(t, 5)
	x := c.backDated(c.at(1))
	named := c.seals(c.a, 1, 2, lacks(3, 4, 5))
	e := c.a.pins(named) // a replacement names an ACL version from here on
	f := c.seals(c.a, 2, 2, lacks(3, 4, 5))
	n := c.seals(c.a, 3, 4, lacks(5))
	c.remove(named)
	c.remove(c.path(1))
	c.spoil(3)
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartPinnedMissing, SecurityWarning: true, ReplacementIssues: []ReplacementIssue{
		{Path: n, Reason: StartReplayUnverified}, issueOf(c.differs(f, x, c.a, c.r))}})
}

// A file that cannot be read for a while ends the search, and what was found until then is
// returned all the same: when it is the newer one of a, and when it is looked at later.
func TestSearchRemembersAcrossAReadError(t *testing.T) {
	t.Parallel()
	c := openClub(t, 5)
	x := c.backDated(map[string]segment.Frontier{})
	f := c.seals(c.a, 1, 2, lacks(3, 4, 5))
	n := c.seals(c.a, 2, 4, lacks(5))
	later := c.seals(c.r, 3, 5, nil)
	c.remove(c.path(1))
	c.spoil(3)
	passed := c.differs(f, x, c.a, c.r)
	e := c.searches()
	e.refresh()
	cp, err := e.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for path, want := range map[string]ScopeStart{
		n: {Scope: core, Reason: StartReplayDifferent, SecurityWarning: true, Author: c.a.dev.ID, Contradiction: &passed},
		later: {Scope: core, Reason: StartReplayUnverified, SecurityWarning: true,
			ReplacementIssues: []ReplacementIssue{issueOf(passed)}},
	} {
		e.eng.Tr = &failingGet{Transport: c.mem, path: path}
		done := e.eng.withKeys()
		b, st, err := e.eng.chooseBase(ctx, e.club.Chain(), cp, core, nil)
		done()
		if b != nil || st == nil || !unreadable(ctx, err) {
			t.Fatalf("%s: base %v, start %+v, %v", path, b, st, err)
		}
		wantStarts(t, &Report{Starts: []ScopeStart{*st}}, want)
	}
}

// The named snapshot holds what the oldest one of a lacks, and a replaced that one, so the
// next one is taken to compare with. Somebody spoils a segment after that, and then nobody
// can tell any more that the named one is right.
func TestNamedOneThatDiffersFromAPassedOneIsReported(t *testing.T) {
	t.Parallel()
	c := openClub(t, 4)
	older := c.seals(c.a, 1, 3, lacks(1, 4))
	c.seals(c.r, 2, 1, lacks(2, 3, 4))
	named := c.seals(c.r, 3, 4, nil)
	c.seals(c.a, 4, 3, lacks(4))
	c.spoil(2)
	c.contradicts(named, older, c.r, c.a, c.missing(2))
}

// Q is a candidate after F and N that covers neither F nor X, so nothing compares it with
// them. It is no start, as the contradiction between F and X stays.
func TestSearchUsesNoneThatDoesNotCoverAPassedOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	c.a.member(50, "Of", "A")
	c.a.sync()
	ofA := c.a.frontiers(core)
	delete(ofA, c.w.dev.ID)
	at := func(more map[string]segment.Frontier, seq int) map[string]segment.Frontier {
		out := maps.Clone(more)
		maps.Copy(out, c.at(seq))
		return out
	}
	hlc := func(after int) string { return hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0) }
	// r has not received the segment of a.
	c.r.member(51, "Of", "R")
	c.r.sync()
	ofR := c.r.frontiers(core)
	delete(ofR, c.w.dev.ID)
	delete(ofR, c.a.dev.ID)
	if len(ofA) != 1 || len(ofR) != 1 {
		t.Fatalf("segments of a %v, of r %v", ofA, ofR)
	}
	c.noneBy(c.a, c.r)
	x := c.backDated(ofA)
	f, _ := c.a.sealSnapshot(core, hlc(1), lacks(2, 3), at(ofA, 1))
	c.a.sealSnapshot(core, hlc(2), nil, at(ofA, 3))
	q, _ := c.r.sealSnapshot(core, hlc(3), lacks(2, 3), at(ofR, 1))
	c.remove(c.path(1))
	c.spoil(2)
	e := c.searches()
	rep := e.sync()
	if e.coreBase() == q {
		t.Error("started from one nobody compared with the one passed over")
	}
	wantIncomplete(t, e, rep, ScopeStart{Reason: StartReplayUnverified, SecurityWarning: true,
		ReplacementIssues: []ReplacementIssue{issueOf(c.differs(f, x, c.a, c.r))}})
}

// The one that replaces F comes after one that does not cover F. That one is passed over,
// and the search goes on: nothing is wrong with the later one, which holds all F and the
// others below it hold.
func TestSearchGoesOnToOneThatCoversThePassedOne(t *testing.T) {
	t.Parallel()
	c := openClub(t, 2)
	c.a.member(50, "Of", "A")
	c.a.sync()
	ofA := c.a.frontiers(core)
	c.noneBy(c.a)
	hlc := func(after int) string { return hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0) }
	c.a.sealSnapshot(core, hlc(1), lacks(1), ofA)
	c.seals(c.r, 2, 2, nil)
	n, _ := c.a.sealSnapshot(core, hlc(3), nil, ofA)
	c.seals(c.r, 4, 1, lacks(2))
	c.remove(c.path(1))
	e := c.searches()
	rep := e.sync()
	if len(rep.Starts) != 0 || e.coreBase() != n || !e.has("m1") {
		t.Fatalf("starts %+v, from %q, want %q", rep.Starts, e.coreBase(), n)
	}
}

// rebuildsNothing checks that e does not rebuild the member data by its checkpoint, that
// its data stays as it is, and that want is reported.
func (e *node) rebuildsNothing(want ...ScopeStart) {
	e.t.Helper()
	e.refresh()
	cp, err := e.club.PinnedCheckpoint(ctx)
	if err != nil {
		e.t.Fatal(err)
	}
	before, base := e.dump(core), e.coreBase()
	defer e.eng.withKeys()()
	rep := &Report{}
	if ok, err := e.eng.replaceBase(ctx, e.club.Chain(), cp, []db.Scope{core}, rep); err != nil || ok {
		e.t.Errorf("rebuilt %v from %q, %v", ok, e.coreBase(), err)
	}
	if len(rep.Starts) != len(want) || (len(want) > 0 && !reflect.DeepEqual(rep.Starts, want)) {
		e.t.Errorf("starts %+v, want %+v", rep.Starts, want)
	}
	if e.dump(core) != before || e.coreBase() != base {
		e.t.Error("the state changed")
	}
}

// The base of a device lacks a change whose segment is gone now, so it cannot be used for a
// rebuild. The next candidate is open and contradicts nothing. It is used only if it holds what
// the device has.
func TestRebuildFromAnOpenOneAfterAnUnusableOne(t *testing.T) {
	t.Parallel()
	for _, loses := range []bool{false, true} {
		c := openClub(t, 3)
		lacking := c.seals(c.a, 1, 3, lacks(2))
		e := c.searches()
		if rep := e.sync(); len(rep.Starts) != 0 || e.coreBase() != lacking || !e.has("m2") {
			t.Fatalf("starts %+v, from %q", rep.Starts, e.coreBase())
		}
		edit := lacks()
		if loses {
			edit = lacks(2)
		}
		next := c.seals(c.r, 2, 3, edit)
		c.remove(c.path(2))
		c.noneBy(e) // it lacks nothing
		if loses {
			e.rebuildsNothing()
			continue
		}
		cp, err := e.club.PinnedCheckpoint(ctx)
		if err != nil {
			t.Fatal(err)
		}
		done := e.eng.withKeys()
		before, rep := e.dump(core), &Report{}
		ok, err := e.eng.replaceBase(ctx, e.club.Chain(), cp, []db.Scope{core}, rep)
		if done(); err != nil || !ok || e.coreBase() != next || e.dump(core) != before {
			t.Errorf("rebuilt %v from %q, %v; starts %+v", ok, e.coreBase(), err, rep.Starts)
		}
	}
}

// The base of a device is gone, and the only candidate for a rebuild is open and contradicts
// another snapshot. Nobody can tell which of them is wrong.
func TestRebuildUsesNoOpenOneThatIsContradicted(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	own := c.seals(c.r, 1, 3, nil)
	e := c.searches()
	if rep := e.sync(); len(rep.Starts) != 0 || e.coreBase() != own {
		t.Fatalf("starts %+v, from %q", rep.Starts, e.coreBase())
	}
	open := c.seals(c.a, 2, 3, nil)
	x := c.backDated(map[string]segment.Frontier{})
	c.remove(own)
	c.remove(c.path(1))
	d := c.differs(open, x, c.a, c.r)
	e.rebuildsNothing(ScopeStart{Scope: core, Reason: StartReplayDifferent, SecurityWarning: true, Author: c.a.dev.ID, Contradiction: &d})
}

// A snapshot that an open base contradicts covers it and lacks a change of a segment that
// cannot be read now. Nothing is known then, so the scope waits without a warning.
func TestOpenSnapshotWaitsForAnUnreadableSegment(t *testing.T) {
	t.Parallel()
	c := openClub(t, 4)
	named := c.seals(c.a, 1, 3, lacks(4))
	c.seals(c.r, 2, 4, lacks(2))
	c.remove(c.path(1))
	e := c.a.pins(named)
	// The first attempt finds what the other one lacks, and then fails.
	e.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	e.exec(`DROP TRIGGER test_stop`)
	e.eng.Tr = &failingGet{Transport: c.mem, path: layout.SegmentPath(c.w.dev.ID, core, 2)}
	wantIncomplete(t, e, e.sync(), ScopeStart{Reason: StartReplayUnverified})
	e.eng.Tr = c.mem
	if rep := e.sync(); len(rep.Starts) != 0 || e.coreBase() != named {
		t.Errorf("starts %+v, from %q", rep.Starts, e.coreBase())
	}
}
