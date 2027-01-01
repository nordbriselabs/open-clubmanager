package engine

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// A file that cannot be read now takes nothing back that was found before: no stored
// security warning, no fork found earlier in the same search, and not the check of a
// base that is due (§8.3, "Bases from before the rule").

// putFork writes an old snapshot of a that names segment seq of c, whose file is gone,
// with another hash than d verified: a fork of d's state. It is from before the lost
// branch, so nothing else speaks against it.
func putFork(t *testing.T, s *branchClub, seq uint64) string {
	t.Helper()
	lost, err := s.d.eng.lostBranches(ctx, s.d.club.Chain())
	if err != nil || lost.from < 2 {
		t.Fatalf("%+v, %v", lost, err)
	}
	streams := s.a.frontiers(core)
	streams[s.c.dev.ID] = segment.Frontier{Seq: seq, Hash: ptrTo(wire.Hash([]byte("other")))}
	path, _ := s.a.sealSnapshotFor(core, lost.from-1, "000000000000-0001", nil, streams)
	return path
}

// warned reports whether rep names a fork met when members.core was to be rebuilt.
func warned(rep *Report) bool {
	return slices.ContainsFunc(rep.Starts, func(st ScopeStart) bool {
		return st.Scope == core && st.Reason == StartRebuildBehind && st.SecurityWarning && st.Replacement == ""
	})
}

// The warning of a scope that waits for its rebuild stays while a file cannot be read.
func TestPendingWarningKeptOnReadError(t *testing.T) {
	t.Parallel()
	s, own := blocked(t)
	fork := putFork(t, s, 3)
	if rep := s.d.sync(); !warned(rep) {
		t.Fatalf("starts %+v", rep.Starts)
	}
	before := s.d.pending()
	for _, sc := range readable(s.d.club.Head(), s.d.dev.ID) {
		if r := before[sc]; r.reason != StartRebuildBehind || !r.warning {
			t.Fatalf("pending %s: %+v, want a warning", sc, r)
		}
	}
	// Without the fork, so that only what is stored knows of it.
	s.d.eng.Tr = &failingGet{Transport: s.mem, path: fork}
	for range 2 {
		rep := s.d.sync()
		if got := s.d.pending(); !maps.Equal(got, before) || !slices.Contains(rep.Incomplete, core) || len(rep.Rebuilt) != 0 || !s.d.has(own) {
			t.Fatalf("pending %+v, want %+v; incomplete %v, rebuilt %v", got, before, rep.Incomplete, rep.Rebuilt)
		}
	}
	// A search that reads everything decides anew.
	s.d.eng.Tr = s.mem
	s.remove(fork)
	s.d.sync()
	if r := s.d.pending()[core]; r.reason != StartRebuildBehind || r.warning {
		t.Errorf("pending without the fork: %+v", r)
	}
}

// A fork found before the file that cannot be read is stored and reported.
func TestPendingForkFoundBeforeReadError(t *testing.T) {
	t.Parallel()
	s, _ := blocked(t)
	putFork(t, s, 3)
	// The fork is older, so it is looked at first.
	s.d.eng.Tr = &failingGet{Transport: s.mem, path: s.d.coreBase()}
	rep := s.d.sync()
	if !warned(rep) || !slices.Contains(rep.Incomplete, core) {
		t.Errorf("starts %+v, incomplete %v", rep.Starts, rep.Incomplete)
	}
	for sc, r := range s.d.pending() {
		if r.reason != StartRebuildBehind || !r.warning {
			t.Errorf("pending %s: %+v, want a warning", sc, r)
		}
	}
}

// The same while another base is looked for, for one that cannot be checked. Nothing is
// kept pending then, and the scope goes on receiving.
func TestReplaceBaseForkFoundBeforeReadError(t *testing.T) {
	t.Parallel()
	s, path, _ := lacking(t)
	s.d.update()
	s.remove(layout.SegmentPath(s.c.dev.ID, core, 2))
	putFork(t, s, 2)
	s.d.eng.Tr = &failingGet{Transport: s.mem, path: path}
	for range 2 {
		rep := s.d.sync()
		if !warned(rep) || !slices.Equal(rep.Incomplete, []db.Scope{core}) || len(rep.Rebuilt)+len(s.d.pending()) != 0 || s.d.basesDue() != 1 || s.d.coreBase() != path {
			t.Fatalf("starts %+v, incomplete %v, rebuilt %v, pending %+v, %d due", rep.Starts, rep.Incomplete, rep.Rebuilt, s.d.pending(), s.d.basesDue())
		}
	}
}

// A search that could not go on is no search without a result, with the enrollment
// checkpoint of d, which names positions only, and without one. An error of the database
// and the end of the sync bring no fork with them either: they end the sync.
func TestBaseSearchStopped(t *testing.T) {
	t.Parallel()
	s, _ := blocked(t)
	putFork(t, s, 3)
	path, chain := s.d.coreBase(), s.d.club.Chain()
	pinned, err := s.d.club.PinnedCheckpoint(ctx)
	if err != nil || pinned == nil || pinned.Scopes[core].Kind != checkpoint.KindStreams {
		t.Fatalf("checkpoint %+v, %v", pinned, err)
	}
	for name, cp := range map[string]*checkpoint.Checkpoint{"checkpoint": pinned, "no checkpoint": nil} {
		search := func(c context.Context) (*ScopeStart, error) {
			t.Helper()
			defer s.d.eng.withKeys()()
			b, st, err := s.d.eng.chooseBase(c, chain, cp, core, chain[len(chain)-1])
			if b != nil {
				t.Errorf("%s: base %s", name, b.path)
			}
			return st, err
		}
		s.d.eng.Tr = &failingGet{Transport: s.mem, path: path}
		if st, err := search(ctx); !unreadable(ctx, err) || st == nil || !st.SecurityWarning {
			t.Errorf("%s, not readable: start %+v, %v", name, st, err)
		}
		canceled, cancel := context.WithCancel(ctx)
		s.d.eng.Tr = &cancelAt{s.mem, path, cancel}
		if st, err := search(canceled); !errors.Is(err, context.Canceled) || st != nil {
			t.Errorf("%s, canceled: start %+v, %v", name, st, err)
		}
		cancel()
		s.d.eng.Tr = s.mem
		repair := s.d.breakAfter(path)
		if st, err := search(ctx); err == nil || unreadable(ctx, err) || st != nil {
			t.Errorf("%s, error of the database: start %+v, %v", name, st, err)
		}
		repair()
	}
}

// A snapshot skipped as the start of a replay because it contradicts a floor of the
// enrollment checkpoint is such a find as well.
func TestPinnedFloorConflictBeforeReadError(t *testing.T) {
	t.Parallel()
	a, b, j, _ := rebuildClub(t, false)
	revoke(t, a, b)
	first := a.initialSnapshot(core)
	x := floorConflictX(t, a, 3)
	j.refresh()
	cp, err := j.club.PinnedCheckpoint(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer j.eng.withKeys()()
	tr := j.eng.Tr
	j.eng.Tr = &failingGet{Transport: tr, path: first}
	chain := j.club.Chain()
	found, st, err := j.eng.chooseBase(ctx, chain, cp, core, chain[len(chain)-1])
	if found != nil || err == nil || !unreadable(ctx, err) {
		t.Fatalf("base %+v, %v, want a read error", found, err)
	}
	if want := (FloorConflict{Path: x.path, Author: a.dev.ID}); st == nil || !slices.Equal(st.FloorConflicts, []FloorConflict{want}) || st.Reason == "" {
		t.Errorf("start %+v, want the conflict %+v", st, want)
	}
}

// A fork of one stream stands, whatever file of another one cannot be read.
func TestBridgeForkBeforeReadError(t *testing.T) {
	t.Parallel()
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.eng.Tr = &failingGet{Transport: a.tr, path: "unread"}
	hdr := map[string]segment.Frontier{"dev-a": {Seq: 1, Hash: ptrTo("other")}}
	segs := map[string]map[uint64]string{"dev-b": {1: "unread"}}
	need := map[string]target{"dev-b": {seq: 1, hash: "h"}}
	if _, _, err := a.eng.bridge(ctx, a.club.Chain(), core, hdr, segs, need); !unreadable(ctx, err) {
		t.Fatalf("%v, want a read error", err)
	}
	need["dev-a"] = target{seq: 1, hash: "verified"}
	if _, v, err := a.eng.bridge(ctx, a.club.Chain(), core, hdr, segs, need); err != nil || v != gapFork {
		t.Errorf("verdict %d, %v, want a fork", v, err)
	}
}

// Without the file, what is stored about a base that covers nothing lets it pass. If the
// file is there and only cannot be read now, that is no reason: it is looked at later.
func TestBaseCheckEmptyStoredReadError(t *testing.T) {
	t.Parallel()
	s, path, members := lacking(t)
	s.d.update()
	s.d.exec(`UPDATE sync_scopes SET assumed = '{}' WHERE scope = ?`, core)
	s.d.eng.Tr = &failingGet{Transport: s.mem, path: path}
	for range 2 {
		rep := s.d.sync()
		if !slices.Equal(rep.Incomplete, []db.Scope{core}) || len(rep.Rebuilt) != 0 || s.d.basesDue() != 1 || s.d.coreBase() != path {
			t.Fatalf("incomplete %v, rebuilt %v, %d due, base %s", rep.Incomplete, rep.Rebuilt, s.d.basesDue(), s.d.coreBase())
		}
	}
	s.d.eng.Tr = s.mem
	if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || s.d.basesDue() != 0 || !s.d.has(members[0]) {
		t.Errorf("rebuilt %v, incomplete %v, %d due, member %v", rep.Rebuilt, rep.Incomplete, s.d.basesDue(), s.d.has(members[0]))
	}
}
