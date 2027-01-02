package engine

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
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
	return rebuildClubWith(t, compact, nil)
}

// rebuildClubWith is rebuildClub; after j started, and before b writes,
// later runs on a (b's member stays unseen by a).
func rebuildClubWith(t *testing.T, compact bool, later func(a *node)) (a, b, j *node, c *base) {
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
	if later != nil {
		later(a)
	}
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	j.sync()
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 1 {
		t.Fatalf("j has not applied b's member before the revocation")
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
// base path j started from, is reported incomplete with want, and keeps j's
// own change.
func wantNotRebuilt(t *testing.T, j *node, rep *Report, path string, own store.Member, want ScopeStart) {
	t.Helper()
	want.Scope = db.ScopeMembersCore
	wantStarts(t, rep, want)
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
	t.Parallel()
	a, b, j, c := rebuildClub(t, false)
	a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
	revoke(t, a, b)
	own := ownChange(j)
	wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true})
}

// A missing pinned snapshot: the rebuild uses a replacement as ADR 0005
// section 7 allows and reports it; a replacement whose replay differs is
// refused, and the scope is not reset.
func TestPinnedRebuildReplacement(t *testing.T) {
	t.Parallel()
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
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartPinnedMissing, ReplacementIssues: []ReplacementIssue{
			{Path: r.path, Reason: StartReplayDifferent, SecurityWarning: true, Author: a.dev.ID,
				Contradiction: &Contradiction{Path: r.path, Author: a.dev.ID, BasePath: a.initialSnapshot(core), BaseAuthor: a.dev.ID}},
		}})
	})
}

// failGet is a transport whose GetLimited of path fails with a read error.
type failGet struct {
	transport.Transport
	path string
}

func (f failGet) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == f.path {
		return nil, errors.New("read error")
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// A read error while choosing the pinned base fails the revocation check;
// nothing is reset and no start is reported.
func TestPinnedRebuildReadError(t *testing.T) {
	t.Parallel()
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
	t.Parallel()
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

// revalidateNow runs the revocation check of j directly, without the flush
// of Sync before it, with j's pinned checkpoint edited by edit (if set).
func revalidateNow(t *testing.T, j *node, edit func(cp *checkpoint.Checkpoint)) (*Report, error) {
	t.Helper()
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil || cp == nil {
		t.Fatalf("pinned checkpoint %v, %v", cp, err)
	}
	if edit != nil {
		edit(cp)
	}
	j.eng.keys = map[keyRef][]byte{}
	rep := &Report{}
	err = j.eng.revalidate(ctx, j.club.Chain(), cp, rep)
	return rep, err
}

// rebuildStreamsClub is rebuildClub with a checkpoint of kind "streams" for
// members.core whose floor is a's third segment: j starts from the initial
// snapshot and replays a's segments, then applies b's member.
func rebuildStreamsClub(t *testing.T) (a, b, j *node) {
	t.Helper()
	a, j = pinnedClub(t)
	b = newNode(t, "b", a.tr)
	a.admit(b, acl.RoleBoard)
	b.sync()
	floor := segmentFloor(t, a, 3)
	a.admitPinned(j, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
		cp.Scopes[db.ScopeMembersCore] = checkpoint.Scope{Kind: checkpoint.KindStreams,
			Frontiers: map[string]checkpoint.Floor{a.dev.ID: floor}}
	})
	wantStarted(t, j, j.sync(), a.initialSnapshot(db.ScopeMembersCore))
	b.member(4, "Beyond", "Cutoff")
	b.sync()
	j.sync()
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 4 {
		t.Fatalf("j has %d members before the revocation, want 4", n)
	}
	return a, b, j
}

// compact deletes a's three segments of members.core.
func compact(t *testing.T, a *node) {
	t.Helper()
	for seq := uint64(1); seq <= 3; seq++ {
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq)); err != nil {
			t.Fatal(err)
		}
	}
}

// kind "streams": once a's segments are gone, the initial snapshot no longer
// reaches the floor or the position j verified, so the rebuild does not fall
// back to it. A newer snapshot that reaches them is used.
func TestPinnedStreamsRebuildCompacted(t *testing.T) {
	t.Parallel()
	t.Run("folder writer deleted the segments", func(t *testing.T) {
		a, b, j := rebuildStreamsClub(t)
		initial := a.initialSnapshot(db.ScopeMembersCore)
		compact(t, a)
		revoke(t, a, b)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), initial, own, ScopeStart{Reason: StartRebuildBehind})
	})
	t.Run("honest compaction", func(t *testing.T) {
		a, b, j := rebuildStreamsClub(t)
		fr := a.frontiers(db.ScopeMembersCore)
		delete(fr, b.dev.ID)
		r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
		compact(t, a)
		revoke(t, a, b)
		own := ownChange(j)
		rep := j.sync()
		if len(rep.Starts) != 0 {
			t.Errorf("starts %+v", rep.Starts)
		}
		wantRebuilt(t, j, rep, r.path, own)
	})
}

// kind "snapshot": j verified a's segments beyond the pinned snapshot; once
// they are gone, the pinned snapshot no longer reaches j's position, and only
// a newer replacement that does may be the base.
func TestPinnedRebuildBehindPinned(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (a, b, j *node, c *base) {
		a, b, j, c = rebuildClubWith(t, false, func(a *node) {
			a.member(6, "After", "Pinning")
			a.sync()
		})
		if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 4 {
			t.Fatalf("stream of a on j: %s at %d, want ok at 4", st, seq)
		}
		return a, b, j, c
	}
	deleteFourth := func(t *testing.T, a *node) {
		t.Helper()
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("no replacement", func(t *testing.T) {
		a, b, j, c := setup(t)
		deleteFourth(t, a)
		revoke(t, a, b)
		own := ownChange(j)
		rep := j.sync()
		wantNotRebuilt(t, j, rep, c.path, own, ScopeStart{Reason: StartRebuildBehind})
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Pinning'`); n != 1 {
			t.Errorf("a's member after pinning lost")
		}
	})
	t.Run("replacement", func(t *testing.T) {
		a, b, j, _ := setup(t)
		fr := a.frontiers(db.ScopeMembersCore)
		delete(fr, b.dev.ID)
		r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
		deleteFourth(t, a)
		revoke(t, a, b)
		own := ownChange(j)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartRebuildBehind, Replacement: r.path})
		if base := j.coreBase(); base != r.path {
			t.Errorf("members.core rebuilt from %q, want %q", base, r.path)
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Pinning'`); n != 1 {
			t.Errorf("a's member after pinning lost")
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
			t.Errorf("own change lost")
		}
	})
}

// When a later scope has no base, nothing is rebuilt and only that scope's
// start is reported, not the replacement chosen for members.core before it.
// Every scope of the rebuild (all of them, members.core is affected) stays
// incomplete with its rebuild pending.
func TestPinnedRebuildStartsOnlyAfterRebuild(t *testing.T) {
	t.Parallel()
	a, b, j, c := rebuildClub(t, false)
	if err := a.tr.Delete(ctx, c.path); err != nil {
		t.Fatal(err)
	}
	revoke(t, a, b)
	a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, c.hdr.Streams)
	missing := layout.SnapshotPath(db.ScopeMembersContact, 1, "000000000001-0000", a.dev.ID)
	rep, err := revalidateNow(t, j, func(cp *checkpoint.Checkpoint) {
		floor := segmentFloor(t, a, 3)
		floor.Seq = 99
		cp.Scopes[db.ScopeMembersContact] = checkpoint.Scope{Kind: checkpoint.KindSnapshot,
			Snapshot:  &checkpoint.SnapshotRef{Path: missing},
			Frontiers: map[string]checkpoint.Floor{a.dev.ID: floor}}
	})
	if err != nil {
		t.Fatal(err)
	}
	wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersContact, Reason: StartPinnedMissing})
	if len(rep.Rebuilt) != 0 {
		t.Errorf("rebuilt %v", rep.Rebuilt)
	}
	all := readable(j.club.Head(), j.dev.ID)
	if !slices.Equal(sortedScopes(rep.Incomplete), all) {
		t.Errorf("incomplete %v, want %v", rep.Incomplete, all)
	}
	p := j.pending()
	if len(p) != len(all) {
		t.Errorf("pending %+v, want every scope %v", p, all)
	}
	for _, s := range all {
		if r, ok := p[s]; !ok || r.reason != StartPinnedMissing || r.warning {
			t.Errorf("pending %s: %+v (%v), want %s without a warning", s, r, ok, StartPinnedMissing)
		}
	}
	if base := j.coreBase(); base != c.path {
		t.Errorf("members.core based on %q, want the pinned %q", base, c.path)
	}
	if n := j.count(`SELECT COUNT(*) FROM members`); n != 4 {
		t.Errorf("%d members, want 4", n)
	}
}

// A change still in the outbox (not flushed before the revocation check)
// survives a rebuild that does not happen and one that does, and is uploaded
// with the next sync.
func TestPinnedRebuildKeepsOutbox(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		swap    bool // the pinned snapshot is swapped: no base, no rebuild
		rebuilt bool
	}{{"no base", true, false}, {"rebuilt", false, true}} {
		t.Run(tc.name, func(t *testing.T) {
			a, b, j, c := rebuildClub(t, true)
			if tc.swap {
				a.tr.(*transport.Memory).Put(c.path, []byte("swapped"))
			}
			revoke(t, a, b)
			own := ownChange(j)
			if n := j.count(`SELECT COUNT(*) FROM sync_outbox`); n == 0 {
				t.Fatal("own change not in the outbox")
			}
			rep, err := revalidateNow(t, j, nil)
			if err != nil {
				t.Fatal(err)
			}
			if got := slices.Contains(rep.Rebuilt, db.ScopeMembersCore); got != tc.rebuilt {
				t.Errorf("rebuilt %v", rep.Rebuilt)
			}
			if n := j.count(`SELECT COUNT(*) FROM sync_outbox`); n == 0 {
				t.Error("outbox emptied by the revocation check")
			}
			if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
				t.Errorf("own change lost")
			}
			j.sync()
			if n := j.count(`SELECT COUNT(*) FROM sync_outbox`); n != 0 {
				t.Errorf("%d outbox entries after the sync, want 0", n)
			}
			a.sync()
			if n := a.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
				t.Errorf("own change not uploaded to a")
			}
		})
	}
}

// placeholders replaces a's segments of members.core with the given seqs by
// files that keep the segment name but do not verify, as a folder writer or a
// half-synced cloud file would leave them.
func placeholders(a *node, seqs ...uint64) {
	for _, seq := range seqs {
		a.tr.(*transport.Memory).Put(layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, seq), []byte("placeholder"))
	}
}

// afterPinning is rebuildClubWith where a writes a fourth segment after j
// started, which j verifies before the revocation.
func afterPinning(t *testing.T) (a, b, j *node, c *base) {
	t.Helper()
	a, b, j, c = rebuildClubWith(t, false, func(a *node) {
		a.member(6, "After", "Pinning")
		a.sync()
	})
	if st, seq := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 4 {
		t.Fatalf("stream of a on j: %s at %d, want ok at 4", st, seq)
	}
	return a, b, j, c
}

// wantPinningKept checks that a's member written after pinning, and a's
// stream position seq on j, survived.
func wantPinningKept(t *testing.T, j, a *node, seq int) {
	t.Helper()
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Pinning'`); seq == 4 && n != 1 {
		t.Errorf("a's member after pinning lost")
	}
	if st, got := j.stream(a.dev.ID, db.ScopeMembersCore); st != StatusOK || got != seq {
		t.Errorf("stream of a on j: %s at %d, want ok at %d", st, got, seq)
	}
}

// Segments in the folder under the right names that do not verify do not
// let a base reach the verified positions: nothing is reset, and no verified
// data is rolled back (the pull would refuse the files only after a reset).
func TestPinnedRebuildPlaceholderSegments(t *testing.T) {
	t.Parallel()
	t.Run("kind snapshot", func(t *testing.T) {
		a, b, j, c := afterPinning(t)
		placeholders(a, 4)
		revoke(t, a, b)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind})
		wantPinningKept(t, j, a, 4)
	})
	t.Run("kind streams", func(t *testing.T) {
		a, b, j := rebuildStreamsClub(t)
		initial := a.initialSnapshot(db.ScopeMembersCore)
		placeholders(a, 1, 2, 3)
		revoke(t, a, b)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), initial, own, ScopeStart{Reason: StartRebuildBehind})
		wantPinningKept(t, j, a, 3)
	})
}

// vanishing is a transport from which path disappears: with trigger set,
// after the first listing of segments that follows a read of trigger;
// without, right after path itself was read.
type vanishing struct {
	transport.Transport
	t             *testing.T
	path, trigger string
	armed, gone   bool
}

func (v *vanishing) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	raw, err := v.Transport.GetLimited(ctx, path, limit)
	if path == v.trigger {
		v.armed = true
	}
	if err == nil && v.trigger == "" && path == v.path {
		v.vanish(ctx)
	}
	return raw, err
}

func (v *vanishing) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	files, err := v.Transport.List(ctx, prefix)
	if err == nil && v.armed && prefix == "segments/" {
		v.vanish(ctx)
	}
	return files, err
}

func (v *vanishing) vanish(ctx context.Context) {
	if v.gone {
		return
	}
	v.gone = true
	if err := v.Transport.Delete(ctx, v.path); err != nil {
		v.t.Error(err)
	}
}

// A segment the base needs that disappears while the rebuild runs (honest
// compaction, or a cloud client) never rolls back verified data: either the
// rebuild applies the bytes it verified, or nothing is reset.
func TestPinnedRebuildSegmentVanishes(t *testing.T) {
	t.Parallel()
	t.Run("after it was listed", func(t *testing.T) {
		a, b, j, c := afterPinning(t)
		revoke(t, a, b)
		own := ownChange(j)
		v := &vanishing{Transport: j.tr, t: t, path: layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4), trigger: c.path}
		j.eng.Tr = v
		j.sync()
		if !v.gone {
			t.Fatal("segment 4 did not vanish")
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
			t.Errorf("own change lost")
		}
		wantPinningKept(t, j, a, 4)
	})
	t.Run("after it was read", func(t *testing.T) {
		a, b, j, c := afterPinning(t)
		revoke(t, a, b)
		own := ownChange(j)
		v := &vanishing{Transport: j.tr, t: t, path: layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)}
		j.eng.Tr = v
		rep := j.sync()
		if !v.gone {
			t.Fatal("segment 4 did not vanish")
		}
		if len(rep.Starts) != 0 {
			t.Errorf("starts %+v", rep.Starts)
		}
		wantRebuilt(t, j, rep, c.path, own)
		wantPinningKept(t, j, a, 4)
	})
}

// closeGap refuses, inside the rebuild transaction, a stream that ends short
// of its target or at it with another hash, so that the transaction is
// rolled back.
func TestCloseGapChecksTargets(t *testing.T) {
	t.Parallel()
	a, _, j, _ := afterPinning(t)
	var hash string
	if err := j.conn.QueryRow(`SELECT hash FROM sync_streams WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		need target
		lost bool
	}{
		{"reached", target{seq: 4, hash: hash}, false},
		{"hash unknown", target{seq: 4}, false},
		{"short", target{seq: 5}, true},
		{"other hash", target{seq: 4, hash: "forked"}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &base{need: map[string]target{a.dev.ID: tc.need}}
			err := j.eng.inTx(ctx, func(tx *sql.Tx) error {
				return j.eng.closeGap(ctx, tx, j.club.Head(), db.ScopeMembersCore, b)
			})
			var lost errGapLost
			if got := errors.As(err, &lost); got != tc.lost || (!tc.lost && err != nil) {
				t.Errorf("closeGap: %v", err)
			}
		})
	}
}

// A base whose segments, or whose own frontier, end at the verified
// position with another hash than this device verified there is a fork:
// nothing is reset, with a security warning.
func TestPinnedRebuildForkAtVerified(t *testing.T) {
	t.Parallel()
	t.Run("segments", func(t *testing.T) {
		a, b, j, c := afterPinning(t)
		j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
		revoke(t, a, b)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true})
		wantPinningKept(t, j, a, 4)
	})
	t.Run("frontier", func(t *testing.T) {
		a, b, j := rebuildStreamsClub(t)
		initial := a.initialSnapshot(db.ScopeMembersCore)
		fr := a.frontiers(db.ScopeMembersCore)
		delete(fr, b.dev.ID)
		a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
		compact(t, a)
		j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
		revoke(t, a, b)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), initial, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true})
	})
}

// forkBeforeCutoff is rebuildClub where b writes a second segment that j
// applies as well. b also signs another chain of two segments, which a
// applies: revoking b on a puts b's cutoff of members.core at 2 with the
// hash of that chain's second segment, so j's stream of b stands at the
// cutoff with another segment, and the fork branches before the cutoff. The
// folder then holds j's chain again (b's key and folder write access).
func forkBeforeCutoff(t *testing.T) (a, b, j *node, c *base) {
	t.Helper()
	a, b, j, c = rebuildClub(t, false)
	b.member(9, "Fork", "Second")
	b.sync()
	j.sync()
	if st, seq := j.stream(b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 2 {
		t.Fatalf("stream of b on j: %s at %d, want ok at 2", st, seq)
	}
	mem := a.tr.(*transport.Memory)
	paths := []string{layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 1), layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)}
	var fork [][]byte
	for _, p := range paths {
		raw, err := mem.Get(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		fork = append(fork, raw)
	}
	h1 := b.craft(craft{scope: db.ScopeMembersCore, seq: 1, ops: []op.Op{memberOp("h1", "0000019a1b2c-0001", 21)}})
	prev := wire.Hash(h1)
	h2 := b.craft(craft{scope: db.ScopeMembersCore, seq: 2, prev: &prev, ops: []op.Op{memberOp("h2", "0000019a1b2c-0002", 22)}})
	mem.Put(paths[0], h1)
	mem.Put(paths[1], h2)
	a.sync()
	if st, seq := a.stream(b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 2 {
		t.Fatalf("stream of b on a: %s at %d, want ok at 2", st, seq)
	}
	mem.Put(paths[0], fork[0])
	mem.Put(paths[1], fork[1])
	v, err := a.club.Revoke(ctx, b.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cut := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; cut.Seq != 2 || cut.Hash == nil || *cut.Hash != wire.Hash(h2) {
		t.Fatalf("cutoff of members.core %+v, want 2 at the other chain", cut)
	}
	return a, b, j, c
}

// wantForkUntouched checks that j's stream of b still stands where j left
// it (at 2) and that none of the other chain's members arrived.
func wantForkUntouched(t *testing.T, j, b *node) {
	t.Helper()
	if _, seq := j.stream(b.dev.ID, db.ScopeMembersCore); seq != 2 {
		t.Errorf("stream of b on j at %d, want 2 (not reset)", seq)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name IN ('Cutoff', 'Second')`); n != 2 {
		t.Errorf("%d of b's members on j, want the 2 j held", n)
	}
	if n := j.count(`SELECT COUNT(*) FROM members WHERE id IN ('h1', 'h2')`); n != 0 {
		t.Errorf("members of the other chain on j")
	}
}

// A revoked device's stream that forked before its cutoff is not rebuilt
// from the forked segments below the cutoff: the segments up to the cutoff
// must chain to the cutoff hash (§13.2 rule 6). A validly signed segment at
// the cutoff with another hash is a fork (security warning); a missing one
// leaves the gap open. Nothing is reset either way.
func TestPinnedRebuildRevokedForkBeforeCutoff(t *testing.T) {
	t.Parallel()
	t.Run("forked segment at the cutoff", func(t *testing.T) {
		_, b, j, c := forkBeforeCutoff(t)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true})
		wantForkUntouched(t, j, b)
	})
	t.Run("forked segments below the cutoff only", func(t *testing.T) {
		a, b, j, c := forkBeforeCutoff(t)
		if err := a.tr.Delete(ctx, layout.SegmentPath(b.dev.ID, db.ScopeMembersCore, 2)); err != nil {
			t.Fatal(err)
		}
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind})
		wantForkUntouched(t, j, b)
	})
}

// revokedBelowCutoff is rebuildClubWith with a fourth device x: j verifies
// x's first segment of members.core, a verifies its first two, and both b
// (cutoff 0, below j's position) and x (cutoff 2, above it) are revoked.
func revokedBelowCutoff(t *testing.T) (a, x, j *node, c *base) {
	t.Helper()
	var b *node
	a, b, j, c = rebuildClubWith(t, false, func(a *node) {
		x = newNode(t, "x", a.tr)
		a.admit(x, acl.RoleBoard)
		x.sync()
	})
	x.member(7, "First", "Xaver")
	x.sync()
	j.sync()
	if st, seq := j.stream(x.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
		t.Fatalf("stream of x on j: %s at %d, want ok at 1", st, seq)
	}
	revoke(t, a, b)
	x.member(8, "Second", "Xaver")
	x.sync()
	a.sync()
	v, err := a.club.Revoke(ctx, x.dev.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if cut := v.Device(x.dev.ID).Cutoff[db.ScopeMembersCore]; cut.Seq != 2 {
		t.Fatalf("cutoff of x %+v, want 2", cut)
	}
	return a, x, j, c
}

// An honest revoked stream with a cutoff above 0 is rebuilt: up to the
// cutoff when j verified beyond it, and up to j's position when that is
// below the cutoff and the segments up to the cutoff chain to its hash.
// While a segment up to the cutoff is missing, nothing is reset, as the
// pull would not go on either; once it is there, the rebuild follows.
func TestPinnedRebuildRevokedCutoffHonest(t *testing.T) {
	t.Parallel()
	t.Run("verified beyond the cutoff", func(t *testing.T) {
		a, b, j, c := rebuildClub(t, false)
		a.sync()
		b.member(9, "Second", "Revoked")
		b.sync()
		j.sync()
		v, err := a.club.Revoke(ctx, b.dev.ID, nil)
		if err != nil {
			t.Fatal(err)
		}
		if cut := v.Device(b.dev.ID).Cutoff[db.ScopeMembersCore]; cut.Seq != 1 {
			t.Fatalf("cutoff of b %+v, want 1", cut)
		}
		own := ownChange(j)
		rep := j.sync()
		if len(rep.Starts) != 0 || !slices.Contains(rep.Rebuilt, db.ScopeMembersCore) {
			t.Fatalf("starts %+v, rebuilt %v", rep.Starts, rep.Rebuilt)
		}
		if base := j.coreBase(); base != c.path {
			t.Errorf("members.core rebuilt from %q, want %q", base, c.path)
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Cutoff'`); n != 1 {
			t.Errorf("b's member up to the cutoff lost")
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Revoked'`); n != 0 {
			t.Errorf("b's member beyond the cutoff kept")
		}
		if n := j.count(`SELECT COUNT(*) FROM members WHERE id = ?`, own.ID); n != 1 {
			t.Errorf("own change lost")
		}
		if st, seq := j.stream(b.dev.ID, db.ScopeMembersCore); st != StatusOK || seq != 1 {
			t.Errorf("stream of b on j: %s at %d, want ok at 1", st, seq)
		}
	})
	t.Run("verified below the cutoff", func(t *testing.T) {
		_, _, j, c := revokedBelowCutoff(t)
		own := ownChange(j)
		rep := j.sync()
		if len(rep.Starts) != 0 {
			t.Errorf("starts %+v", rep.Starts)
		}
		wantRebuilt(t, j, rep, c.path, own)
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Xaver'`); n != 2 {
			t.Errorf("%d of x's members, want 2", n)
		}
	})
	t.Run("segment up to the cutoff missing", func(t *testing.T) {
		a, x, j, c := revokedBelowCutoff(t)
		path := layout.SegmentPath(x.dev.ID, db.ScopeMembersCore, 2)
		raw, err := a.tr.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		if err := a.tr.Delete(ctx, path); err != nil {
			t.Fatal(err)
		}
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind})
		if st, seq := j.stream(x.dev.ID, db.ScopeMembersCore); seq != 1 {
			t.Errorf("stream of x on j: %s at %d, want 1", st, seq)
		}
		a.tr.(*transport.Memory).Put(path, raw)
		rep := j.sync()
		wantRebuilt(t, j, rep, c.path, own)
		if n := j.count(`SELECT COUNT(*) FROM members WHERE last_name = 'Xaver'`); n != 2 {
			t.Errorf("%d of x's members, want 2", n)
		}
	})
}

// A fork found at a replacement candidate warns even when the pinned
// snapshot was refused first without a warning (its segments are gone),
// and the candidate is listed.
func TestPinnedRebuildForkAfterBehind(t *testing.T) {
	t.Parallel()
	a, b, j, c := afterPinning(t)
	fr := a.frontiers(db.ScopeMembersCore)
	delete(fr, b.dev.ID)
	r := a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
	if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)); err != nil {
		t.Fatal(err)
	}
	j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
	revoke(t, a, b)
	own := ownChange(j)
	wantNotRebuilt(t, j, j.sync(), c.path, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true,
		ReplacementIssues: []ReplacementIssue{{Path: r.path, Reason: StartRebuildBehind, SecurityWarning: true}}})
	wantPinningKept(t, j, a, 4)
}

// A base whose frontier is beyond a verified position must chain back to
// the hash verified there when the segments in between are in the folder;
// when they are gone the hash there is not known and the base is used.
func TestPinnedRebuildFrontierBeyondVerified(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (a, j *node, r *base) {
		a, b, j, _ := rebuildClub(t, false)
		revoke(t, a, b)
		a.member(6, "After", "Revocation")
		a.sync()
		fr := a.frontiers(db.ScopeMembersCore)
		delete(fr, b.dev.ID)
		if fr[a.dev.ID].Seq != 4 {
			t.Fatalf("frontier of a at %d, want 4", fr[a.dev.ID].Seq)
		}
		r = a.writeSnapshotAt(db.ScopeMembersCore, 2, nil, fr)
		// j verified a's third segment with another hash than the one a's
		// fourth segment names.
		j.exec(`UPDATE sync_streams SET hash = 'forked' WHERE device_id = ? AND scope = ?`, a.dev.ID, db.ScopeMembersCore)
		return a, j, r
	}
	t.Run("segments in the folder", func(t *testing.T) {
		_, j, r := setup(t)
		pinned := j.coreBase()
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), pinned, own, ScopeStart{Reason: StartRebuildBehind, SecurityWarning: true,
			ReplacementIssues: []ReplacementIssue{{Path: r.path, Reason: StartRebuildBehind, SecurityWarning: true}}})
	})
	t.Run("segments gone", func(t *testing.T) {
		a, j, r := setup(t)
		if err := a.tr.Delete(ctx, layout.SegmentPath(a.dev.ID, db.ScopeMembersCore, 4)); err != nil {
			t.Fatal(err)
		}
		own := ownChange(j)
		rep := j.sync()
		wantStarts(t, rep, ScopeStart{Scope: db.ScopeMembersCore, Reason: StartRebuildBehind, SecurityWarning: true, Replacement: r.path})
		wantRebuilt(t, j, rep, r.path, own)
	})
}
