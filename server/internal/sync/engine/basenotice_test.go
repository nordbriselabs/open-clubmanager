package engine

import (
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover what a sync says about snapshots that lack changes or may
// lack some, and about two that differ (ADR 0015, sections 2 and 3, issue #997).

// A notice about a base that may lack changes stays until everything below it could be
// checked, also after a restart. That the base lacked some stays true after that.
func TestNoticeStaysUntilChecked(t *testing.T) {
	t.Parallel()
	for _, lacks := range []bool{true, false} {
		mem, a, _, stale, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		path, other := stale, good // would contradict it while the file is missing
		if !lacks {
			path, other = good, stale
		}
		mustDelete(t, mem, other)
		c := a.pins(path)
		putBack := removeAll(t, mem, a.dev.ID, 2, 2)
		want := BaseNotice{Scope: core, Path: path, Author: a.dev.ID, Completed: lacks, MayLack: true,
			Open: []OpenSegment{{Device: a.dev.ID, Seq: 2, Reason: OpenMissing}}}
		for i := range 3 {
			if i == 2 {
				c.restart()
			}
			wantNotice(t, c.sync(), want)
		}
		putBack()
		for range 2 {
			rep := c.sync()
			if !lacks {
				wantNotice(t, rep)
				continue
			}
			wantNotice(t, rep, BaseNotice{Scope: core, Path: path, Author: a.dev.ID, Completed: true})
		}
		if !c.hasMember(2) {
			t.Errorf("lacks %v: the change is missing although its file is back", lacks)
		}
	}
}

// So it is for a scope the checkpoint does not name and after a rebuild. A base that is
// known to be complete causes no notice, as no missing file can hide anything then.
func TestNoticeWithoutACheckpointEntry(t *testing.T) {
	t.Parallel()
	mem, a, b, stale := startedLacking(t)
	putBack := removeAll(t, mem, a.dev.ID, 2, 2)
	open := []OpenSegment{{Device: a.dev.ID, Seq: 2, Reason: OpenMissing}}
	wantNotice(t, b.sync(), BaseNotice{Scope: core, Path: stale, Author: a.dev.ID, Completed: true, MayLack: true, Open: open})

	b.exec(`DELETE FROM sync_snapshot_verdicts`)
	b.believesComplete(stale)
	b.looksAgain()
	wantNotice(t, b.sync())
	putBack()
	wantNotice(t, b.sync())
}

// While the folder is not fully there, two honest snapshots may differ. The warning stays
// one, but names the missing file, and ends by itself once that is there.
func TestContradictionNamesMissingFiles(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, corrected := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	mustDelete(t, mem, corrected)
	good := b.writeSnapshot(core, 1, nil).path
	c := a.pins(good)
	putBack := removeAll(t, mem, a.dev.ID, 2, 2)
	for range 2 {
		c.wantContradiction(c.sync(), good, stale, b, a, OpenSegment{Device: a.dev.ID, Seq: 2, Reason: OpenMissing})
	}
	putBack()
	c.wantComplete(c.sync(), good)
}

// Nobody can turn the warning about made-up values into a notice by deleting segments, whether
// or not the author of the older snapshot replaced it.
func TestContradictionStaysWithMissingFiles(t *testing.T) {
	t.Parallel()
	for _, replaced := range []bool{false, true} {
		mem, a, b, stale, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		older := good
		if !replaced {
			older = stale
			mustDelete(t, mem, good)
		}
		forged := b.writeSnapshot(core, 1, rename("Bert", "Mallory"))
		c := a.pins(forged.path)
		for _, gone := range []struct{ first, last, open uint64 }{{3, 3, 3}, {2, 3, 3}, {1, 3, 3}, {1, 1, 1}, {1, 2, 2}} {
			putBack := removeAll(t, mem, a.dev.ID, gone.first, gone.last)
			c.restart()
			c.exec(`DELETE FROM sync_snapshot_verdicts`)
			c.wantContradiction(c.sync(), forged.path, older, b, a, OpenSegment{Device: a.dev.ID, Seq: gone.open, Reason: OpenMissing})
			putBack()
		}
	}
}

// A made-up position in the stream of a removed device hides nothing, although no file is
// missing by it: two snapshots that name it and differ still contradict each other, and one
// with nothing to compare with starts with a notice. With the real segment in the folder
// such a snapshot is not valid at all.
func TestContradictionWithAMadeUpPosition(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	madeUp := map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash([]byte("made up")))}}
	older, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), without("m1"), madeUp)
	forged, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 2), rename("X", "Mallory"), madeUp)
	c.removeW()
	c.remove(c.a.initialSnapshot(core))
	if got := c.a.issueNow(forged); got != snapInvalid {
		t.Errorf("issue %d with the real segment in the folder, want invalid", got)
	}
	c.remove(c.path(2))
	e := c.a.pins(forged)
	cutoff := OpenSegment{Device: c.w.dev.ID, Seq: 2, Reason: OpenCutoff}
	e.wantContradiction(e.sync(), forged, older, c.r, c.r, cutoff)
	putBack := c.remove(c.path(3))
	e.restart()
	e.wantContradiction(e.sync(), forged, older, c.r, c.r, OpenSegment{Device: c.w.dev.ID, Seq: 3, Reason: OpenMissing})
	putBack()

	c.remove(older)
	e.restart()
	rep := e.sync()
	if e.coreBase() != forged {
		t.Fatalf("from %q, starts %+v", e.coreBase(), rep.Starts)
	}
	wantNotice(t, rep, BaseNotice{Scope: core, Path: forged, Author: c.r.dev.ID, MayLack: true, Open: []OpenSegment{cutoff}})
}

// If no file is missing, the notice says why a segment could not be checked, and which one.
func TestNoticeNamesTheReason(t *testing.T) {
	t.Parallel()
	other := []op.Op{memberOp("other", hlcAt(time.Now(), 1), 99)}
	for name, tc := range map[string]struct {
		reason string
		forge  craft
	}{
		"signed by another device": {OpenSignature, craft{ops: other}},
		"newer schema version":     {OpenApp, craft{ops: other, schema: segment.SchemaVersion + 1}},
		// As with the gate for purges closed: the version is known, the app cannot apply it.
		"not supported by this app": {OpenApp, craft{ops: []op.Op{purgeOp("members", map[string]any{"id": "x"}, hlcAt(time.Now(), 1))}}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			reason, forge := tc.reason, tc.forge
			c := newVoidClub(t, acl.RoleBoard)
			forge.scope, forge.seq = core, 1
			if reason == OpenSignature {
				forge.signer = c.r
			}
			raw := c.w.craft(forge)
			c.mem.Put(c.path(1), raw)
			path, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 1), nil, map[string]segment.Frontier{c.w.dev.ID: {Seq: 1, Hash: ptrTo(wire.Hash(raw))}})
			c.remove(c.a.initialSnapshot(core))
			e := c.a.pins(path)
			for range 2 {
				wantNotice(t, e.sync(), BaseNotice{Scope: core, Path: path, Author: c.r.dev.ID, MayLack: true,
					Open: []OpenSegment{{Device: c.w.dev.ID, Seq: 1, Reason: reason}}})
			}
		})
	}
}
