package engine

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file cover the comparison of an open snapshot with the others in the
// folder (ADR 0015, section 3, issue #997).

// openClub is a voidClub with n segments of w, member mi in segment i, that a and r have
// applied. The first snapshot of the club is gone.
func openClub(t *testing.T, n int) *voidClub {
	t.Helper()
	c := newVoidClub(t, acl.RoleBoard)
	c.write(strings.Repeat("c", n))
	syncAll(c.a, c.r)
	c.remove(c.a.initialSnapshot(core))
	return c
}

// lacks returns a change of a snapshot that leaves out the members of these segments.
func lacks(segments ...int) func(*replica.Snapshot) {
	return func(s *replica.Snapshot) {
		for _, seq := range segments {
			without(fmt.Sprintf("m%d", seq))(s)
		}
	}
}

// seals lets n write a snapshot that names segment seq of w. after orders the snapshots.
func (c *voidClub) seals(n *node, after, seq int, edit func(*replica.Snapshot)) string {
	c.t.Helper()
	path, _ := n.sealSnapshot(core, hlcAt(time.Now().Add(time.Duration(after)*time.Second), 0), edit, c.at(seq))
	return path
}

func (c *voidClub) missing(seq uint64) OpenSegment {
	return OpenSegment{Device: c.w.dev.ID, Seq: seq, Reason: OpenMissing}
}

// startsOpen checks that a new device starts from path, with a notice and no warning.
func (c *voidClub) startsOpen(path string, author *node, completed bool, open ...OpenSegment) *node {
	c.t.Helper()
	e := c.a.pins(path)
	rep := e.sync()
	if len(rep.Starts) != 0 || e.coreBase() != path {
		c.t.Fatalf("starts %+v, from %q, want %q", rep.Starts, e.coreBase(), path)
	}
	wantNotice(c.t, rep, BaseNotice{Scope: core, Path: path, Author: author.dev.ID, Completed: completed, MayLack: true, Open: open})
	return e
}

// contradicts checks that a new device does not start from path, with a warning that names
// it and other.
func (c *voidClub) contradicts(path, other string, author, otherAuthor *node, open ...OpenSegment) {
	c.t.Helper()
	e := c.a.pins(path)
	for range 2 {
		e.wantContradiction(e.sync(), path, other, author, otherAuthor, open...)
	}
}

// a wrote S0 with change 2, whose segment vanished. r had started from an incomplete
// snapshot and wrote P, which covers S0 and lacks the change. a wrote G later, so S0 is
// replaced. Neither G nor P covers the other one. P must not be used all the same.
func TestOpenSnapshotHoldsWhatAReplacedOneHolds(t *testing.T) {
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
	c.contradicts(p, s0, c.r, c.a, c.missing(2))
}

// G0 from before a restore names segment 2 and holds all up to there. X names segment 4 and
// holds only the first. Segment 3 is missing, so that nothing leads from X down to what it
// lacks, and G0 is no start either. It does not matter who wrote them, nor which one is
// newer: a device that is behind may write G0 after X.
func TestOpenSnapshotOverAGapHoldsWhatItCovers(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		g0, x     int
		sameOwner bool
	}{
		"another author": {1, 2, false},
		"same author":    {1, 2, true},
		"written later":  {2, 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := openClub(t, 4)
			author := c.r
			if tc.sameOwner {
				author = c.a
			}
			g0 := c.seals(c.a, tc.g0, 2, lacks(3, 4))
			x := c.seals(author, tc.x, 4, lacks(2, 3, 4))
			c.remove(c.path(3))
			c.contradicts(x, g0, author, c.a, c.missing(3))
		})
	}
}

// The same value with another clock is a later change. Another value with the same clock is
// none, also in a back-dated snapshot without positions, where nobody can follow anything.
func TestOpenSnapshotAgainstABackDatedOne(t *testing.T) {
	t.Parallel()
	for _, madeUp := range []bool{true, false} {
		c := openClub(t, 2)
		edit := lacks(2)
		if madeUp {
			edit = rename("X", "Mallory")
		}
		older, _ := c.r.sealSnapshot(core, hlcAt(time.Now().Add(-time.Hour), 0), edit, map[string]segment.Frontier{})
		good := c.seals(c.a, 1, 2, nil)
		c.remove(c.path(1))
		if madeUp {
			c.contradicts(good, older, c.a, c.r, c.missing(1))
		} else {
			c.startsOpen(good, c.a, false, c.missing(1))
		}
	}
}

// An old app may have named an open snapshot that lacks a change. A snapshot that covers it
// and holds the change says so, whether or not the segments between them are there, and
// whichever was written first.
func TestOpenSnapshotAgainstOneThatCoversIt(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		edit, later func(*replica.Snapshot)
		gone        []int
		counter     int
		ok          bool
	}{
		"honest":                           {lacks(3, 4), nil, []int{1}, 2, true},
		"honest, with a gap between":       {lacks(3, 4), nil, []int{1, 3}, 2, true},
		"lacks a change":                   {lacks(1, 3, 4), nil, []int{1}, 2, false},
		"lacks a change, the other older":  {lacks(1, 3, 4), nil, []int{1}, -2, false},
		"other value, with a gap between":  {lacks(3, 4), rename("X", "Mallory"), []int{1, 3}, 2, false},
		"the other lacks it, with a gap":   {lacks(3, 4), lacks(1), []int{1, 3}, 2, false},
		"the other lacks what can be read": {lacks(3, 4), lacks(4), []int{1}, 2, true},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := openClub(t, 4)
			named := c.seals(c.a, 0, 2, tc.edit)
			other := c.seals(c.r, tc.counter, 4, tc.later)
			for _, seq := range tc.gone {
				c.remove(c.path(seq))
			}
			if tc.ok {
				c.startsOpen(named, c.a, false, c.missing(1))
				return
			}
			open := []OpenSegment{c.missing(1)}
			if len(tc.gone) > 1 {
				open = append(open, c.missing(3))
			}
			c.contradicts(named, other, c.a, c.r, open...)
		})
	}
}

// renamed returns a change of a snapshot that gives the member of segment 1 another name, as if
// w had written it at the time hlc, or with the clock it has if hlc is empty.
func renamed(to, hlc string) func(*replica.Snapshot) {
	return func(s *replica.Snapshot) {
		for i := range s.Rows {
			if r := &s.Rows[i]; r.T == "members" && r.PK["id"] == "m1" {
				cell := r.Cells["first_name"]
				cell.V = to
				if hlc != "" {
					cell.HLC = hlc
				}
				r.Cells["first_name"] = cell
			}
		}
	}
}

// That the author of O replaced it only excuses what O lacks. A value O holds with the clock
// the named snapshot has for another one is a contradiction, also if a segment between them
// is missing, and although the newer one of that author does not show it any more.
func TestReplacedOneWithAnotherValueStillCounts(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		madeUp bool
		o      func(*replica.Snapshot)
	}{
		"another value": {true, nil},
		"only lacks it": {false, lacks(1)},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			c := openClub(t, 4)
			named := c.seals(c.r, 1, 2, func(s *replica.Snapshot) {
				lacks(3, 4)(s)
				if tc.madeUp {
					renamed("Mallory", "")(s)
				}
			})
			o := c.seals(c.a, 2, 4, tc.o)
			c.seals(c.a, 3, 4, renamed("Later", "0000019a1b2c-0100"))
			c.remove(c.path(1))
			c.remove(c.path(3))
			if tc.madeUp {
				c.contradicts(named, o, c.r, c.a, c.missing(1), c.missing(3))
			} else {
				c.startsOpen(named, c.r, false, c.missing(1))
			}
		})
	}
}

// Nor does it excuse what O holds and the named snapshot cannot explain although every
// segment between them is there.
func TestReplacedOneWithAnUnexplainedValueStillCounts(t *testing.T) {
	t.Parallel()
	c := openClub(t, 3)
	named := c.seals(c.r, 1, 2, lacks(3))
	o := c.seals(c.a, 2, 3, renamed("Mallory", "0000019a1b2c-0100"))
	c.seals(c.a, 3, 3, nil)
	c.remove(c.path(1))
	c.contradicts(named, o, c.r, c.a, c.missing(1))
}

// A snapshot written after the named one names the segment at its floor with another hash. It
// is no S0, as it is not older, and is reported with a warning all the same.
func TestOpenSnapshotReportsALaterFloorConflict(t *testing.T) {
	t.Parallel()
	c := openClub(t, 2)
	named := c.seals(c.a, 1, 2, nil)
	hash := c.hashes[0] // not that of segment 2
	forked, _ := c.r.sealSnapshot(core, hlcAt(time.Now().Add(2*time.Second), 0), nil,
		map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: &hash}})
	c.remove(c.path(2)) // with the file the forked one is invalid
	e := c.a.pins(named)
	rep := e.sync()
	wantStarts(t, rep, ScopeStart{Scope: core, FloorConflicts: []FloorConflict{{Path: forked, Author: c.r.dev.ID}}})
	if len(rep.Starts) != 1 || !rep.Starts[0].warns() || e.coreBase() != named {
		t.Errorf("starts %+v, from %q", rep.Starts, e.coreBase())
	}
}

// The incomplete snapshot is the oldest, a segment below it is missing, and its author wrote
// the corrected one. That one is used, with a notice, also if the checkpoint names no
// snapshot and the incomplete one is the first candidate.
func TestReplacedSnapshotStopsNobody(t *testing.T) {
	t.Parallel()
	for _, pinned := range []bool{true, false} {
		mem, a, _, _, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		c := newNode(t, "new", mem)
		a.admitPinned(c, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
			pinSnapshot(t, mem, a.validSnapshot(good), nil)(cp)
			if !pinned {
				cp.Scopes[core] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: cp.Scopes[core].Frontiers}
			}
		})
		removeAll(t, mem, a.dev.ID, 2, 2)
		rep := c.sync()
		if len(rep.Starts) != 0 || c.coreBase() != good || !c.hasMember(2) {
			t.Fatalf("starts %+v, from %q", rep.Starts, c.coreBase())
		}
		wantNotice(t, rep, BaseNotice{Scope: core, Path: good, Author: a.dev.ID, MayLack: true,
			Open: []OpenSegment{{Device: a.dev.ID, Seq: 2, Reason: OpenMissing}}})
	}
}

// A device that has data does not rebuild from an open snapshot because a replaced one was passed
// over: it may hold what neither of them does. Nothing is reset then.
func TestReplacedSnapshotInARebuild(t *testing.T) {
	t.Parallel()
	mem, a, _, stale, good := corrected(t)
	mustDelete(t, mem, a.initialSnapshot(core))
	c := a.pins(good)
	c.sync()
	cp, err := c.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	c.exec(`DELETE FROM sync_snapshot_verdicts`)
	c.restart()
	removeAll(t, mem, a.dev.ID, 2, 2)
	before := c.dump(core)
	defer c.eng.withKeys()()
	rep := &Report{}
	if ok, err := c.eng.replaceBase(ctx, c.club.Chain(), cp, []db.Scope{core}, rep); err != nil || ok {
		t.Fatalf("rebuilt %v, %v", ok, err)
	}
	if len(rep.Starts) != 1 || rep.Starts[0].Reason != StartReplayDifferent || rep.Starts[0].Contradiction.BasePath != stale {
		t.Errorf("starts %+v", rep.Starts)
	}
	if c.dump(core) != before {
		t.Error("the state changed")
	}
}

// A candidate that cannot be used does not end the search for a base if nothing differs from
// it: here one that is known to lack a change whose segment is gone.
func TestSearchGoesOnAfterAnUnusableCandidate(t *testing.T) {
	t.Parallel()
	for _, contradicts := range []bool{false, true} {
		mem, a, b, _, good := corrected(t)
		mustDelete(t, mem, a.initialSnapshot(core))
		c := newNode(t, "new", mem)
		a.admitPinned(c, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
			cp.Scopes[core] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: floors(t, a.validSnapshot(good).hdr.Streams)}
		})
		// The first attempt finds the lack, and then fails.
		c.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_scopes BEGIN SELECT RAISE(ABORT, 'stop'); END`)
		c.refresh()
		if _, err := c.eng.Sync(ctx); err == nil {
			t.Fatal("sync went through")
		}
		c.exec(`DROP TRIGGER test_stop`)
		removeAll(t, mem, a.dev.ID, 3, 3)
		open := OpenSegment{Device: a.dev.ID, Seq: 3, Reason: OpenMissing}
		if contradicts {
			forged := b.writeSnapshotAt(core, 1, rename("Cleo", "Mallory"), a.validSnapshot(good).hdr.Streams)
			wantIncomplete(t, c, c.sync(), ScopeStart{Reason: StartReplayUnverified, ReplacementIssues: []ReplacementIssue{{
				Path: good, Reason: StartReplayDifferent, SecurityWarning: true, Author: a.dev.ID,
				Contradiction: &Contradiction{Path: good, Author: a.dev.ID, BasePath: forged.path, BaseAuthor: b.dev.ID, Open: []OpenSegment{open}}}}})
			continue
		}
		rep := c.sync()
		wantStarts(t, rep, ScopeStart{Scope: core, Reason: StartReplayUnverified, Replacement: good})
		if c.coreBase() != good || !c.hasMember(3) {
			t.Errorf("from %q", c.coreBase())
		}
	}
}

// hidden is a folder without the segment files.
type hidden struct{ transport.Transport }

func (h hidden) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	files, err := h.Transport.List(ctx, prefix)
	var out []transport.FileInfo
	for _, f := range files {
		if !strings.HasPrefix(f.Path, "segments/") {
			out = append(out, f)
		}
	}
	return out, err
}

func (h hidden) Get(ctx context.Context, path string) ([]byte, error) {
	if strings.HasPrefix(path, "segments/") {
		return nil, transport.ErrNotExist
	}
	return h.Transport.Get(ctx, path)
}

func (h hidden) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if strings.HasPrefix(path, "segments/") {
		return nil, transport.ErrNotExist
	}
	return h.Transport.GetLimited(ctx, path, limit)
}

// wantNoContradiction compares every valid snapshot of scope s in the folder with all others
// as if it were open, with and without the segments, and returns how many there are.
func (n *node) wantNoContradiction(s db.Scope) int {
	n.t.Helper()
	before := n.eng.Tr
	defer func() { n.eng.Tr = before }()
	defer n.eng.withKeys()()
	chain, valid := n.club.Chain(), 0
	// No two honest ones have different values for the same clock either.
	held := map[string]*replica.Holding{}
	defer func() {
		for p, h := range held {
			for q, other := range held {
				if diff := h.Clashes(other); diff != nil {
					n.t.Errorf("%s: %s and %s clash in %v", n.name, p, q, diff)
				}
			}
		}
	}()
	for _, without := range []bool{false, true} {
		if without {
			n.eng.Tr = hidden{before}
		}
		files, err := n.eng.snapshotFiles(ctx, s)
		if err != nil {
			n.t.Fatal(err)
		}
		for _, f := range files {
			raw, err := n.eng.get(ctx, f.path)
			if err != nil {
				n.t.Fatal(err)
			}
			b, issue, err := n.eng.examineSnapshot(ctx, chain, f.en, raw, snapUse{})
			if err != nil {
				n.t.Fatal(err)
			}
			if issue != snapOK {
				continue
			}
			valid++
			if held[f.path] == nil {
				if held[f.path], err = replica.NewHolding(ctx, s, b.state, nil); err != nil {
					n.t.Fatal(err)
				}
			}
			b.path, b.completion = f.path, &completion{found: &completeness{}, state: b.state}
			got, err := n.eng.compareOpen(ctx, chain, s, b, true, nil)
			if err != nil {
				n.t.Fatal(err)
			}
			if o := got.contradicts; o != nil {
				down, _ := replica.NewHolding(ctx, s, b.state, nil)
				up, _ := replica.NewHolding(ctx, s, o.state, nil)
				lacks, _ := down.Lacks(up)
				back, _ := up.Lacks(down)
				n.t.Errorf("%s: without segments %v: %s contradicts %s: the first lacks %v, the other %v", n.name, without, f.path, o.path, lacks, back)
			}
		}
	}
	return valid
}

// Snapshots a device wrote at different times do not contradict each other: before and after
// edits, deletions, and a final deletion, by devices that hold different parts.
func TestHonestSnapshotsDoNotContradict(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	step := func() {
		t.Helper()
		syncAll(a, b)
		a.honest(core)
		b.honest(core)
	}
	a.fillTables()
	step()
	for _, s := range db.Scopes {
		a.honest(s)
	}
	m := a.member(20, "Max", "Muster").ID
	gone := b.former(21, "Musterfrau")
	a.sync() // a is behind
	b.honest(core)
	step()
	a.rename(m, 20, "Older")
	b.rename(m, 20, "Newer")
	if err := a.store.DeleteMember(ctx, m); err != nil {
		t.Fatal(err)
	}
	step()
	a.erase(gone, "Musterfrau")
	a.sync()
	b.rename(gone, 21, "Offline")
	step()
	if n := b.count(`SELECT COUNT(*) FROM sync_field_clock WHERE col = '*' AND purged = 1`); n == 0 {
		t.Fatal("b has no purge mark")
	}
	for _, s := range db.Scopes {
		if s != core {
			b.honest(s)
		}
		if n := a.wantNoContradiction(s); s == core && n < 16 {
			t.Errorf("%d valid snapshots of %s compared", n, s)
		}
	}
}

// Snapshots from before a fork of the ACL, from the branch that lost, with changes that do not
// count any more, and from after it. Those that cannot be checked do not count, and the others
// do not contradict each other.
func TestHonestSnapshotsAroundAForkDoNotContradict(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	both := s.b.member(5, "Before", "Fork").ID
	syncAll(s.b, s.a, s.d)
	s.a.honest(core)
	s.b.honest(core)
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	s.b.rename(both, 5, "Older")
	s.b.member(2, "On", "Branch")
	s.b.sync()
	lost := s.b.honest(core)
	s.a.rename(both, 5, "Newer")
	s.choose(s.b.club.Chain()[before:], s.unchanged)
	syncAll(s.a, s.b, s.d)
	if got := s.a.issueNow(lost); got == snapOK {
		t.Errorf("the snapshot of the lost branch counts")
	}
	wantHonest(t, s.a, s.b)
}

// A snapshot by an older app version lacks what its version did not know. Here every version
// writes one, and the app is updated in between.
func TestHonestSnapshotsOfOlderSchemasDoNotContradict(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	// The data of version 5, the first with assemblies, whose columns without a clock get
	// constant defaults later.
	raw := c.w.craft(craft{scope: core, seq: 1, schema: assembliesSchema, ops: compatOps(assembliesSchema)})
	c.mem.Put(c.path(1), raw)
	c.hashes = append(c.hashes, c.fileHash(c.path(1)))
	syncAll(c.a, c.r)
	added := map[int]map[string][]string{
		votingMinAgeSchema:  {"assemblies": {"voting_min_age"}},
		quorumSchema:        {"assemblies": {"quorum_kind", "quorum_value"}},
		taskInventorySchema: {"tasks": {"linked_inventory_id"}},
	}
	wrote := 0
	for schema := assembliesSchema; schema <= segment.SchemaVersion; schema++ {
		older := func(s *replica.Snapshot) {
			for _, r := range s.Rows {
				for v, tables := range added {
					for _, col := range tables[r.T] {
						if _, ok := r.Cells[col]; ok && v > schema {
							delete(r.Cells, col)
							wrote++
						}
					}
				}
			}
		}
		n := []*node{c.a, c.r}[schema%2]
		head := n.club.Head()
		n.sealSnapshotAs(core, schema, head.Epochs[core], head.ACL.Version, hlcAt(time.Now().Add(time.Duration(schema)*time.Second), 0), older, c.at(1))
	}
	if wrote < 3 {
		t.Fatalf("%d cells left out", wrote)
	}
	if n := c.a.wantNoContradiction(core); n < 2*(segment.SchemaVersion-assembliesSchema+1) {
		t.Errorf("%d valid snapshots compared", n)
	}
}

// The cost of a start from an open snapshot with many old snapshots in the folder: each is
// read once, and no segment for each of them.
func TestOpenSnapshotReadsEachOtherOnce(t *testing.T) {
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
	named := c.seals(c.r, n+1, n+1, nil)
	c.remove(c.path(1))
	e := c.a.pins(named)
	e.refresh()
	reads := &folderReads{Transport: e.eng.Tr}
	e.eng.Tr = reads
	rep, err := e.eng.Sync(ctx)
	if err != nil || len(rep.Starts) != 0 || e.coreBase() != named {
		t.Fatalf("starts %+v, from %q, %v", rep, e.coreBase(), err)
	}
	t.Logf("%d snapshots and %d segments read", reads.snapshots, reads.segments)
	if reads.snapshots > 4*n+20 || reads.segments > 6*n+20 {
		t.Errorf("%d snapshots and %d segments read for %d old snapshots", reads.snapshots, reads.segments, n)
	}
}
