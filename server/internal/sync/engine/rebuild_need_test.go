package engine

import (
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file rebuild after a revocation (§17.4) a scope that is
// not named by a pinned enrollment checkpoint: a scope without an entry on a
// device with a pinned checkpoint, and every scope of a device without one.
// The base must reach the positions this device already verified, as for a
// pinned scope (rebuildNeed, bridge); otherwise nothing is reset.

// unpinnedCases are the two ways a scope has no checkpoint entry.
var unpinnedCases = []struct {
	name  string
	entry bool // keep the checkpoint, without the members.core entry
}{{"scope without entry", true}, {"no checkpoint", false}}

// revalidateUnpinned runs the revocation check of j directly, with j's
// pinned checkpoint without the members.core entry, or with none.
func revalidateUnpinned(t *testing.T, j *node, entry bool) (*Report, error) {
	t.Helper()
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil || cp == nil {
		t.Fatalf("pinned checkpoint %v, %v", cp, err)
	}
	delete(cp.Scopes, db.ScopeMembersCore)
	if !entry {
		cp = nil
	}
	j.eng.keys = map[keyRef][]byte{}
	rep := &Report{}
	err = j.eng.revalidate(ctx, j.club.Chain(), cp, rep)
	return rep, err
}

// deleteSegments deletes a's segments of members.core with the given seqs.
func deleteSegments(t *testing.T, a *node, seqs ...uint64) {
	t.Helper()
	for _, seq := range seqs {
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
			t.Fatal(err)
		}
	}
}

// wantKept checks that members.core was not reset after a revocation check
// without a usable base: it keeps its base path, a's four members (also the
// one after pinning), a's stream at 4, b's member (the scope stays pending
// instead), j's own change and the outbox; it is reported incomplete with a
// start of reason StartRebuildBehind and pending with that reason.
func wantKept(t *testing.T, j, a *node, rep *Report, path string, ownID string) {
	t.Helper()
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartRebuildBehind})
	if len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt %v", rep.Rebuilt)
	}
	if !slices.Contains(rep.Incomplete, db.ScopeMembersCore) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	if base := j.coreBase(); base != path {
		t.Errorf("members.core based on %q, want %q", base, path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Muster'`); n != 3 {
		t.Errorf("%d of a's members, want 3", n)
	}
	wantPinningKept(t, j, a, 4)
	if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, ownID); n != 1 {
		t.Errorf("own change lost")
	}
	if n := j.count(`SELECT COUNT(*) FROM sync_outbox`); n == 0 {
		t.Error("outbox emptied by the revocation check")
	}
	if r, ok := j.pending()[db.ScopeMembersCore]; !ok || r.reason != StartRebuildBehind || r.warning {
		t.Errorf("pending members.core: %+v (%v), want %s without a warning", r, ok, StartRebuildBehind)
	}
}

// All segments of a's stream after the old snapshots are deleted by a folder
// writer: no snapshot reaches the position j verified (4), so nothing is
// reset; before, the rebuild took the oldest valid snapshot and lost a's
// verified member after pinning.
func TestUnpinnedRebuildSegmentsDeleted(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := afterPinning(t)
			deleteSegments(t, a, 1, 2, 3, 4)
			revoke(t, a, b)
			own := ownChange(j)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			wantKept(t, j, a, rep, c.path, own.ID)
		})
	}
}

// Placeholder files under the segment names in the gap (empty or not
// verifying) do not let an old snapshot reach the verified position.
func TestUnpinnedRebuildPlaceholderSegments(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		for _, content := range []string{"", "placeholder"} {
			t.Run(tc.name+"/"+map[string]string{"": "empty", "placeholder": "invalid"}[content], func(t *testing.T) {
				a, b, j, c := afterPinning(t)
				for seq := uint64(1); seq <= 4; seq++ {
					putFile(a, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq), []byte(content))
				}
				revoke(t, a, b)
				own := ownChange(j)
				rep, err := revalidateUnpinned(t, j, tc.entry)
				if err != nil {
					t.Fatal(err)
				}
				wantKept(t, j, a, rep, c.path, own.ID)
			})
		}
	}
}

// Only the newest segment is gone: usable alone would accept the old
// snapshots (no gap up to the newest segment in the folder), the need rule
// does not, since j verified a's stream up to 4.
func TestUnpinnedRebuildNewestSegmentDeleted(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := afterPinning(t)
			deleteSegments(t, a, 4)
			revoke(t, a, b)
			own := ownChange(j)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			wantKept(t, j, a, rep, c.path, own.ID)
		})
	}
}

// An honest, complete folder: the rebuild starts from the oldest valid
// snapshot as before, and the verified segments after it bring the scope
// back to the position j verified.
func TestUnpinnedRebuildCompleteFolder(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, _ := afterPinning(t)
			revoke(t, a, b)
			own := ownChange(j)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Starts) != 0 {
				t.Errorf("starts %+v", rep.Starts)
			}
			wantRebuilt(t, j, rep, a.initialSnapshot(db.ScopeMembersCore), own)
			wantPinningKept(t, j, a, 4)
			if p := j.pending(); len(p) != 0 {
				t.Errorf("pending after the rebuild: %+v", p)
			}
		})
	}
}

// Honest compaction: the old snapshots no longer reach the verified
// position, a newer one that covers it does and is the base.
func TestUnpinnedRebuildHonestCompaction(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, _ := afterPinning(t)
			fr := a.frontiers(db.ScopeMembersCore)
			delete(fr, b.dev.ID)
			r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
			deleteSegments(t, a, 1, 2, 3, 4)
			revoke(t, a, b)
			own := ownChange(j)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Starts) != 0 {
				t.Errorf("starts %+v", rep.Starts)
			}
			wantRebuilt(t, j, rep, r.path, own)
			wantPinningKept(t, j, a, 4)
		})
	}
}

// A read error on a segment of the gap fails the revocation check; nothing
// is reset and no start reported. members.core is known to hold effects beyond the
// cutoff, and every other scope is rebuilt with it, so all are kept pending (§17.4),
// without a warning.
func TestUnpinnedRebuildReadError(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := afterPinning(t)
			revoke(t, a, b)
			own := ownChange(j)
			j.eng.Tr = failGet{j.tr, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)}
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err == nil {
				t.Fatal("revalidate with a read error succeeded")
			}
			if len(rep.Rebuilt) != 0 || len(rep.Starts) != 0 {
				t.Errorf("rebuilt %v, starts %+v", rep.Rebuilt, rep.Starts)
			}
			if base := j.coreBase(); base != c.path {
				t.Errorf("members.core based on %q, want %q", base, c.path)
			}
			wantPinningKept(t, j, a, 4)
			if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
				t.Errorf("own change lost")
			}
			wantHeld(t, j, b, StartNoBase, false)
		})
	}
}

// Every snapshot ends at the position j verified with another hash than j
// verified there: a fork, so nothing is reset and the start carries a
// security warning.
func TestUnpinnedRebuildFork(t *testing.T) {
	t.Parallel()
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := afterPinning(t)
			j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
			revoke(t, a, b)
			own := ownChange(j)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartRebuildBehind, SecurityWarning: true})
			if len(rep.Rebuilt) != 0 {
				t.Errorf("rebuilt %v", rep.Rebuilt)
			}
			if base := j.coreBase(); base != c.path {
				t.Errorf("members.core based on %q, want %q", base, c.path)
			}
			if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
				t.Errorf("own change lost")
			}
			if r := j.pending()[db.ScopeMembersCore]; r.reason != StartRebuildBehind || !r.warning {
				t.Errorf("pending members.core: %+v, want %s with a warning", r, StartRebuildBehind)
			}
		})
	}
}

// On a device without a pinned checkpoint, the rebuild that found no base
// succeeds with the next attempt once a snapshot reaching the verified
// position appears.
func TestUnpinnedRebuildRetried(t *testing.T) {
	t.Parallel()
	a, b, j, c := afterPinning(t)
	deleteSegments(t, a, 4)
	revoke(t, a, b)
	own := ownChange(j)
	rep, err := revalidateUnpinned(t, j, false)
	if err != nil {
		t.Fatal(err)
	}
	wantKept(t, j, a, rep, c.path, own.ID)
	// a's own state holds its fourth member: a snapshot of it covers a at 4.
	fr := a.frontiers(db.ScopeMembersCore)
	delete(fr, b.dev.ID)
	if fr[a.dev.ID].Seq != 3 {
		t.Fatalf("a's frontier in the folder at %d, want 3", fr[a.dev.ID].Seq)
	}
	fr[a.dev.ID] = j.verified(a.dev.ID)
	r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
	rep, err = revalidateUnpinned(t, j, false)
	if err != nil {
		t.Fatal(err)
	}
	wantRebuilt(t, j, rep, r.path, own)
	wantPinningKept(t, j, a, 4)
	if p := j.pending(); len(p) != 0 {
		t.Errorf("pending after the rebuild: %+v", p)
	}
}

// putFile writes raw at path in a's folder.
func putFile(a *node, path string, raw []byte) {
	a.tr.(*transport.Memory).Put(path, raw)
}

// verified returns the position and hash of device d's members.core stream
// as n verified it.
func (n *node) verified(d string) segment.Frontier {
	n.t.Helper()
	var seq uint64
	var hash string
	if err := n.conn.QueryRow(`SELECT seq, hash FROM sync_streams WHERE device_id = ? AND scope = ?`, d, db.ScopeMembersCore).Scan(&seq, &hash); err != nil {
		n.t.Fatal(err)
	}
	return segment.Frontier{Seq: seq, Hash: &hash}
}
