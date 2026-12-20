package engine

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The tests of this file rebuild the scopes of a pinned enrollment
// checkpoint after a revocation (§17.4): the base is chosen as on joining
// (ADR 0005, sections 6 and 7), never the oldest valid snapshot that a folder
// writer could bring back after compaction.

// rebuildClub is pinnedClub with the board device b admitted before the
// snapshot c, which j pins and starts from. With compact, a's segments that
// c covers are deleted before j starts. b then writes a member that j applies
// and a never sees, so revoking b puts the cutoff below j's position.
func rebuildClub(t *testing.T, compact bool) (a, b, j *node, c *base) {
	t.Helper()
	a, j = pinnedClub(t)
	b = newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	b.sync()
	c = a.writeSnapshot(db.ScopeMembersCore, 1, nil)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
	if compact {
		for seq := uint64(1); seq <= 3; seq++ {
			if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
				t.Fatal(err)
			}
		}
	}
	wantStarted(t, j, j.sync(), c.path)
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	j.sync()
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 4 {
		t.Fatalf("j has %d members before the revocation, want 4", n)
	}
	return a, b, j, c
}

// revoke revokes b on a; a never saw b's segment, so b's cutoff of
// members.core is 0.
func revoke(t *testing.T, a, b *node) {
	t.Helper()
	v, err := a.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; c.Seq != 0 {
		t.Fatalf("cutoff of members.core at %d, want 0", c.Seq)
	}
}

// ownChange writes a member on j that is not uploaded yet.
func ownChange(j *node) store.Member {
	return j.member(5, "Own", "Change")
}

// wantRebuilt checks that members.core was rebuilt from path: a's three
// members and j's own one, without b's member beyond the cutoff.
func wantRebuilt(t *testing.T, j *node, rep *Report, path string, own store.Member) {
	t.Helper()
	if !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
		t.Errorf("rebuilt %v, want members.core", rep.Rebuilt)
	}
	if slices.Contains(rep.Incomplete, db.ScopeMembersCore) {
		t.Errorf("members.core incomplete after the rebuild")
	}
	if base := j.coreBase(); base != path {
		t.Errorf("members.core rebuilt from %q, want %q", base, path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Muster'`); n != 3 {
		t.Errorf("%d of a's members, want 3", n)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 0 {
		t.Errorf("b's member beyond the cutoff kept")
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
		t.Errorf("own change lost")
	}
}

// wantNotRebuilt checks that members.core was not reset: it stays at the
// pinned base, is reported incomplete with want, and keeps j's own change.
func wantNotRebuilt(t *testing.T, j *node, rep *Report, c *base, own store.Member, want ScopeStart) {
	t.Helper()
	want.Scope = db.ScopeMembersCore
	wantStarts(t, rep, want)
	if len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt %v", rep.Rebuilt)
	}
	if !slices.Contains(rep.Incomplete, db.ScopeMembersCore) {
		t.Errorf("incomplete %v, want members.core", rep.Incomplete)
	}
	if base := j.coreBase(); base != c.path {
		t.Errorf("members.core based on %q, want the pinned %q", base, c.path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Muster'`); n != 3 {
		t.Errorf("%d of a's members, want 3", n)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
		t.Errorf("own change lost")
	}
}

// After compaction, the rebuild starts from the pinned snapshot again, not
// from the older initial snapshot, which is still valid and admin-signed.
func TestPinnedRebuildCompacted(t *testing.T) {
	a, b, j, c := rebuildClub(t, true)
	revoke(t, a, b)
	own := ownChange(j)
	rep := j.sync()
	if len(rep.Starts) != 0 {
		t.Errorf("starts %+v", rep.Starts)
	}
	wantRebuilt(t, j, rep, c.path, own)
}

// A pinned snapshot swapped after j started is not used for the rebuild,
// with a warning; the older initial snapshot is not used either, and the
// scope keeps its state.
func TestPinnedRebuildSwapped(t *testing.T) {
	a, b, j, c := rebuildClub(t, false)
	a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
	revoke(t, a, b)
	own := ownChange(j)
	wantNotRebuilt(t, j, j.sync(), c, own, ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true})
}

// A missing pinned snapshot: the rebuild uses a replacement as ADR 0005
// section 7 allows and reports it; a replacement whose replay differs is
// refused, and the scope is not reset.
func TestPinnedRebuildReplacement(t *testing.T) {
	t.Run("honest", func(t *testing.T) {
		a, b, j, c := rebuildClub(t, false)
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		revoke(t, a, b)
		r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, c.hdr.Streams)
		own := ownChange(j)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartPinnedMissing, Replacement: r.path})
		wantRebuilt(t, j, rep, r.path, own)
	})
	t.Run("replay different", func(t *testing.T) {
		a, b, j, c := rebuildClub(t, false)
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		revoke(t, a, b)
		r := a.writeSnapshotAt(db.ScopeMembersCore, 2, mallory, c.hdr.Streams)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c, own, ScopeStart{Reason: StartPinnedMissing, ReplacementIssues: []ReplacementIssue{
			{Path: r.path, Reason: StartReplayDifferent, SecurityWarning: true, Author: a.dev.ID},
		}})
	})
}

// failGet is a transport whose Get of path fails with a read error.
type failGet struct {
	transport.Transport
	path string
}

func (f failGet) Get(ctx context.Context, path string) ([]byte, error) {
	if path == f.path {
		return nil, errors.New("read error")
	}
	return f.Transport.Get(ctx, path)
}

// A read error while choosing the pinned base fails the revocation check;
// nothing is reset and no start is reported.
func TestPinnedRebuildReadError(t *testing.T) {
	a, b, j, c := rebuildClub(t, false)
	revoke(t, a, b)
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil || cp == nil {
		t.Fatalf("pinned checkpoint %v, %v", cp, err)
	}
	j.eng.Tr = failGet{j.tr, c.path}
	j.eng.keys = map[keyRef][]byte{}
	rep := &Report{}
	if err := j.eng.revalidate(ctx, j.club.Chain(), cp, rep); err == nil {
		t.Fatal("revalidate with a read error succeeded")
	}
	if len(rep.Rebuilt) != 0 || len(rep.Starts) != 0 {
		t.Errorf("rebuilt %v, starts %+v", rep.Rebuilt, rep.Starts)
	}
	if base := j.coreBase(); base != c.path {
		t.Errorf("members.core based on %q, want the pinned %q", base, c.path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 4 {
		t.Errorf("%d members after the failed check, want 4", n)
	}
}

// Without a checkpoint entry for the scope, and on a device without a pinned
// checkpoint, the rebuild starts from the oldest valid snapshot as before.
func TestUnpinnedRebuildFromOldest(t *testing.T) {
	for _, tc := range []struct {
		name  string
		entry bool // keep the checkpoint, without the members.core entry
	}{{"scope without entry", true}, {"no checkpoint", false}} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := rebuildClub(t, false)
			a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
			revoke(t, a, b)
			j.refresh()
			cp, err := j.club.PinnedCheckpoint(ctx)
			if err != nil || cp == nil {
				t.Fatalf("pinned checkpoint %v, %v", cp, err)
			}
			delete(cp.Scopes, db.ScopeMembersCore)
			if !tc.entry {
				cp = nil
			}
			j.eng.keys = map[keyRef][]byte{}
			rep := &Report{}
			if err := j.eng.revalidate(ctx, j.club.Chain(), cp, rep); err != nil {
				t.Fatal(err)
			}
			if len(rep.Starts) != 0 {
				t.Errorf("starts %+v", rep.Starts)
			}
			if !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
				t.Errorf("rebuilt %v, want members.core", rep.Rebuilt)
			}
			if base := j.coreBase(); base != a.initialSnapshot(db.ScopeMembersCore) {
				t.Errorf("members.core rebuilt from %q, want the initial snapshot", base)
			}
		})
	}
}
