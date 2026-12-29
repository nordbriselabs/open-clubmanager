package engine

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file pin a checkpoint whose floor for the board device b
// lies above the cutoff another admin later revokes b at (ADR 0005 section
// 6: for a device revoked in the latest ACL the floor is the lower of the
// pinned seq and its cutoff, with the cutoff's hash when the cutoff is
// lower). The admin a pins b at seq 2; the admin x saw b only up to seq 1
// and revokes it there.

// cutoffClub sets up a, x and b, with b's members.core stream at seq 2 in
// the folder and on a, and at seq 1 on x. a writes the snapshot c (b at 2).
func cutoffClub(t *testing.T) (a, x, b, j *node, c *base) {
	t.Helper()
	a, j = pinnedClub(t)
	x = newNode(t, "x", a.tr)
	a.admit(x, acl.RoleBoard)
	b = newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	syncAll(a, x, b)
	b.member(4, "First", "Cutoff")
	b.sync()
	x.sync()
	b.member(5, "Second", "Beyond")
	b.sync()
	a.sync()
	if seq := a.frontiers(db.ScopeMembersCore)[b.dev.ID].Seq; seq != 2 {
		t.Fatalf("b's stream at %d, want 2", seq)
	}
	return a, x, b, j, a.writeSnapshot(db.ScopeMembersCore, 1, nil)
}

// revokeOnX revokes b on x, which applied b's stream only up to seq 1, so
// the cutoff of members.core is seq 1, below the floor a pinned.
func revokeOnX(t *testing.T, x, b *node) {
	t.Helper()
	x.refresh()
	v, err := x.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; c.Seq != 1 {
		t.Fatalf("cutoff of members.core at %d, want 1", c.Seq)
	}
}

// replacementOnX writes x's snapshot with a's stream at 3 and b's at seq 1,
// with hash bHash at seq 1 (the real one when ""), and returns its path.
// Only the honest one is checked to pass §15.1.
func replacementOnX(t *testing.T, a, x, b *node, bHash string) string {
	t.Helper()
	fr := map[string]segment.Frontier{a.dev.ID: a.frontiers(db.ScopeMembersCore)[a.dev.ID]}
	if bHash != "" {
		fr[b.dev.ID] = segment.Frontier{Seq: 1, Hash: ptrTo(bHash)}
		path, _ := x.sealSnapshot(db.ScopeMembersCore, hlcAt(time.Now(), 2), nil, fr)
		return path
	}
	raw, err := a.tr.Get(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 1))
	if err != nil {
		t.Fatal(err)
	}
	fr[b.dev.ID] = segment.Frontier{Seq: 1, Hash: ptrTo(wire.Hash(raw))}
	return x.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr).path
}

// wantCutoffState checks that members.core holds a's three members and b's
// member up to the cutoff, and not b's member beyond it.
func wantCutoffState(t *testing.T, j *node, rep *Report, path string) {
	t.Helper()
	if len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v", rep.Incomplete)
	}
	if base := j.coreBase(); base != path {
		t.Errorf("members.core based on %q, want %q", base, path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Muster'`); n != 3 {
		t.Errorf("%d of a's members, want 3", n)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 1 {
		t.Errorf("%d of b's members up to the cutoff, want 1", n)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Beyond'`); n != 0 {
		t.Errorf("b's member beyond the cutoff applied")
	}
}

// Joining: the pinned snapshot is beyond the cutoff x set later. That is no
// attack: the scope starts from x's honest replacement up to the cutoff,
// without a warning, and is complete. A replacement that names the cutoff's
// seq with another hash is refused with a warning naming x.
func TestPinnedFloorLoweredToCutoff(t *testing.T) {
	t.Parallel()
	t.Run("honest replacement", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		revokeOnX(t, x, b)
		r := replacementOnX(t, a, x, b, "")
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedCutoff, Replacement: r})
		wantCutoffState(t, j, rep, r)
		if rep := j.sync(); len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
			t.Errorf("second sync: incomplete %v, starts %+v", rep.Incomplete, rep.Starts)
		}
	})
	// An older snapshot X by x names b's cutoff seq with another hash. It is
	// not the replay base S0 of the replacement (it fails §15.1 at the
	// cutoff), and as it contradicts the lowered floor, it is reported with
	// a warning naming x; the replacement is still used.
	t.Run("older snapshot with another hash at the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		revokeOnX(t, x, b)
		xPath, _ := x.sealSnapshot(db.ScopeMembersCore, hlcAt(time.Now().Add(-time.Hour), 0), nil, map[string]segment.Frontier{
			a.dev.ID: a.frontiers(db.ScopeMembersCore)[a.dev.ID],
			b.dev.ID: {Seq: 1, Hash: ptrTo(wire.Hash([]byte("forged")))},
		})
		r := replacementOnX(t, a, x, b, "")
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedCutoff, Replacement: r,
			FloorConflicts: []FloorConflict{{Path: xPath, Author: x.dev.ID}}})
		wantCutoffState(t, j, rep, r)
	})
	t.Run("no replacement yet", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		revokeOnX(t, x, b)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedCutoff})
	})
	t.Run("replacement with another hash at the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		revokeOnX(t, x, b)
		r := replacementOnX(t, a, x, b, wire.Hash([]byte("forged")))
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedCutoff, ReplacementIssues: []ReplacementIssue{
			{Path: r, Reason: StartFloorHash, SecurityWarning: true, Author: x.dev.ID},
		}})
	})
	// b was revoked before a pinned the snapshot: a knew the cutoff and
	// still signed a snapshot beyond it, so it stays an invalid snapshot
	// with a warning.
	t.Run("cutoff known when pinning", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		revokeOnX(t, x, b)
		a.refresh()
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
	})
	// The same with kind "streams": a floor beyond a cutoff the
	// checkpoint's ACL version already set is not lowered, the checkpoint
	// contradicts itself.
	t.Run("streams floor beyond a cutoff known when pinning", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		revokeOnX(t, x, b)
		a.refresh()
		fl := floors(t, c.hdr.Streams)
		a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
			cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: fl}
		})
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
	})
	// b signed two branches: a saw branch A up to seq 2 and pinned it, x
	// saw branch B and revoked b at seq 1 with B's hash. A's segments from
	// the cutoff to the pinned frontier are in the folder and end at seq 1
	// with another hash than the cutoff's: a fork below the cutoff, with a
	// warning naming b, not a silent replacement on branch B. The signed
	// floor (here the header frontier) forks there too, so Fork names b.
	t.Run("pinned stream forks below the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true, Author: b.dev.ID, Fork: b.dev.ID})
	})
	// The same with A's segment 2 gone: the hash A names at the cutoff's
	// seq is not known (a folder writer can delete a file), so no warning.
	t.Run("pinned stream unknown down to the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		if err := a.tr.Delete(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)); err != nil {
			t.Fatal(err)
		}
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedCutoff})
	})
	// x revokes b exactly at the pinned seq, with another hash: a fork at
	// the cutoff, never a later cutoff.
	t.Run("pinned snapshot at the cutoff with another hash", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		x.sync()
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		x.refresh()
		v, err := x.club.Revoke(ctx, b.dev.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cut := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; cut.Seq != 2 {
			t.Fatalf("cutoff of members.core at %d, want 2", cut.Seq)
		}
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
	})
	// The signed floor of b is seq 1, below the pinned snapshot's header:
	// the checkpoint contradicts itself even though b's frontier is beyond
	// a later cutoff.
	t.Run("header above signed floors", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		fl := floors(t, c.hdr.Streams)
		raw, err := a.tr.Get(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 1))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		fl[b.dev.ID] = checkpoint.Floor{Seq: 1, Hash: &sum}
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, fl))
		revokeOnX(t, x, b)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
	})
	// x first makes b a coach, which cannot write members.core, and then
	// revokes it: b has no cutoff for members.core, nothing of its stream
	// counts. That is a later cutoff at 0, not an invalid snapshot.
	t.Run("revoked later without a cutoff for the scope", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		x.refresh()
		x.lowerRole(b, acl.RoleCoach)
		v, err := x.club.Revoke(ctx, b.dev.ID, nil, club.AcceptLost(db.Scopes...))
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; ok {
			t.Fatalf("b has a cutoff for members.core")
		}
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedCutoff})
	})
}

// No pinned snapshot is checked (kind "streams", or the pinned snapshot is
// gone), yet the floor a signed for b lies above the cutoff x set later.
// When b's segments from that floor down to the cutoff are in the folder
// and end at the cutoff's seq with another hash, b signed two branches below
// the cutoff: lowering the floor to the cutoff would silently drop the
// state a verified, so that is a warning naming b. When a file of that chain
// is missing, the hash there is not known and nothing warns.
func TestPinnedFloorForkBelowCutoff(t *testing.T) {
	t.Parallel()
	streams := func(t *testing.T, a, j *node, c *base) {
		t.Helper()
		fl := floors(t, c.hdr.Streams)
		a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
			cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: fl}
		})
	}
	t.Run("streams with a fork below the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		streams(t, a, j, c)
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true, Author: b.dev.ID, Fork: b.dev.ID})
	})
	t.Run("streams with a file of the chain missing", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		streams(t, a, j, c)
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		if err := a.tr.Delete(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)); err != nil {
			t.Fatal(err)
		}
		rep := j.sync()
		for _, st := range rep.Starts {
			if st.SecurityWarning || st.Author != "" || st.Reason == StartPinnedInvalid {
				t.Errorf("start %+v, want no warning", st)
			}
		}
	})
	t.Run("streams without a fork", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		streams(t, a, j, c)
		revokeOnX(t, x, b)
		rep := j.sync()
		if len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
			t.Errorf("incomplete %v, starts %+v; want a base of kind streams without a deviation", rep.Incomplete, rep.Starts)
		}
	})
	// A read error on the chain down to the cutoff fails closed: no base is
	// chosen and no start without the check is reported.
	t.Run("streams with a read error in the chain", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		streams(t, a, j, c)
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		j.refresh()
		cp, err := j.club.PinnedCheckpoint(ctx)
		if err != nil || cp == nil {
			t.Fatalf("pinned checkpoint %v, %v", cp, err)
		}
		j.eng.Tr = failGet{j.tr, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)}
		j.eng.keys = map[keyRef][]byte{}
		got, st, err := j.eng.startPinned(ctx, j.club.Chain(), cp, db.ScopeMembersCore, cp.Scopes[db.ScopeMembersCore], nil)
		if err == nil {
			t.Fatalf("start with a read error succeeded: base %v, start %+v", got, st)
		}
	})
	t.Run("pinned snapshot missing with a fork below the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true, Author: b.dev.ID, Fork: b.dev.ID})
	})
	t.Run("pinned snapshot missing, honest replacement", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		revokeOnX(t, x, b)
		r := replacementOnX(t, a, x, b, "")
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedMissing, Replacement: r})
		wantCutoffState(t, j, rep, r)
	})
}

// earlyClub is cutoffClub with the snapshot e written by a before b wrote
// to members.core, so its header frontier of b lies below the cutoff x sets
// later; the floors f are a's position afterwards, with b at seq 2.
func earlyClub(t *testing.T) (a, x, b, j *node, e *base, f map[string]checkpoint.Floor) {
	t.Helper()
	a, j = pinnedClub(t)
	x = newNode(t, "x", a.tr)
	a.admit(x, acl.RoleBoard)
	b = newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	syncAll(a, x, b)
	e = a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	if fr := e.hdr.Streams[b.dev.ID]; fr.Seq != 0 {
		t.Fatalf("b at %d in the early snapshot, want 0", fr.Seq)
	}
	b.member(4, "First", "Cutoff")
	b.sync()
	x.sync()
	b.member(5, "Second", "Beyond")
	b.sync()
	a.sync()
	f = floors(t, a.frontiers(db.ScopeMembersCore))
	if f[b.dev.ID].Seq != 2 {
		t.Fatalf("b's floor at %d, want 2", f[b.dev.ID].Seq)
	}
	return a, x, b, j, e, f
}

// A valid pinned snapshot whose frontier of b lies below the cutoff x sets
// later, while the floor a signed lies above it (#453). When b's segments
// from that floor down to the cutoff are in the folder and end at the
// cutoff's seq with another hash, b signed two branches below the cutoff:
// the pinned snapshot is kept as the base (it holds nothing of b's stream
// beyond the cutoff's seq), and the start reports the fork with a security
// warning naming b (SecurityWarning and Author as well as Fork). Without a fork
// nothing is reported.
func TestPinnedSnapshotBelowCutoffFloorFork(t *testing.T) {
	t.Parallel()
	t.Run("fork between cutoff and floor", func(t *testing.T) {
		a, x, b, j, e, f := earlyClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, e, f))
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, SecurityWarning: true, Author: b.dev.ID, Fork: b.dev.ID})
		if len(rep.Starts) == 1 && !rep.Starts[0].warns() {
			t.Errorf("start %+v does not warn", rep.Starts[0])
		}
		if base := j.coreBase(); base != e.path {
			t.Errorf("members.core based on %q, want the pinned %q", base, e.path)
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Beyond'`); n != 0 {
			t.Errorf("b's member beyond the cutoff applied")
		}
	})
	t.Run("no fork", func(t *testing.T) {
		a, x, b, j, e, f := earlyClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, e, f))
		revokeOnX(t, x, b)
		rep := j.sync()
		if len(rep.Starts) != 0 || len(rep.Incomplete) != 0 {
			t.Errorf("starts %+v, incomplete %v; want the pinned base without a deviation", rep.Starts, rep.Incomplete)
		}
		wantCutoffState(t, j, rep, e.path)
	})
	// The pinned snapshot names a's floor seq with another hash
	// (StartFloorHash, naming its author a), and b's signed floor also forks
	// below the cutoff: the deviation keeps its reason and author, and the
	// fork is reported beside it, naming b.
	t.Run("floor_hash plus floorFork", func(t *testing.T) {
		a, x, b, j, e, f := earlyClub(t)
		fa := e.hdr.Streams[a.dev.ID]
		if fa.Seq == 0 {
			t.Fatal("a has no position in the early snapshot")
		}
		forged := sha256.Sum256([]byte("forged"))
		f[a.dev.ID] = checkpoint.Floor{Seq: fa.Seq, Hash: &forged}
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, e, f))
		branchOnX(x, b, wire.Hash([]byte("branch B")))
		revokeOnX(t, x, b)
		rep := j.sync()
		if len(rep.Starts) != 1 {
			t.Fatalf("starts %+v, want one", rep.Starts)
		}
		st := rep.Starts[0]
		if st.Reason != StartFloorHash || !st.SecurityWarning || st.Author != a.dev.ID || st.Fork != b.dev.ID {
			t.Errorf("start %+v, want %s naming %s with the fork of %s", st, StartFloorHash, a.dev.ID, b.dev.ID)
		}
		if base := j.coreBase(); base == e.path {
			t.Errorf("members.core started from the pinned snapshot with a floor conflict")
		}
	})
}

// A swapped pinned snapshot keeps its reason when the signed floor of b also
// forks below the cutoff; the fork is reported apart, naming b (#453).
func TestPinnedSnapshotSwappedWithFloorFork(t *testing.T) {
	t.Parallel()
	a, x, b, j, c := cutoffClub(t)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
	branchOnX(x, b, wire.Hash([]byte("branch B")))
	revokeOnX(t, x, b)
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true, Fork: b.dev.ID})
}

// branchOnX makes x's accepted position of b's members.core stream end at
// hash, as if x had received another segment from b at that seq (b signed
// two branches); a revocation on x then takes it as the cutoff's hash.
func branchOnX(x, b *node, hash string) {
	x.exec(`UPDATE sync_streams SET hash = ? WHERE device_id = ? AND scope = ?`, hash, b.dev.ID, db.ScopeMembersCore)
}

// Rebuild: j started from the pinned snapshot c and applied b's stream up
// to seq 2; x then revokes b at seq 1. The rebuild uses x's replacement up to
// the cutoff, without a warning, and the scope is complete afterwards.
func TestPinnedRebuildFloorLoweredToCutoff(t *testing.T) {
	t.Parallel()
	t.Run("honest replacement", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		wantStarted4 := j.sync()
		if base := j.coreBase(); base != c.path || len(wantStarted4.Incomplete) != 0 {
			t.Fatalf("j started from %q, incomplete %v", base, wantStarted4.Incomplete)
		}
		revokeOnX(t, x, b)
		r := replacementOnX(t, a, x, b, "")
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedCutoff, Replacement: r})
		if len(rep.Rebuilt) == 0 {
			t.Errorf("not rebuilt")
		}
		wantCutoffState(t, j, rep, r)
		pending, err := PendingRebuildScopes(ctx, j.conn)
		if err != nil || len(pending) != 0 {
			t.Errorf("pending rebuilds %v, %v", pending, err)
		}
	})
	t.Run("replacement with another hash at the cutoff", func(t *testing.T) {
		a, x, b, j, c := cutoffClub(t)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		j.sync()
		revokeOnX(t, x, b)
		r := replacementOnX(t, a, x, b, wire.Hash([]byte("forged")))
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedCutoff, SecurityWarning: false,
			ReplacementIssues: []ReplacementIssue{{Path: r, Reason: StartFloorHash, SecurityWarning: true, Author: x.dev.ID}}})
		if len(rep.Rebuilt) != 0 {
			t.Errorf("rebuilt %v", rep.Rebuilt)
		}
		if base := j.coreBase(); base != c.path {
			t.Errorf("members.core based on %q, want %q", base, c.path)
		}
		if got, ok := j.pending()[db.ScopeMembersCore]; !ok || got.reason != StartPinnedCutoff || !got.warning {
			t.Errorf("pending %+v (%v), want members.core with a warning", got, ok)
		}
	})
}

// effectiveFloors lowers only the floor of a device revoked after the
// checkpoint's ACL version whose cutoff is below it, takes the cutoff's hash
// then, and drops the floor of such a device without a cutoff for the
// scope. The floor of a device revoked at or before the checkpoint's ACL
// version is never lowered; beyond its cutoff, or at it with another hash,
// the checkpoint contradicts itself.
func TestEffectiveFloors(t *testing.T) {
	h1, h2 := [32]byte{1}, [32]byte{2}
	cut, at := wire.FormatHash(h1), wire.FormatHash(h2)
	const pinnedIn, later = 4, 5
	revoked := func(id string, in uint64, cutoff map[db.Scope]acl.Cutoff) acl.Device {
		return acl.Device{DeviceID: id, Status: acl.StatusRevoked, RevokedIn: in, Cutoff: cutoff}
	}
	head := &acl.Version{ACL: &acl.ACL{Devices: []acl.Device{
		{DeviceID: "active", Status: acl.StatusActive},
		revoked("low", later, map[db.Scope]acl.Cutoff{db.ScopeMembersCore: {Seq: 1, Hash: &cut}}),
		revoked("high", later, map[db.Scope]acl.Cutoff{db.ScopeMembersCore: {Seq: 9, Hash: &cut}}),
		revoked("zero", later, map[db.Scope]acl.Cutoff{db.ScopeMembersCore: {Seq: 0}}),
		revoked("none", later, map[db.Scope]acl.Cutoff{}),
		revoked("known-high", pinnedIn, map[db.Scope]acl.Cutoff{db.ScopeMembersCore: {Seq: 9, Hash: &cut}}),
		revoked("known-at", pinnedIn, map[db.Scope]acl.Cutoff{db.ScopeMembersCore: {Seq: 3, Hash: &at}}),
	}}}
	in := map[string]checkpoint.Floor{}
	for _, d := range []string{"active", "low", "high", "zero", "none", "unknown", "known-high", "known-at"} {
		in[d] = checkpoint.Floor{Seq: 3, Hash: &h2}
	}
	got, contradicts := effectiveFloors(head, db.ScopeMembersCore, in, pinnedIn)
	if contradicts {
		t.Errorf("floors within the cutoffs known at the checkpoint reported as a contradiction")
	}
	want := map[string]checkpoint.Floor{
		"known-high": {Seq: 3, Hash: &h2},
		"known-at":   {Seq: 3, Hash: &h2},
		"active":     {Seq: 3, Hash: &h2},
		"low":        {Seq: 1, Hash: &h1},
		"high":       {Seq: 3, Hash: &h2},
		"zero":       {},
		"none":       {},
		"unknown":    {Seq: 3, Hash: &h2},
	}
	for d, w := range want {
		g := got[d]
		if g.Seq != w.Seq || (g.Hash == nil) != (w.Hash == nil) || (g.Hash != nil && *g.Hash != *w.Hash) {
			t.Errorf("%s: floor %d %v, want %d %v", d, g.Seq, g.Hash, w.Seq, w.Hash)
		}
	}
	if in["low"].Seq != 3 {
		t.Errorf("input floors changed")
	}
	// The same cutoffs set at or before the checkpoint's ACL version: a
	// floor beyond them, at one with another hash, or of a stream without
	// a cutoff contradicts the checkpoint.
	for _, d := range []string{"low", "zero", "none"} {
		t.Run("known "+d, func(t *testing.T) {
			head := &acl.Version{ACL: &acl.ACL{Devices: []acl.Device{*head.Device(d)}}}
			head.Device(d).RevokedIn = pinnedIn
			got, contradicts := effectiveFloors(head, db.ScopeMembersCore, map[string]checkpoint.Floor{d: {Seq: 3, Hash: &h2}}, pinnedIn)
			if !contradicts || got[d].Seq != 3 {
				t.Errorf("floor %d, contradiction %v; want 3 and a contradiction", got[d].Seq, contradicts)
			}
		})
	}
	t.Run("known at with another hash", func(t *testing.T) {
		if _, contradicts := effectiveFloors(head, db.ScopeMembersCore, map[string]checkpoint.Floor{"known-at": {Seq: 3, Hash: &h1}}, pinnedIn); !contradicts {
			t.Errorf("floor at a known cutoff with another hash not reported")
		}
	})
}

// kind "streams": once a candidate was skipped as a fork of the streams j
// verified, only a replacement may follow (ADR 0005, section 7), as after a
// floor conflict. The newer snapshot r names an ACL version before the
// pinned one, which a base of kind "streams" may, a replacement not: the
// rebuild does not use it and keeps the scope pending with a warning.
func TestPinnedStreamsRebuildForkThenOnlyReplacement(t *testing.T) {
	a, j := pinnedClub(t)
	b := newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	b.sync()
	a.member(6, "Fourth", "Segment")
	a.sync()
	r := a.writeSnapshot(db.ScopeMembersCore, 2, nil)
	if fr := r.hdr.Streams[a.dev.ID]; fr.Seq != 4 {
		t.Fatalf("r's frontier of a at %d, want 4", fr.Seq)
	}
	// j never sees a's fourth segment; it verifies a up to seq 3.
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)); err != nil {
		t.Fatal(err)
	}
	floor := segmentFloor(t, a, 3)
	a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams,
			Frontiers: map[string]checkpoint.Floor{a.dev.ID: floor}}
	})
	if r.hdr.ACLVersion >= a.club.Head().ACL.Version {
		t.Fatalf("r at ACL version %d, not before the pinned one", r.hdr.ACLVersion)
	}
	initial := a.initialSnapshot(db.ScopeMembersCore)
	if rep := j.sync(); j.coreBase() != initial || len(rep.Incomplete) != 0 {
		t.Fatalf("j started from %q, incomplete %v", j.coreBase(), rep.Incomplete)
	}
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	j.sync()
	// The initial snapshot's segments now end at another hash than j
	// verified at seq 3: a fork. r is beyond seq 3 with seq 4 gone, so its
	// hash there is not known and it would bridge.
	j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
	revoke(t, a, b)
	own := ownChange(j)
	rep := j.sync()
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartRebuildBehind, SecurityWarning: true})
	if len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt %v from %q", rep.Rebuilt, j.coreBase())
	}
	if base := j.coreBase(); base != initial {
		t.Errorf("members.core based on %q, want %q", base, initial)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
		t.Errorf("own change lost")
	}
	if got, ok := j.pending()[db.ScopeMembersCore]; !ok || got.reason != StartRebuildBehind || !got.warning {
		t.Errorf("pending %+v (%v), want members.core behind with a warning", got, ok)
	}
}
