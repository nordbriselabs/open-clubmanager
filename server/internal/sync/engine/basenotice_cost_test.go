package engine

import (
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover what the notices of basenotice.go cost on every sync, also
// if somebody wants them to cost much.

// idle syncs n and returns how many files the step that finds the notices reads after that.
// Other steps of a sync have their own reasons to read a snapshot.
func (n *node) idle() (*Report, int) {
	n.t.Helper()
	rep := n.sync()
	before := n.eng.Tr
	reads := &folderReads{Transport: before}
	n.eng.Tr = reads
	defer func() { n.eng.Tr = before }()
	defer n.eng.withKeys()()
	again, err := n.eng.baseNotices(ctx, n.club.Chain())
	if err != nil {
		n.t.Fatal(err)
	}
	wantNotice(n.t, &Report{Bases: again}, rep.Bases...)
	return rep, reads.segments + reads.snapshots
}

// knownComplete lets a new device start from a base it knows to be complete, below which
// segment 1 of w is missing. The base names segment 2 of w, and there is a third.
func knownComplete(t *testing.T) (c *voidClub, e *node, base string) {
	t.Helper()
	c = newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	base, _ = c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, c.at(2))
	c.remove(c.a.initialSnapshot(core))
	e = c.a.pins(base)
	e.believesComplete(base)
	c.remove(c.path(1))
	wantNotice(t, e.sync())
	if st := e.filled(); !st.done || !st.gap {
		t.Fatalf("no gap: %+v", st)
	}
	return c, e, base
}

// A base that is known to be complete causes no notice, and it is not read for that again
// on every sync. Its file is not needed.
func TestKnownCompleteBaseIsNotReadAgain(t *testing.T) {
	t.Parallel()
	c, e, base := knownComplete(t)
	for range 2 {
		rep, reads := e.idle()
		wantNotice(t, rep)
		if reads != 0 {
			t.Errorf("%d files read by an idle sync", reads)
		}
	}
	c.remove(base)
	wantNotice(t, e.sync())
}

// After a removal the base is read once to see whether that still holds.
func TestKnownCompleteBaseAfterARemoval(t *testing.T) {
	t.Parallel()
	c, e, _ := knownComplete(t)
	c.removeW()
	wantNotice(t, e.sync())
	for range 2 {
		rep, reads := e.idle()
		wantNotice(t, rep)
		if reads != 0 {
			t.Errorf("%d files read by an idle sync", reads)
		}
	}
}

// If that cannot be seen because a file is missing, the notice is there until it is back.
func TestKnownCompleteBaseAfterARemovalWithoutFiles(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"base", "segment"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			c, e, base := knownComplete(t)
			path := base
			if kind == "segment" {
				path = c.path(3)
			}
			c.removeW()
			putBack := c.remove(path)
			want := BaseNotice{Scope: core, Path: base, Author: c.r.dev.ID, MayLack: true,
				Open: []OpenSegment{{Device: c.w.dev.ID, Seq: 1, Reason: OpenMissing}}}
			wantNotice(t, e.sync(), want)
			for range 2 {
				rep, reads := e.idle()
				wantNotice(t, rep, want)
				if kind == "segment" && reads != 0 {
					t.Errorf("%d files read by an idle sync", reads)
				}
			}
			putBack()
			wantNotice(t, e.sync())
		})
	}
}

// A position that does not lead to the cutoff of the removed device ends what was known about
// the base for good: the notice is there, and nothing is read for it again.
func TestKnownCompleteBaseOverAForkOfARemovedDevice(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	base, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash([]byte("made up")))}})
	c.remove(c.a.initialSnapshot(core))
	c.remove(c.path(2))
	e := c.a.pins(base)
	e.believesComplete(base)
	wantNotice(t, e.sync())
	c.removeW()
	for range 2 {
		rep, reads := e.idle()
		if len(rep.Bases) != 1 || !rep.Bases[0].MayLack || rep.Bases[0].Path != base || e.coreBase() != base {
			t.Fatalf("notices %+v, from %q", rep.Bases, e.coreBase())
		}
		if reads != 0 {
			t.Errorf("%d files read by an idle sync", reads)
		}
	}
}

// Another file at the place of the base is read once, and again only when it changes.
func TestForeignFileAtTheBaseIsReadOnce(t *testing.T) {
	t.Parallel()
	c, e, base := knownComplete(t)
	c.removeW()
	putBack := c.remove(base)
	c.mem.Put(base, []byte("another file"))
	for range 2 {
		rep, reads := e.idle()
		if len(rep.Bases) != 1 || !rep.Bases[0].MayLack {
			t.Errorf("notices %+v", rep.Bases)
		}
		if reads != 0 {
			t.Errorf("%d files read by an idle sync", reads)
		}
	}
	putBack()
	wantNotice(t, e.sync())
}

// The real file is found also if the other one had the same size and time: once the place was
// empty, and when the file was read for another reason.
func TestBaseBackAfterAForeignFile(t *testing.T) {
	t.Parallel()
	c, e, base := knownComplete(t)
	c.removeW()
	e.refresh()
	files, err := c.mem.List(ctx, base)
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	remembered := map[string]string{e.text(`SELECT hash FROM sync_scopes WHERE scope = 'members.core'`): fmt.Sprintf("%d %s", files[0].Size, files[0].ModTime)}
	defer e.eng.withKeys()()
	e.eng.otherBases = maps.Clone(remembered)
	putBack := c.remove(base)
	if _, err := e.eng.baseNotices(ctx, e.club.Chain()); err != nil || len(e.eng.otherBases) != 0 {
		t.Errorf("remembered %v although the place is empty, %v", e.eng.otherBases, err)
	}
	putBack()
	e.eng.otherBases = remembered
	if ok, err := e.eng.completeState(ctx, e.club.Chain(), core, e.frontiers(core)); err != nil || !ok {
		t.Errorf("complete %v although the file was read, %v", ok, err)
	}
}

// Nobody can push the reasons that point to a manipulation out of the list.
func TestOpenSegmentsKeepManipulation(t *testing.T) {
	t.Parallel()
	var waits []snapWait
	for seq := range uint64(maxOpenSegments + 20) {
		waits = append(waits, snapWait{kind: waitApp, ref: segmentRef{"w", core, seq + 2, ""}})
	}
	waits = append(waits, snapWait{kind: waitSignature, ref: segmentRef{"x", core, 4, ""}},
		snapWait{kind: waitCutoff, ref: segmentRef{"y", core, 5, ""}}, snapWait{kind: waitFile, ref: segmentRef{"w", core, 1, ""}})
	open, more := openSegments(waits...)
	var first []string
	for _, o := range open[:3] {
		first = append(first, o.Reason)
	}
	if len(open) != maxOpenSegments || more != 23 || !slices.Equal(first, []string{OpenMissing, OpenSignature, OpenCutoff}) {
		t.Errorf("%d segments, %d more, first %v", len(open), more, first)
	}
}

// A list of open segments is bounded, each of them is in it once, and the files somebody can
// bring back come first.
func TestOpenSegmentsAreBounded(t *testing.T) {
	t.Parallel()
	var waits []snapWait
	for range 2 {
		for seq := range uint64(maxOpenSegments + 20) {
			waits = append(waits, snapWait{kind: waitApp, ref: segmentRef{"w", core, seq + 2, ""}})
		}
		waits = append(waits, snapWait{kind: waitFile, ref: segmentRef{"w", core, 1, ""}})
	}
	open, more := openSegments(waits...)
	if len(open) != maxOpenSegments || more != 21 || open[0] != (OpenSegment{Device: "w", Seq: 1, Reason: OpenMissing}) {
		t.Errorf("%d segments, %d more, the first is %+v", len(open), more, open[0])
	}
}

// Many segments that have to wait do not hide a contradiction.
func TestContradictionWithManyOpenSegments(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	var prev *string
	const n = maxOpenSegments + 5
	for seq := uint64(1); seq <= n; seq++ {
		raw := c.w.craft(craft{scope: core, seq: seq, prev: prev, schema: segment.SchemaVersion + 1,
			ops: []op.Op{memberOp(fmt.Sprintf("m%d", seq), fmt.Sprintf("0000019a1b2c-%04x", seq), int(seq))}})
		c.mem.Put(layout.SegmentPath(c.w.dev.ID, core, seq), raw)
		prev = ptrTo(wire.Hash(raw))
	}
	c.r.member(50, "Real", "Name")
	c.r.sync()
	at := c.r.frontiers(core)
	at[c.w.dev.ID] = segment.Frontier{Seq: n, Hash: prev}
	older, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, at)
	forged, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 2), rename("Real", "Mallory"), at)
	c.remove(c.a.initialSnapshot(core))
	e := c.a.pins(forged)
	rep := e.sync()
	if len(rep.Starts) != 1 || rep.Starts[0].Reason != StartReplayDifferent || !rep.Starts[0].SecurityWarning || e.coreBase() != "" {
		t.Fatalf("starts %+v, from %q", rep.Starts, e.coreBase())
	}
	got := rep.Starts[0].Contradiction
	if got.Path != forged || got.BasePath != older || len(got.Open) != maxOpenSegments || got.OpenMore != 5 {
		t.Errorf("%s and %s, %d open, %d more", got.Path, got.BasePath, len(got.Open), got.OpenMore)
	}
}
