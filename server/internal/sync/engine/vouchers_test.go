package engine

import (
	"errors"
	"math"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A floor of an earlier approval stands as long as one device that vouched for it counts
// (§8.4, "Floors of earlier approvals").

// revokes lets n revoke m, with the cutoffs it knows.
func (n *node) revokes(m *node) {
	n.t.Helper()
	n.refresh()
	if _, err := n.club.Revoke(ctx, m.dev.ID, nil); err != nil {
		n.t.Fatal(err)
	}
}

// Two admin devices vouched for the same position. Removing one leaves the other.
func TestApproveEarlierFloorOfSecondAuthor(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	fr := c.a.frontiers(core) // as listed while the files are there
	low := segmentFloor(t, c.b, 1)
	floor := segmentFloor(t, c.b, 2)
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, floor)
	c.a.refresh()
	y := newNode(t, "y", c.mem)
	c.a.admit(y, acl.RoleBoard)
	y.sync()
	path := y.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Minute), 1), nil, fr).path
	c.x.refresh()
	sc := c.x.approves(c.mem).Scopes[core]
	wantPinned(t, c.mem, sc, path)
	wantIssued(t, sc, c.b.dev.ID, floor)

	mustDelete(t, c.mem, path)
	mustDelete(t, c.mem, layout.SegmentPath(c.b.dev.ID, core, 2))
	c.x.revokes(c.a)
	c.x.wantNotApproved(c.mem, ErrSnapshotGap)
	// Nobody who vouched for it is left.
	c.x.revokes(y)
	wantIssued(t, c.x.approves(c.mem).Scopes[core], c.b.dev.ID, low)
}

// verifiedClub is a club in which x verified b's stream up to 2 itself and named it at 3
// in an approval, as a's snapshot says. Then x went back to a backup with b at 1, and
// b's segments 2 and 3 are gone.
func verifiedClub(t *testing.T) (a, x, b *node, mem *transport.Memory, putBack func()) {
	t.Helper()
	a, x, b, _, _ = cutoffClub(t)
	mem = a.tr.(*transport.Memory)
	backup := x.backupOf()
	x.sync()
	b.member(6, "Third", "Of B")
	b.sync()
	a.sync()
	path := a.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Second), 0), nil, a.frontiers(core)).path
	if _, seq := x.stream(b.dev.ID, core); seq != 2 {
		t.Fatalf("x holds b's stream at %d, want 2", seq)
	}
	sc := x.approves(mem).Scopes[core]
	wantPinned(t, mem, sc, path)
	wantIssued(t, sc, b.dev.ID, segmentFloor(t, b, 3))
	f := branchClub{t: t, mem: mem}
	back2, back3 := f.remove(layout.SegmentPath(b.dev.ID, core, 2)), f.remove(layout.SegmentPath(b.dev.ID, core, 3))
	x.mustRestore(backup)
	return a, x, b, mem, func() { back2(); back3() }
}

// What this device verified itself is not hidden by a higher position of a snapshot.
func TestApproveEarlierFloorVerifiedItself(t *testing.T) {
	t.Parallel()
	a, x, b, mem, putBack := verifiedClub(t)
	x.sync()
	x.revokes(a)
	if _, seq := x.stream(b.dev.ID, core); seq != 1 {
		t.Fatalf("x holds b's stream at %d, want 1", seq)
	}
	x.wantNotApproved(mem, ErrSnapshotGap)
	putBack()
	x.sync()
	wantIssued(t, x.approves(mem).Scopes[core], b.dev.ID, segmentFloor(t, b, 3))
}

// A snapshot that names another segment where this device verified one before it went
// back to a backup is a conflict, as it was then. Removing its author or the device of
// the stream ends it.
func TestApproveConflictWithEarlierFloor(t *testing.T) {
	t.Parallel()
	for _, way := range []string{"author removed", "stream removed", "only the files are back"} {
		t.Run(way, func(t *testing.T) {
			t.Parallel()
			a, x, b, _, _ := cutoffClub(t)
			mem := a.tr.(*transport.Memory)
			backup := x.backupOf()
			x.sync()
			wantIssued(t, x.approves(mem).Scopes[core], b.dev.ID, segmentFloor(t, b, 2))
			fr := a.frontiers(core)
			other := wire.Hash([]byte("another segment"))
			fr[b.dev.ID] = segment.Frontier{Seq: 2, Hash: &other}
			f := branchClub{t: t, mem: mem}
			putBack := f.remove(layout.SegmentPath(b.dev.ID, core, 2))
			x.mustRestore(backup)
			x.sync()
			a.sealSnapshot(core, hlcAt(time.Now().Add(time.Minute), 0), nil, fr)
			sc, err := x.startOf(core, x.club.Chain())
			var nr *ScopeNotReadyError
			if !errors.Is(err, ErrSnapshotConflict) || !errors.As(err, &nr) || nr.Author != a.dev.ID {
				t.Fatalf("start %+v, %v, want a conflict by a", sc, err)
			}
			switch way {
			case "author removed":
				putBack()
				x.sync()
				x.revokes(a)
			case "stream removed":
				x.revokes(b)
			default:
				putBack()
				x.sync()
				x.wantNotApproved(mem, ErrSnapshotConflict)
				return
			}
			x.approves(mem)
		})
	}
}

// Once the device has read the stream again, its present position decides over the one
// it noted.
func TestApproveEarlierFloorOtherHash(t *testing.T) {
	t.Parallel()
	a, x, b, _, _ := cutoffClub(t)
	mem := a.tr.(*transport.Memory)
	x.sync()
	x.approves(mem)
	x.exec(`INSERT INTO sync_start_floors VALUES (?1, ?2, ?3, 2, ?4) ON CONFLICT DO UPDATE SET seq = 2, hash = ?4`,
		core, b.dev.ID, x.dev.ID, wire.Hash([]byte("another segment")))
	wantIssued(t, x.approves(mem).Scopes[core], b.dev.ID, segmentFloor(t, b, 2))
}

// A position this device took over from the snapshot it started from is not one it
// verified: if that is made up, it does not count any more once the author is removed,
// also if it is stored wrongly or not at all what the snapshot covers.
func TestApproveEarlierFloorOfBase(t *testing.T) {
	t.Parallel()
	for _, stored := range []string{"as loaded", "too low", "not known"} {
		t.Run(stored, func(t *testing.T) {
			t.Parallel()
			testFloorOfBase(t, stored)
		})
	}
}

// madeUpBase returns a club in which j started from a snapshot of a that names b's
// stream, which has one segment, at a made-up position. fr are the positions it names.
func madeUpBase(t *testing.T) (a, b, j *node, mem *transport.Memory, fr map[string]segment.Frontier) {
	t.Helper()
	a, j = pinnedClub(t)
	mem = a.tr.(*transport.Memory)
	b = newNode(t, "b", mem)
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	b.member(4, "First", "Of B")
	b.sync()
	a.sync()
	fr = a.frontiers(core)
	hash := wire.Hash([]byte("made up"))
	fr[b.dev.ID] = segment.Frontier{Seq: 1000, Hash: &hash}
	path, _ := a.sealSnapshot(core, hlcAt(time.Now().Add(time.Second), 0), nil, fr)
	if _, err := a.eng.Approve(ctx, j.dev.ID, a.request(j, acl.RoleBoard)); err != nil {
		t.Fatal(err)
	}
	a.finish(j)
	j.sync()
	if _, seq := j.stream(b.dev.ID, core); j.coreBase() != path || seq != 1000 {
		t.Fatalf("base %s, b's stream at %d", j.coreBase(), seq)
	}
	return a, b, j, mem, fr
}

func testFloorOfBase(t *testing.T, stored string) {
	t.Helper()
	a, b, j, mem, _ := madeUpBase(t)
	low, first := segmentFloor(t, b, 1), a.frontiers(core)[b.dev.ID].Hash
	switch stored {
	case "too low":
		j.exec(`UPDATE sync_scopes SET assumed = '{}' WHERE scope = ?`, core)
	case "not known":
		j.exec(`UPDATE sync_scopes SET assumed = NULL WHERE scope = ?`, core)
	}
	j.approves(mem)
	if got := j.count(`SELECT COUNT(*) FROM sync_start_floors WHERE device_id = ? AND author = ?`, b.dev.ID, j.dev.ID); got != 0 {
		t.Errorf("noted as verified by j: %s", j.startFloors())
	}
	// As after going back to a backup from before that base.
	j.exec(`UPDATE sync_streams SET seq = 1, hash = ? WHERE device_id = ? AND scope = ?`, *first, b.dev.ID, core)
	j.revokes(a)
	wantIssued(t, j.approves(mem).Scopes[core], b.dev.ID, low)
}

// A position no device can store makes the snapshot invalid: it stops neither a sync nor
// an approval. The highest one that can be stored is noted like any other, and does not
// count once its author is removed.
func TestApproveHugePosition(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		seq    uint64
		pinned bool
	}{{"2^63-1", math.MaxInt64, true}, {"2^63", 1 << 63, false}, {"2^64-1", math.MaxUint64, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a, x, b, _, _ := cutoffClub(t)
			mem := a.tr.(*transport.Memory)
			x.sync()
			floor := segmentFloor(t, b, 2)
			fr := a.frontiers(core)
			hash := wire.Hash([]byte("made up"))
			fr[b.dev.ID] = segment.Frontier{Seq: tc.seq, Hash: &hash}
			path, _ := a.sealSnapshot(core, hlcAt(time.Now().Add(time.Second), 0), nil, fr)
			x.sync()
			sc := x.approves(mem).Scopes[core]
			if got := sc.Snapshot != nil && sc.Snapshot.Path == path; got != tc.pinned {
				t.Errorf("pinned: %v, want %v", got, tc.pinned)
			}
			if !tc.pinned {
				wantIssued(t, sc, b.dev.ID, floor)
			}
			mustDelete(t, mem, path)
			if tc.pinned {
				x.wantNotApproved(mem, ErrSnapshotGap)
			}
			x.revokes(a)
			wantIssued(t, x.approves(mem).Scopes[core], b.dev.ID, floor)
		})
	}
}

// The refusal names the device that alone vouches for the position, as it may have made
// it up, but none if this device or another one vouches for it too.
func TestGapNamesOnlyVoucher(t *testing.T) {
	t.Parallel()
	c := newLateClub(t)
	c.approved()
	refusal := func() string {
		t.Helper()
		_, err := c.x.startOf(core, c.x.club.Chain())
		if !errors.Is(err, ErrSnapshotGap) {
			t.Fatalf("error %v", err)
		}
		return err.Error()
	}
	if msg := refusal(); !strings.Contains(msg, "only device "+c.a.dev.ID) {
		t.Errorf("%q does not name a", msg)
	}
	c.x.exec(`INSERT INTO sync_start_floors SELECT scope, device_id, ?, seq, hash FROM sync_start_floors WHERE device_id = ? AND author = ?
		ON CONFLICT DO UPDATE SET seq = excluded.seq, hash = excluded.hash`, c.x.dev.ID, c.b.dev.ID, c.a.dev.ID)
	if msg := refusal(); strings.Contains(msg, "only device") {
		t.Errorf("%q names a", msg)
	}
}
