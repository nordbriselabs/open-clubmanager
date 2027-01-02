package engine

import (
	"crypto/rand"
	"crypto/sha256"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file start the scopes of a pinned enrollment checkpoint
// (ADR 0005, sections 6 and 7). The admin a writes three segments of
// members.core (replayClub); the joining device j pins a checkpoint that a
// test edits before it is written.

// admitPinned is admit with a checkpoint edited by edit before it is signed.
func (n *node) admitPinned(m *node, role string, edit func(cp *checkpoint.Checkpoint)) {
	n.t.Helper()
	inv, err := n.club.CreateInvite(ctx, role, "", 0)
	if err != nil {
		n.t.Fatal(err)
	}
	c, err := club.Join(ctx, m.conn, m.dev, m.tr, inv.Code, "Person "+m.name, "Laptop")
	if err != nil {
		n.t.Fatalf("%s join: %v", m.name, err)
	}
	m.attach(c)
	safety, err := clubtest.Exchange(ctx, n.club, c)
	if err != nil {
		n.t.Fatalf("%s exchange: %v", m.name, err)
	}
	ap, err := n.club.Approve(ctx, m.dev.ID, safety)
	if err != nil {
		n.t.Fatal(err)
	}
	cp, err := clubtest.Checkpoint(n.club, m.dev.ID, ap.RequestHash)
	if err != nil {
		n.t.Fatal(err)
	}
	if edit != nil {
		edit(cp)
	}
	code, err := clubtest.Write(ctx, n.club, n.tr, cp)
	if err != nil {
		n.t.Fatal(err)
	}
	if _, err := clubtest.Complete(ctx, m.club, code); err != nil {
		n.t.Fatalf("%s checkpoint: %v", m.name, err)
	}
	n.refresh()
}

// floors returns the floors equal to frontiers.
func floors(t *testing.T, frontiers map[string]segment.Frontier) map[string]checkpoint.Floor {
	t.Helper()
	out := map[string]checkpoint.Floor{}
	for d, fr := range frontiers {
		f := checkpoint.Floor{Seq: fr.Seq}
		if fr.Seq > 0 {
			sum, err := wire.ParseHash(*fr.Hash)
			if err != nil {
				t.Fatal(err)
			}
			f.Hash = &sum
		}
		out[d] = f
	}
	return out
}

// pinSnapshot returns an edit that pins b for members.core, with floors fl
// (the header frontiers of b when nil).
func pinSnapshot(t *testing.T, tr transport.Transport, b *base, fl map[string]checkpoint.Floor) func(*checkpoint.Checkpoint) {
	t.Helper()
	raw, err := tr.Get(ctx, b.path)
	if err != nil {
		t.Fatal(err)
	}
	if fl == nil {
		fl = floors(t, b.hdr.Streams)
	}
	ref := &checkpoint.SnapshotRef{Path: b.path, Hash: sha256.Sum256(raw)}
	return func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindSnapshot, Snapshot: ref, Frontiers: fl}
	}
}

// segmentFloor returns the floor at segment seq of a's members.core stream.
func segmentFloor(t *testing.T, a *node, seq uint64) checkpoint.Floor {
	t.Helper()
	raw, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq))
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	return checkpoint.Floor{Seq: seq, Hash: &sum}
}

// coreBase returns the snapshot members.core of n started from, "" if none.
func (n *node) coreBase() string {
	n.t.Helper()
	var path string
	n.conn.QueryRow(`SELECT snapshot FROM sync_scopes WHERE scope = ?`, db.ScopeMembersCore).Scan(&path)
	return path
}

// wantStarts checks that the run reported exactly want.
func wantStarts(t *testing.T, rep *Report, want ScopeStart) {
	t.Helper()
	if len(rep.Starts) != 1 || !reflect.DeepEqual(rep.Starts[0], want) {
		t.Errorf("starts %+v, want %+v", rep.Starts, want)
	}
}

// wantIncomplete checks that members.core is incomplete for want, and that
// the other scopes started.
func wantIncomplete(t *testing.T, j *node, rep *Report, want ScopeStart) {
	t.Helper()
	want.Scope = db.ScopeMembersCore
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v, want only members.core", rep.Incomplete)
	}
	wantStarts(t, rep, want)
	if base := j.coreBase(); base != "" {
		t.Errorf("members.core started from %s", base)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 0 {
		t.Errorf("%d members without a base", n)
	}
}

// wantStarted checks that members.core started from path with the three
// members, and that no other scope is incomplete.
func wantStarted(t *testing.T, j *node, rep *Report, path string) {
	t.Helper()
	if len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v", rep.Incomplete)
	}
	if base := j.coreBase(); base != path {
		t.Errorf("members.core started from %q, want %q", base, path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 3 {
		t.Errorf("%d members, want 3", n)
	}
}

// pinnedClub is replayClub with the joining node j on the same folder.
func pinnedClub(t *testing.T) (a, j *node) {
	t.Helper()
	a = replayClub(t)
	return a, newNode(t, "j", a.tr)
}

// The pinned snapshot is the base: its hash matches, it passes §15.1, the
// replay of the retained segments from the older initial snapshot equals it.
func TestPinnedSnapshotStartsScope(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	rep := j.sync()
	if len(rep.Starts) != 0 {
		t.Errorf("starts %+v", rep.Starts)
	}
	wantStarted(t, j, rep, c.path)
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 3 {
		t.Errorf("stream of a: %s at %d, want ok at 3", st, seq)
	}
}

// After compaction deleted the covered segments, the pinned snapshot is
// accepted under the trust assumption (§15.1, ADR 0004 section 10).
func TestPinnedSnapshotCompactedSegments(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	for seq := uint64(1); seq <= 3; seq++ {
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
			t.Fatal(err)
		}
	}
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	wantStarted(t, j, j.sync(), c.path)
}

// A pinned snapshot that differs from the replay of its retained history
// leaves the scope incomplete with a warning naming its author; neither the
// initial snapshot nor a newer honest one is used instead.
func TestPinnedSnapshotReplayDifferent(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, mallory)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	a.writeSnapshot(db.ScopeMembersCore, 2, nil)
	j.wantContradiction(j.sync(), c.path, a.initialSnapshot(core), a, a)
}

// A covered segment that is in the folder but does not verify: the replay
// cannot be compared, so the scope waits, without a warning that a folder
// writer could provoke.
func TestPinnedSnapshotReplayUnverified(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	a.tr.(*transport.Memory).Put(layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2), []byte("partial"))
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartReplayUnverified})
}

// A pinned checkpoint that cannot be read back fails the sync run; nothing
// is started from a guess.
func TestPinnedCheckpointUnreadable(t *testing.T) {
	a, j := pinnedClub(t)
	a.admitPinned(j, acl.RoleBoard, nil)
	j.exec(`UPDATE sync_club SET checkpoint_body = CAST('{}' AS BLOB)`)
	if _, err := j.eng.Sync(ctx); err == nil {
		t.Fatal("sync with an unreadable pinned checkpoint succeeded")
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_scopes`); n != 0 {
		t.Errorf("%d scopes started", n)
	}
}

// Other bytes at the pinned path: not used, warning, and never the older
// initial snapshot.
func TestPinnedSnapshotSwapped(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	forged := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
	raw, err := a.tr.Get(ctx, forged.path)
	if err != nil {
		t.Fatal(err)
	}
	a.tr.(*transport.Memory).Put(c.path, raw)
	// Only the swapped file is left; with forged.path it would be a valid
	// replacement.
	if err := a.tr.Delete(ctx, forged.path); err != nil {
		t.Fatal(err)
	}
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true})
}

// A missing pinned snapshot leaves the scope incomplete without a warning,
// unless a replacement meets every rule of ADR 0005 section 7.
func TestPinnedSnapshotMissing(t *testing.T) {
	t.Parallel()
	t.Run("no replacement", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedMissing})
	})
	t.Run("replacement", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedMissing, Replacement: r.path})
		wantStarted(t, j, rep, r.path)
	})
	// The replacement names an ACL version before the pinned one.
	t.Run("replacement outside the chain", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if r.hdr.ACLVersion >= a.club.Head().ACL.Version {
			t.Fatalf("replacement at ACL version %d", r.hdr.ACLVersion)
		}
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedMissing})
	})
	// The replacement's frontier is below the floor.
	t.Run("replacement below a floor", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		fr := c.hdr.Streams[a.dev.ID]
		raw, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, fr.Seq-1))
		if err != nil {
			t.Fatal(err)
		}
		a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, map[string]segment.Frontier{
			a.dev.ID: {Seq: fr.Seq - 1, Hash: ptrTo(wire.Hash(raw))},
		})
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedMissing})
	})
}

// A pinned snapshot whose header names a floor's seq with another hash, or
// is beyond a floor, is not used, with a warning.
func TestPinnedSnapshotAgainstFloors(t *testing.T) {
	t.Run("other hash at a floor", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		other := segmentFloor(t, a, 2)
		other.Seq = 3
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, map[string]checkpoint.Floor{a.dev.ID: other}))
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartFloorHash, SecurityWarning: true, Author: a.dev.ID})
	})
	t.Run("header beyond a floor", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, map[string]checkpoint.Floor{a.dev.ID: segmentFloor(t, a, 2)}))
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
	})
	// A replacement whose header hash differs at a floor is not used either.
	t.Run("replacement with other hash at a floor", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		// The replacement claims segment 2 at seq 3, which is the floor.
		raw, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2))
		if err != nil {
			t.Fatal(err)
		}
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 3)); err != nil {
			t.Fatal(err)
		}
		r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, map[string]segment.Frontier{
			a.dev.ID: {Seq: 3, Hash: ptrTo(wire.Hash(raw))},
		})
		// The reason stays the pinned snapshot's, without a warning; the
		// warning names the replacement's author.
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedMissing, ReplacementIssues: []ReplacementIssue{
			{Path: r.path, Reason: StartFloorHash, SecurityWarning: true, Author: a.dev.ID},
		}})
	})
}

// A swapped pinned snapshot keeps its reason when the replacement then
// fails the replay comparison; the replacement's warning is listed apart.
func TestPinnedSnapshotSwappedReplacementDifferent(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
	r := a.writeSnapshot(db.ScopeMembersCore, 2, mallory)
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true, ReplacementIssues: []ReplacementIssue{
		{Path: r.path, Reason: StartReplayDifferent, SecurityWarning: true, Author: a.dev.ID,
			Contradiction: &Contradiction{Path: r.path, Author: a.dev.ID, BasePath: a.initialSnapshot(core), BaseAuthor: a.dev.ID}},
	}})
}

// A replacement is never older than the pinned snapshot, even when it names
// an ACL version at or after the pinned one and reaches every floor.
func TestPinnedReplacementNeverOlder(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		older bool
	}{{"older", true}, {"newer", false}} {
		t.Run(tc.name, func(t *testing.T) {
			a, j := pinnedClub(t)
			c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
			a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
			if err := a.tr.Delete(ctx, c.path); err != nil {
				t.Fatal(err)
			}
			pinned, _ := layout.Parse(c.path)
			hlc := hlcAt(time.Now().Add(time.Second), 0)
			if tc.older {
				hlc = hlcAt(time.Now().Add(-time.Hour), 0)
			}
			if (hlc < pinned.HLC) != tc.older {
				t.Fatalf("HLC %s against the pinned %s", hlc, pinned.HLC)
			}
			r := a.writeSnapshotHLC(db.ScopeMembersCore, hlc, nil, a.frontiers(db.ScopeMembersCore))
			if r.hdr.ACLVersion < a.club.Head().ACL.Version {
				t.Fatalf("replacement at ACL version %d", r.hdr.ACLVersion)
			}
			rep := j.sync()
			if tc.older {
				wantIncomplete(t, j, rep, ScopeStart{Reason: StartPinnedMissing})
				return
			}
			wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedMissing, Replacement: r.path})
			wantStarted(t, j, rep, r.path)
		})
	}
}

// mallory renames member Max in a snapshot: a forged state.
func mallory(s *replica.Snapshot) {
	for i := range s.Rows {
		if r := &s.Rows[i]; r.T == "members" && r.Cells["first_name"].V == "Max" {
			cell := r.Cells["first_name"]
			cell.V = "Mallory"
			r.Cells["first_name"] = cell
		}
	}
}

// kind "streams": the base is the oldest valid usable snapshot on the pinned
// chain; without one the scope waits without a warning.
func TestPinnedStreams(t *testing.T) {
	t.Run("initial snapshot", func(t *testing.T) {
		a, j := pinnedClub(t)
		a.admitPinned(j, acl.RoleBoard, nil)
		rep := j.sync()
		if len(rep.Starts) != 0 {
			t.Errorf("starts %+v", rep.Starts)
		}
		wantStarted(t, j, rep, a.initialSnapshot(db.ScopeMembersCore))
	})
	t.Run("no base", func(t *testing.T) {
		a, j := pinnedClub(t)
		if err := a.tr.Delete(ctx, a.initialSnapshot(db.ScopeMembersCore)); err != nil {
			t.Fatal(err)
		}
		a.admitPinned(j, acl.RoleBoard, nil)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartNoBase})
	})
	// A snapshot whose continuation has a gap is not usable.
	t.Run("no usable base", func(t *testing.T) {
		a, j := pinnedClub(t)
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)); err != nil {
			t.Fatal(err)
		}
		a.admitPinned(j, acl.RoleBoard, nil)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartNoBase})
	})
}

// kind "streams": the oldest candidate names a floor's seq with another
// hash, so it is not used and the scope starts from a replacement that
// meets section 7; the reason and author stay the refused candidate's.
func TestPinnedStreamsFloorHashThenReplacement(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	// The floor at seq 2 carries the hash of segment 1.
	floor := segmentFloor(t, a, 1)
	floor.Seq = 2
	a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams,
			Frontiers: map[string]checkpoint.Floor{a.dev.ID: floor}}
	})
	// x names segment 2 at seq 2, against the floor; it is older than every
	// other snapshot, so it is the first candidate.
	seg2, err := a.tr.Get(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2))
	if err != nil {
		t.Fatal(err)
	}
	x := a.writeSnapshotHLC(db.ScopeMembersCore, hlcAt(time.Now().Add(-time.Hour), 0), nil, map[string]segment.Frontier{
		a.dev.ID: {Seq: 2, Hash: ptrTo(wire.Hash(seg2))},
	})
	if a.initialSnapshot(db.ScopeMembersCore) != x.path {
		t.Fatalf("%s is not the oldest snapshot", x.path)
	}
	// r is at seq 3, beyond the floor, at the head ACL version.
	r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
	rep := j.sync()
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartFloorHash, SecurityWarning: true,
		Author: a.dev.ID, Replacement: r.path})
	if base := j.coreBase(); base != r.path {
		t.Errorf("members.core started from %q, want %q", base, r.path)
	}
	// r is beyond the floor, but segment 2 is still in the folder, signed by
	// a, with another hash than the floor: the floor is not reached (rule 2
	// of ADR 0005 section 6), with a warning naming a.
	if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	want := []FloorFork{{Scope: db.ScopeMembersCore, Device: a.dev.ID, Seq: 2}}
	if !slices.Equal(rep.FloorForks, want) {
		t.Errorf("floor forks %+v, want %+v", rep.FloorForks, want)
	}
	// The fork is proven and stored: once a folder writer deletes segment
	// 2, the floor is still not reached and every sync warns again, also
	// after a restart.
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 2)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		rep = j.sync()
		if !slices.Equal(rep.Incomplete, []db.Scope{db.ScopeMembersCore}) {
			t.Errorf("incomplete %v after the file was deleted, want members.core", rep.Incomplete)
		}
		if !slices.Equal(rep.FloorForks, want) {
			t.Errorf("floor forks %+v after the file was deleted, want %+v", rep.FloorForks, want)
		}
		wantFloor(t, j, a.dev.ID, 2, false)
		j.attach(j.club)
	}
}

// A pinned snapshot with purge marks while their application is gated
// waits, without a warning and without falling back to a newer snapshot.
func TestPinnedSnapshotBaseWaiting(t *testing.T) {
	mem := transport.NewMemory()
	a, j := newNode(t, "a", mem), newNode(t, "j", mem)
	a.create()
	snapshotsWithMarks(t, mem, a, newNode(t, "w", transport.NewMemory()).dev.ID)
	path := layout.SnapshotPath(db.ScopeMembersCore, 1, "000000000001-0000", a.dev.ID)
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindSnapshot,
			Snapshot:  &checkpoint.SnapshotRef{Path: path, Hash: sha256.Sum256(raw)},
			Frontiers: map[string]checkpoint.Floor{}}
	})
	// A newer valid snapshot without marks lies beside it.
	a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartBaseWaiting})
}

// Once the accepted chain no longer holds the pinned ACL version with its
// hash, no base is used, not even the valid pinned snapshot.
func TestPinnedChainLeft(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	var body []byte
	if err := j.conn.QueryRow(`SELECT checkpoint_body FROM sync_club WHERE id = 1`).Scan(&body); err != nil {
		t.Fatal(err)
	}
	cp, err := checkpoint.DecodeBody(body)
	if err != nil {
		t.Fatal(err)
	}
	cp.ACL.Hash[0] ^= 1
	if body, err = cp.MarshalBody(); err != nil {
		t.Fatal(err)
	}
	j.exec(`UPDATE sync_club SET checkpoint_body = ?`, body)
	rep := j.sync()
	if len(rep.Incomplete) == 0 {
		t.Fatal("no scope incomplete")
	}
	for _, st := range rep.Starts {
		if st.Reason != StartChainLeft || st.SecurityWarning || st.Replacement != "" || len(st.ReplacementIssues) != 0 {
			t.Errorf("start %+v, want %s", st, StartChainLeft)
		}
	}
	if !slices.ContainsFunc(rep.Starts, func(st ScopeStart) bool { return st.Scope == db.ScopeMembersCore }) {
		t.Errorf("starts %+v without members.core", rep.Starts)
	}
	if len(rep.Starts) != len(rep.Incomplete) {
		t.Errorf("starts %+v, incomplete %v", rep.Starts, rep.Incomplete)
	}
	if base := j.coreBase(); base != "" {
		t.Errorf("members.core started from %s", base)
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_scopes`); n != 0 {
		t.Errorf("%d scopes started", n)
	}
}

// A scope key that cannot be unwrapped after pinning leaves the scope
// incomplete with a security warning (the person informs the admin device).
func TestPinnedScopeKeyNotUnwrapped(t *testing.T) {
	s := db.ScopeMembersCore
	for _, tc := range []struct {
		name    string
		wrapped func(t *testing.T, j *node) []byte // nil: no file
	}{
		{"missing", func(*testing.T, *node) []byte { return nil }},
		{"not decryptable", func(t *testing.T, _ *node) []byte {
			b := make([]byte, 200)
			rand.Read(b)
			return b
		}},
		{"replaced", func(t *testing.T, j *node) []byte {
			k, err := keys.New()
			if err != nil {
				t.Fatal(err)
			}
			w, err := keys.Wrap(k, j.club.Head().Device(j.dev.ID).AgeRecipient)
			if err != nil {
				t.Fatal(err)
			}
			return w
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, j := pinnedClub(t)
			a.admitPinned(j, acl.RoleBoard, nil)
			path := layout.KeyPath(s, 1, j.dev.ID)
			if err := a.tr.Delete(ctx, path); err != nil {
				t.Fatal(err)
			}
			if w := tc.wrapped(t, j); w != nil {
				if err := a.tr.Create(ctx, path, w); err != nil {
					t.Fatal(err)
				}
			}
			j.exec(`DELETE FROM sync_keys WHERE scope = ?`, s)
			wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartScopeKey, SecurityWarning: true})
		})
	}
}

// A scope without an entry in the pinned checkpoint (gained later), and
// every scope of a device without one, starts from the oldest valid
// snapshot as before (§15.1).
func TestUnpinnedScopeStartsFromOldest(t *testing.T) {
	a, j := pinnedClub(t)
	c := a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil || cp == nil {
		t.Fatalf("pinned checkpoint %v, %v", cp, err)
	}
	if cp.Scopes[db.ScopeMembersCore].Snapshot.Path != c.path {
		t.Fatalf("pinned %+v", cp.Scopes[db.ScopeMembersCore])
	}
	delete(cp.Scopes, db.ScopeMembersCore)
	j.eng.keys = map[keyRef][]byte{}
	for _, pinned := range []*checkpoint.Checkpoint{cp, nil} {
		rep := &Report{}
		ok, err := j.eng.ensureBase(ctx, j.club.Chain(), pinned, db.ScopeMembersCore, rep)
		if err != nil || !ok {
			t.Fatalf("ensureBase: %v, %v", ok, err)
		}
		if base := j.coreBase(); base != a.initialSnapshot(db.ScopeMembersCore) {
			t.Errorf("members.core started from %q, want the initial snapshot", base)
		}
		j.exec(`DELETE FROM sync_streams`)
		j.exec(`DELETE FROM sync_scopes`)
		j.exec(`DELETE FROM members`)
	}
	// The creator has no pinned checkpoint.
	if cp, err := a.club.PinnedCheckpoint(ctx); err != nil || cp != nil {
		t.Errorf("creator's pinned checkpoint %v, %v", cp, err)
	}
}

// The purge marks of a pinned snapshot are listed as for every takeover
// without replay, and a joining admin device warns about them.
func TestPinnedSnapshotPurgeMarksListed(t *testing.T) {
	openPurgeGate(t)
	mem := transport.NewMemory()
	a, r := newNode(t, "a", mem), newNode(t, "r", mem)
	a.create()
	snapshotsWithMarks(t, mem, a, newNode(t, "w", transport.NewMemory()).dev.ID)
	a.admitPinned(r, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		for _, s := range []db.Scope{db.ScopeMembersCore, db.ScopeMembersBank} {
			path := layout.SnapshotPath(s, 1, "000000000001-0000", a.dev.ID)
			raw, err := mem.Get(ctx, path)
			if err != nil {
				t.Fatal(err)
			}
			cp.Scopes[s] = checkpoint.Scope{Kind: checkpoint.KindSnapshot,
				Snapshot:  &checkpoint.SnapshotRef{Path: path, Hash: sha256.Sum256(raw)},
				Frontiers: map[string]checkpoint.Floor{}}
		}
	})
	rep := r.sync()
	if len(rep.Starts) != 0 || len(rep.Incomplete) != 0 {
		t.Fatalf("starts %+v, incomplete %v", rep.Starts, rep.Incomplete)
	}
	list := purgeListOf(t, r)
	if len(list) != 4 {
		t.Fatalf("%d entries, want 4: %+v", len(list), list)
	}
	warned := 0
	for _, e := range list {
		if e.Warning {
			warned++
		}
	}
	if warned == 0 {
		t.Error("admin device shows no warning")
	}
}
