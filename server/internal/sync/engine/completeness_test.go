package engine

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover the check of a snapshot against its own segments (ADR
// 0015, section 1, issue #995). That honest snapshots pass it is in
// completeness_honest_test.go.

func (v snapVerdict) String() string {
	return map[snapVerdict]string{snapOpen: "open", snapComplete: "complete", snapLacking: "lacking"}[v]
}

// complete checks b on n.
func (n *node) complete(b *base) *completeness {
	n.t.Helper()
	defer n.eng.withKeys()()
	c, err := n.eng.checkComplete(ctx, n.club.Chain(), b.hdr.Scope, b)
	if err != nil {
		n.t.Fatalf("%s: check %s: %v", n.name, b.path, err)
	}
	return c
}

// completed returns the completed state of b and the segment that is missing for it.
func (n *node) completed(b *base, c *completeness) (*replica.Snapshot, *segmentRef) {
	n.t.Helper()
	defer n.eng.withKeys()()
	st, added, gone, err := n.eng.completedState(ctx, n.club.Chain(), b.hdr.Scope, b, c)
	if err != nil {
		n.t.Fatalf("%s: complete %s: %v", n.name, b.path, err)
	}
	if gone == nil && len(added) != len(c.changed) {
		n.t.Errorf("%d segments added, want %d", len(added), len(c.changed))
	}
	if gone == nil {
		return st, nil
	}
	return st, &gone.ref
}

// wantCheck checks b on n and compares the verdict and the seqs of the segments that
// changed the state and of those that are missing.
func (n *node) wantCheck(b *base, verdict snapVerdict, changed, missing []uint64) *completeness {
	n.t.Helper()
	c := n.complete(b)
	seqs := func(refs []segmentRef) []uint64 {
		var out []uint64
		for _, r := range refs {
			out = append(out, r.seq)
		}
		slices.Sort(out)
		return out
	}
	if c.verdict != verdict || !slices.Equal(seqs(c.changed), changed) || !slices.Equal(seqs(c.missing()), missing) ||
		c.gap != (verdict == snapLacking && len(c.waits) > 0) {
		n.t.Errorf("%s: %s, changed %v, missing %v, gap %v; want %s, %v, %v", n.name, c.verdict, seqs(c.changed), seqs(c.missing()), c.gap, verdict, changed, missing)
	}
	return c
}

// verdicts returns what n has stored.
func (n *node) verdicts() string {
	n.t.Helper()
	return n.text(`SELECT COALESCE(group_concat(verdict || ' ' || gap || ' ' || json_array_length(segments), '; '), '') FROM (SELECT * FROM sync_snapshot_verdicts ORDER BY path, acl_head)`)
}

// removeAll deletes the segments of device in members.core from seq first to last.
func removeAll(t *testing.T, mem *transport.Memory, device string, first, last uint64) (putBack func()) {
	t.Helper()
	files := map[string][]byte{}
	for seq := first; seq <= last; seq++ {
		path := layout.SegmentPath(device, core, seq)
		raw, err := mem.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		files[path] = raw
		mustDelete(t, mem, path)
	}
	return func() {
		for path, raw := range files {
			mem.Put(path, raw)
		}
	}
}

// folderReads counts the files read below segments/ and snapshots/, and those read
// without a limit.
type folderReads struct {
	transport.Transport
	segments, snapshots, unlimited int
}

func (f *folderReads) count(path string) {
	switch {
	case strings.HasPrefix(path, "segments/"):
		f.segments++
	case strings.HasPrefix(path, "snapshots/"):
		f.snapshots++
	}
}

func (f *folderReads) Get(ctx context.Context, path string) ([]byte, error) {
	f.count(path)
	f.unlimited++
	return f.Transport.Get(ctx, path)
}

func (f *folderReads) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	f.count(path)
	if limit > segment.MaxFile {
		f.unlimited++
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// A snapshot an older app version wrote after a restore lacks the two segments it names.
// Every device finds that, also its author, and the completed state is that of the
// corrected snapshot. The corrected one and the first one of the club are complete.
func TestCompletenessLacking(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, good := corrected(t)
	g := b.validSnapshot(good)
	b.wantCheck(g, snapComplete, nil, nil)
	b.wantCheck(b.validSnapshot(b.initialSnapshot(core)), snapComplete, nil, nil)
	for _, n := range []*node{a, b} {
		x := n.validSnapshot(stale)
		c := n.wantCheck(x, snapLacking, []uint64{2, 3}, nil)
		st, gone := n.completed(x, c)
		if gone != nil {
			t.Fatalf("%s: segment %+v missing", n.name, *gone)
		}
		if diff, err := replica.CompareReplay(ctx, core, g.state, st, nil); err != nil || diff != nil {
			t.Errorf("%s: the completed state differs from the corrected one: %v, %v", n.name, diff, err)
		}
		if len(st.Rows) != len(g.state.Rows) || st.CheckClocks() != nil {
			t.Errorf("%s: %d rows, want %d", n.name, len(st.Rows), len(g.state.Rows))
		}
	}
	if got := b.verdicts(); got != "lacking 0 2; complete 0 0" && got != "complete 0 0; lacking 0 2" {
		t.Errorf("stored %q", got)
	}

	// Without the files the verdicts stay, and the one that lacks changes is not used.
	removeAll(t, mem, a.dev.ID, 1, 3)
	for _, restart := range []bool{false, true} {
		if restart {
			b.restart()
		}
		x := b.validSnapshot(stale)
		c := b.wantCheck(x, snapLacking, []uint64{2, 3}, nil)
		if st, gone := b.completed(x, c); gone == nil || st != nil {
			t.Error("used without the segments that changed it")
		}
		b.wantCheck(b.validSnapshot(good), snapComplete, nil, nil)
	}
}

// A device that started from an incomplete snapshot lacks the same changes, and so does
// the snapshot it writes, although it vouches for all it did itself.
func TestCompletenessOfAFollower(t *testing.T) {
	t.Parallel()
	_, a, b, stale, _ := corrected(t)
	c := newNode(t, "c", a.tr)
	a.join(c, acl.RoleBoard)
	c.sync()
	c.startsAgainFrom(stale)
	c.neverFills() // as an app version before #996
	b.member(4, "Dora", "D")
	syncAll(b, c)
	if c.hasMember(2) || c.hasMember(3) || !c.hasMember(4) {
		t.Fatal("c did not start from the incomplete snapshot")
	}
	c.staleSnapshot()
	c.exec(`DELETE FROM sync_snapshot_verdicts`) // such a version remembers nothing
	own := b.validSnapshot(c.newestOwn())
	for _, n := range []*node{a, b, c} {
		n.sync()
		n.wantCheck(own, snapLacking, []uint64{2, 3}, nil)
	}
}

// With a covered segment gone, a snapshot is open as long as nothing else shows that it
// lacks a change. What lies below the gap is not used. It is checked again only once the
// file is back: also another file at its place is read once and with a limit.
func TestCompletenessOpen(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, good := corrected(t)
	putBack := removeAll(t, mem, a.dev.ID, 2, 2)
	g, x := b.validSnapshot(good), b.validSnapshot(stale)
	b.wantCheck(g, snapOpen, nil, []uint64{2})
	c := b.wantCheck(x, snapLacking, []uint64{3}, []uint64{2})
	if st, gone := b.completed(x, c); gone != nil || len(st.Rows) != len(x.state.Rows)+1 {
		t.Errorf("completed in part: %v", gone)
	}
	if got := b.verdicts(); got != "lacking 1 1" {
		t.Errorf("stored %q", got)
	}

	reads := &folderReads{Transport: mem}
	b.eng.Tr = reads
	again := func(segments int) {
		t.Helper()
		b.wantCheck(g, snapOpen, nil, []uint64{2})
		b.wantCheck(x, snapLacking, []uint64{3}, []uint64{2})
		if reads.segments != segments || reads.snapshots != 0 || reads.unlimited != 0 {
			t.Errorf("%d segments and %d snapshots read, %d without a limit, want %d segments", reads.segments, reads.snapshots, reads.unlimited, segments)
		}
	}
	again(0)
	mem.Put(layout.SegmentPath(a.dev.ID, core, 2), []byte("another file"))
	again(2) // once for each of the two snapshots
	again(2)

	// The segment that showed the lack goes too. The snapshot stays lacking, also after a
	// restart, and is not used.
	back3 := removeAll(t, mem, a.dev.ID, 3, 3)
	b.restart()
	c = b.complete(x)
	if c.verdict != snapLacking || !c.gap || len(c.changed) != 1 || c.changed[0].seq != 3 {
		t.Errorf("after both files are gone: %+v", c)
	}
	if _, gone := b.completed(x, c); gone == nil {
		t.Error("used without the segment that changed it")
	}

	putBack()
	back3()
	b.wantCheck(x, snapLacking, []uint64{2, 3}, nil)
	b.wantCheck(g, snapComplete, nil, nil)
	if got := b.verdicts(); got != "lacking 0 2; complete 0 0" && got != "complete 0 0; lacking 0 2" {
		t.Errorf("stored %q", got)
	}
}

// Void segments are passed over. An invalid one ends the stream, so that nothing above
// it counts, and one that cannot be judged yet leaves the snapshot open.
func TestCompletenessOfOtherSegments(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, kinds string
		verdict     snapVerdict
		changed     []uint64
		gap         bool
	}{
		{name: "all count", kinds: "ccc", verdict: snapLacking, changed: []uint64{1, 2, 3}},
		{name: "void", kinds: "cvc", verdict: snapLacking, changed: []uint64{1, 3}},
		{name: "only void", kinds: "vv", verdict: snapComplete},
		{name: "invalid", kinds: "cxc", verdict: snapLacking, changed: []uint64{1}},
		{name: "invalid at the start", kinds: "xcc", verdict: snapComplete},
		{name: "ACL version not there yet", kinds: "clc", verdict: snapLacking, changed: []uint64{1, 3}, gap: true},
		{name: "only one not there yet", kinds: "l", verdict: snapOpen},
		{name: "not there yet above an invalid one", kinds: "xl", verdict: snapComplete},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c := newVoidClub(t, acl.RoleBoard)
			c.write(tc.kinds)
			// r has none of the segments, and names them all.
			b := c.sealed(c.r, c.at(len(tc.kinds)))
			got := c.a.complete(b)
			var changed []uint64
			for _, r := range got.changed {
				changed = append(changed, r.seq)
			}
			slices.Sort(changed)
			if got.verdict != tc.verdict || !slices.Equal(changed, tc.changed) || got.gap != tc.gap || len(got.missing()) != 0 {
				t.Errorf("%s, changed %v, gap %v, want %s, %v, %v", got.verdict, changed, got.gap, tc.verdict, tc.changed, tc.gap)
			}
			want := 1
			if tc.verdict == snapOpen {
				want = 0
			}
			if n := c.a.count(`SELECT COUNT(*) FROM sync_snapshot_verdicts`); n != want {
				t.Errorf("%d verdicts stored, want %d", n, want)
			}
		})
	}
}

// sealed returns a snapshot n signs over streams, with n's state, as it is: a real one
// with such positions would not pass every check of §15.1, which are not meant here.
func (c *voidClub) sealed(n *node, streams map[string]segment.Frontier) *base {
	c.t.Helper()
	path, raw := n.sealSnapshot(core, hlcAt(time.Now(), 1), nil, streams)
	defer n.eng.withKeys()()
	b, err := n.eng.openSnapshot(ctx, core, raw)
	if err != nil || b == nil {
		c.t.Fatalf("open %s: %v", path, err)
	}
	b.path = path
	return b
}

// A missing key leaves the snapshot open until it arrives.
func TestCompletenessWaitsForTheKey(t *testing.T) {
	t.Parallel()
	_, _, b, _, good := corrected(t)
	g := b.validSnapshot(good)
	fetch := b.eng.scopeKey
	have := false
	b.eng.scopeKey = func(ctx context.Context, s db.Scope, epoch uint64) ([]byte, error) {
		if !have {
			return nil, club.ErrMissingKey
		}
		return b.club.ScopeKey(ctx, s, epoch)
	}
	defer func() { b.eng.scopeKey = fetch }()
	reads := &folderReads{Transport: b.tr}
	b.eng.Tr = reads
	b.wantCheck(g, snapOpen, nil, nil)
	first := reads.segments
	b.wantCheck(g, snapOpen, nil, nil)
	if first == 0 || reads.segments != first {
		t.Errorf("%d segments read, then %d more", first, reads.segments-first)
	}
	have = true
	b.wantCheck(g, snapComplete, nil, nil)
}

// A file that cannot be read now counts as missing, and nothing is stored for it. An
// error of the database or the end of the sync is no result at all.
func TestCompletenessReadErrors(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, good := corrected(t)
	x, g := b.validSnapshot(stale), b.validSnapshot(good)
	b.eng.Tr = &failingGet{Transport: mem, path: layout.SegmentPath(a.dev.ID, core, 2)}
	b.wantCheck(g, snapOpen, nil, []uint64{2})
	b.wantCheck(x, snapLacking, []uint64{3}, []uint64{2})
	if got := b.verdicts(); got != "" {
		t.Errorf("stored %q for a file that cannot be read", got)
	}
	// Nor is everything read again on every call.
	reads := &folderReads{Transport: b.eng.Tr}
	b.eng.Tr = reads
	b.wantCheck(g, snapOpen, nil, []uint64{2})
	if reads.segments != 1 {
		t.Errorf("%d segments read, want only the one that cannot be read", reads.segments)
	}

	b.restart()
	b.exec(`ALTER TABLE sync_snapshot_verdicts RENAME TO away`)
	done := b.eng.withKeys()
	if c, err := b.eng.checkComplete(ctx, b.club.Chain(), core, g); err == nil {
		t.Errorf("%s without the table", c.verdict)
	}
	b.exec(`ALTER TABLE away RENAME TO sync_snapshot_verdicts`)
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if c, err := b.eng.checkComplete(stop, b.club.Chain(), core, g); !errors.Is(err, context.Canceled) {
		t.Errorf("%+v, %v after the end of the sync", c, err)
	}
	done()
	if got := b.verdicts(); got != "" || len(b.eng.opens) != 0 {
		t.Errorf("stored %q and %d open ones after an error", got, len(b.eng.opens))
	}

	// What was found stays with the file readable or not, but is not used meanwhile.
	c := b.wantCheck(x, snapLacking, []uint64{2, 3}, nil)
	b.eng.Tr = &failingGet{Transport: mem, path: layout.SegmentPath(a.dev.ID, core, 2)}
	if _, gone := b.completed(x, c); gone == nil || gone.seq != 2 {
		t.Errorf("used although segment 2 cannot be read: %v", gone)
	}
	b.eng.Tr = mem
	if _, gone := b.completed(x, c); gone != nil {
		t.Errorf("not used although all can be read: %v", *gone)
	}
}

// A segment file exchanged for another validly signed one is not the one the snapshot
// names: it counts as missing, and nothing of it is used.
func TestCompletenessReplacedFile(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	b := c.sealed(c.r, c.at(3))
	forged := c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forged", hlcAt(time.Now(), 9), 99)}})
	c.mem.Put(c.path(2), forged)
	got := c.a.wantCheck(b, snapLacking, []uint64{3}, []uint64{2})
	st, gone := c.a.completed(b, got)
	if gone != nil {
		t.Fatal(*gone)
	}
	for _, r := range st.Rows {
		if r.PK["id"] == "forged" {
			t.Error("a change of the exchanged file is in the state")
		}
	}
}

// Changes of a removed device count only on the branch of its stream that leads to its
// cutoff (§13.2 rule 6), also if a snapshot names another one.
func TestCompletenessForkBelowTheCutoff(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccc")
	syncAll(c.a, c.r)
	honest := c.sealed(c.r, c.at(2))
	fork := c.w.craft(craft{scope: core, seq: 2, prev: &c.hashes[0], ops: []op.Op{memberOp("forked", hlcAt(time.Now(), 9), 99)}})
	forked := c.sealed(c.r, map[string]segment.Frontier{c.w.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash(fork))}})
	good, err := c.mem.Get(ctx, c.path(2))
	if err != nil {
		t.Fatal(err)
	}
	c.mem.Put(c.path(2), fork)
	before := c.a.complete(forked)
	if before.verdict != snapLacking || before.changed[0].seq != 2 {
		t.Fatalf("before the removal: %+v", before)
	}
	c.mem.Put(c.path(2), good)
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	c.a.refresh()

	c.a.wantCheck(honest, snapComplete, nil, nil)
	c.mem.Put(c.path(2), fork)
	// The stored result does not hold any more: nothing of the other branch counts. Without
	// the file that shows it, nothing of it is used.
	back3 := removeAll(t, c.mem, c.w.dev.ID, 3, 3)
	if _, gone := c.a.completed(forked, c.a.complete(forked)); gone == nil || gone.seq != 3 {
		t.Errorf("used a branch that nothing ties to the cutoff: %v", gone)
	}
	back3()
	// The real segment 2 may hold what the snapshot lacks, so it is not complete.
	c.a.wantCheck(forked, snapOpen, nil, nil)

	// Without the files up to the cutoff nobody can tell.
	other := c.sealed(c.r, map[string]segment.Frontier{c.w.dev.ID: {Seq: 1, Hash: &c.hashes[0]}})
	c.a.exec(`DELETE FROM sync_snapshot_verdicts`)
	putBack := removeAll(t, c.mem, c.w.dev.ID, 3, 3)
	c.a.restart()
	c.a.wantCheck(other, snapOpen, nil, []uint64{3})
	putBack()
	c.mem.Put(c.path(2), good)
	c.a.wantCheck(other, snapComplete, nil, nil)
}

// A verdict stands only while the ACL version it was found under is accepted: one found
// on a branch that lost says nothing, also if a backup from that time brings it back.
func TestCompletenessOfALostBranch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	own := s.b.writeSnapshot(core, 1, nil)
	v, err := s.b.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.follow(s.b, s.c, s.d)
	s.d.wantCheck(own, snapComplete, nil, nil)
	backup := s.d.backupOf()
	s.choose([]*acl.Version{v}, s.unchanged)
	s.d.sync()
	known := func() *completeness {
		t.Helper()
		c, err := s.d.eng.recallVerdict(ctx, s.d.club.Chain(), own.hash)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	if c := known(); c != nil {
		t.Errorf("after leaving the branch: %s", c.verdict)
	}
	s.d.mustRestore(backup)
	s.d.refresh()
	if s.d.count(`SELECT COUNT(*) FROM sync_snapshot_verdicts`) == 0 {
		t.Fatal("the backup held no verdict")
	}
	if c := known(); c != nil {
		t.Errorf("after the restore: %s", c.verdict)
	}
	s.d.sync()
	s.d.wantCheck(own, snapComplete, nil, nil)
	if c := known(); c == nil || c.verdict != snapComplete {
		t.Errorf("checked again and not stored: %+v", c)
	}
}

// A restore keeps the verdicts of both databases, although the segments are gone.
func TestCompletenessSurvivesRestore(t *testing.T) {
	t.Parallel()
	mem, a, b, stale, good := corrected(t)
	x, g := b.validSnapshot(stale), b.validSnapshot(good)
	b.complete(x)
	backup := b.backupOf()
	b.exec(`DELETE FROM sync_snapshot_verdicts`)
	b.restart()
	b.complete(g)
	removeAll(t, mem, a.dev.ID, 1, 3)
	b.mustRestore(backup)
	b.wantCheck(x, snapLacking, []uint64{2, 3}, nil)
	b.wantCheck(g, snapComplete, nil, nil)
}

// Once a snapshot is known to be complete, a later one is compared with that one and the
// segments in between. If that is not enough, the segments below are read as well, each
// only once.
func TestCompletenessShorterWay(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	first := a.writeSnapshot(core, 1, nil) // segment 3
	reads := &folderReads{Transport: a.tr}
	a.eng.Tr = reads
	read := func(b *base, segments int) *completeness {
		t.Helper()
		reads.segments, reads.unlimited = 0, 0
		c := a.complete(b)
		if reads.segments != segments || reads.unlimited != 0 {
			t.Errorf("%d segments read, %d without a limit, want %d", reads.segments, reads.unlimited, segments)
		}
		return c
	}
	if c := read(first, 3); c.verdict != snapComplete {
		t.Fatal(c.verdict)
	}
	if c := read(first, 0); c.verdict != snapComplete {
		t.Errorf("remembered: %s", c.verdict)
	}
	a.member(4, "Lempel", "Muster")
	a.sync()
	second := a.writeSnapshot(core, 2, nil)
	if c := read(second, 1); c.verdict != snapComplete {
		t.Errorf("by the shorter way: %s", c.verdict)
	}
	// The same with the old segments gone: they were read once.
	a.exec(`DELETE FROM sync_snapshot_verdicts WHERE hash = ?`, second.hash)
	a.member(5, "Bolte", "Muster")
	a.sync()
	third := a.writeSnapshot(core, 3, nil)
	putBack := removeAll(t, a.tr.(*transport.Memory), a.dev.ID, 1, 3)
	if c := read(third, 2); c.verdict != snapComplete {
		t.Errorf("without the old segments: %s", c.verdict)
	}
	putBack()
	// One that holds something else than the segments say takes the long way.
	other := a.writeSnapshot(core, 4, rename("Erika", "Mallory"))
	a.exec(`DELETE FROM sync_snapshot_verdicts WHERE hash = ?`, third.hash)
	if c := read(other, 5); c.verdict != snapComplete {
		t.Errorf("with a made-up value: %s", c.verdict)
	}
}

// rename returns a change of a snapshot that gives a member another name, with the same
// clock.
func rename(from, to string) func(*replica.Snapshot) {
	return func(s *replica.Snapshot) {
		for i := range s.Rows {
			if cell := s.Rows[i].Cells["first_name"]; cell.V == from {
				cell.V = to
				s.Rows[i].Cells["first_name"] = cell
			}
		}
	}
}

// Known limit (§15.1): a made-up value with the clock of the real one is not found. A
// change is applied only with a newer clock, so the snapshot counts as complete.
func TestCompletenessSameClockOtherValue(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.wantCheck(a.writeSnapshot(core, 1, rename("Max", "Mallory")), snapComplete, nil, nil)
}

// A snapshot this device writes from a complete state is remembered as complete in the
// transaction that writes it, also if an old segment is gone, but not under an ACL
// version that is no longer accepted.
func TestCompletenessOfAnOwnSnapshot(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	removeAll(t, a.tr.(*transport.Memory), a.dev.ID, 1, 1)
	b := a.writeSnapshot(core, 1, nil)
	a.wantCheck(b, snapOpen, nil, []uint64{1})
	remember := func(head *acl.Version) {
		t.Helper()
		tx, err := a.conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if err := rememberComplete(ctx, tx, head, core, b.path, b.hash); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	old := a.club.Head()
	if _, err := a.club.ChangeRole(ctx, a.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	remember(old)
	a.wantCheck(b, snapOpen, nil, []uint64{1})
	remember(a.club.Head())
	a.wantCheck(b, snapComplete, nil, nil)
	a.restart()
	a.wantCheck(b, snapComplete, nil, nil)
}

// A device that looked for missing changes already checks no snapshot in a sync. Only its
// own ones it remembers when it writes them.
func TestCompletenessNotPartOfASync(t *testing.T) {
	t.Parallel()
	_, a, b, _, good := corrected(t)
	syncAll(a, b)
	if got := a.rows(`SELECT path, verdict FROM sync_snapshot_verdicts`); got != "path="+good+" verdict=complete \n" || b.verdicts() != "" {
		t.Errorf("stored %q and %q", got, b.verdicts())
	}
}
