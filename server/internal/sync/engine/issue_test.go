package engine

import (
	"crypto/sha256"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// These tests cover what the approving admin device puts into an enrollment
// checkpoint (ADR 0005, section 2). In replayClub the admin a holds its own
// members.core stream at seq 3.

const core = db.ScopeMembersCore

// startOf returns the checkpoint entry n would write for scope s.
func (n *node) startOf(s db.Scope, chain []*acl.Version) (checkpoint.Scope, error) {
	n.t.Helper()
	defer n.eng.withKeys()()
	return n.eng.scopeStart(ctx, chain, s)
}

func (n *node) mustStart(s db.Scope) checkpoint.Scope {
	n.t.Helper()
	sc, err := n.startOf(s, n.club.Chain())
	if err != nil {
		n.t.Fatal(err)
	}
	return sc
}

// wantPinned checks that sc pins the file at path.
func wantPinned(t *testing.T, tr transport.Transport, sc checkpoint.Scope, path string) {
	t.Helper()
	raw, err := tr.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	if sc.Kind != checkpoint.KindSnapshot || sc.Snapshot == nil || sc.Snapshot.Path != path || sc.Snapshot.Hash != sha256.Sum256(raw) {
		t.Fatalf("entry %+v (%+v), want the snapshot %s", sc, sc.Snapshot, path)
	}
}

func wantIssued(t *testing.T, sc checkpoint.Scope, device string, want checkpoint.Floor) {
	t.Helper()
	got, ok := sc.Frontiers[device]
	if !ok || got.Seq != want.Seq || (got.Hash == nil) != (want.Hash == nil) || (got.Hash != nil && *got.Hash != *want.Hash) {
		t.Fatalf("floor %+v (named: %t), want %+v", got, ok, want)
	}
}

func deleteSnapshots(t *testing.T, n *node, s db.Scope) {
	t.Helper()
	files, err := n.eng.snapshotFiles(ctx, s)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if err := n.tr.Delete(ctx, f.path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestIssueNewestSnapshot(t *testing.T) {
	a := replayClub(t)
	a.writeSnapshot(core, 1, nil)
	newest := a.writeSnapshot(core, 2, nil)
	sc := a.mustStart(core)
	wantPinned(t, a.tr, sc, newest.path)
	wantIssued(t, sc, a.dev.ID, segmentFloor(t, a, 3))

	// The own position goes beyond the snapshot, but not beyond what was
	// uploaded.
	a.member(4, "Mia", "Muster")
	a.sync()
	sc = a.mustStart(core)
	wantPinned(t, a.tr, sc, newest.path)
	wantIssued(t, sc, a.dev.ID, segmentFloor(t, a, 4))

	a.eng.Tr = &failingCreate{Transport: a.tr, fail: "segments/"}
	for i := range 2 {
		a.member(5+i, "Offline", "Muster")
		if rep, err := a.eng.Sync(ctx); err != nil || rep.UploadErr == nil {
			t.Fatalf("upload: %+v, %v", rep, err)
		}
	}
	if _, seq := a.stream(a.dev.ID, core); seq != 6 {
		t.Fatalf("own stream at %d, want 6", seq)
	}
	wantIssued(t, a.mustStart(core), a.dev.ID, segmentFloor(t, a, 4))
}

// Files that are no valid snapshot never stop an approval: garbage, a
// snapshot with a broken signature, one of a device that may not write one.
func TestIssueSkipsForgedSnapshots(t *testing.T) {
	a := replayClub(t)
	mem := a.tr.(*transport.Memory)
	good := a.writeSnapshot(core, 1, nil)
	raw, _ := mem.Get(ctx, good.path)
	broken := slices.Clone(raw)
	broken[len(broken)-1] ^= 1
	mem.Put(layout.SnapshotPath(core, 1, "fffffffffff0-0000", a.dev.ID), broken)
	mem.Put(layout.SnapshotPath(core, 1, "fffffffffff1-0000", a.dev.ID), []byte("garbage"))
	b := newNode(t, "b", mem)
	a.admit(b, acl.RoleSecretary)
	b.sync()
	b.sealSnapshot(core, "fffffffffff2-0000", nil, nil)
	wantPinned(t, mem, a.mustStart(core), good.path)
}

// Without a valid snapshot in the folder, and if the device cannot write one,
// the entry has kind "streams" with the own positions as floors.
func TestIssueStreams(t *testing.T) {
	a := replayClub(t)
	deleteSnapshots(t, a, core)
	a.cannotWrite(core)
	sc := a.mustStart(core)
	if sc.Kind != checkpoint.KindStreams || sc.Snapshot != nil {
		t.Fatalf("entry %+v", sc)
	}
	wantIssued(t, sc, a.dev.ID, segmentFloor(t, a, 3))
}

// The admin x saw b's stream only up to seq 1; the newest snapshot, written
// by a, holds it up to seq 2: the floor is the header's.
func TestIssueAdminBehindSnapshot(t *testing.T) {
	a, x, b, _, c := cutoffClub(t)
	x.refresh()
	if _, seq := x.stream(b.dev.ID, core); seq != 1 {
		t.Fatalf("x holds b's stream at %d, want 1", seq)
	}
	sc := x.mustStart(core)
	wantPinned(t, a.tr, sc, c.path)
	wantIssued(t, sc, b.dev.ID, segmentFloor(t, b, 2))
	wantIssued(t, sc, a.dev.ID, segmentFloor(t, a, 3))
}

// a applied b's stream up to seq 2 when x revokes b at seq 1: the floor is
// the cutoff, and the snapshot beyond it is not valid any more.
func TestIssueRevokedStream(t *testing.T) {
	a, x, b, _, c := cutoffClub(t)
	revokeOnX(t, x, b)
	a.refresh()
	sc := a.mustStart(core)
	if sc.Kind != checkpoint.KindSnapshot || sc.Snapshot.Path == c.path {
		t.Fatalf("entry %+v (%+v)", sc, sc.Snapshot)
	}
	wantIssued(t, sc, b.dev.ID, segmentFloor(t, b, 1))
	// Without a cutoff for the scope nothing of the stream counts.
	head := *a.club.Head()
	body := head.ACL.Clone()
	delete(body.Device(b.dev.ID).Cutoff, core)
	head.ACL = body
	own, err := a.eng.ownPositions(ctx, &head, core)
	if err != nil || own[b.dev.ID].Seq != 0 {
		t.Fatalf("own position %+v, %v", own[b.dev.ID], err)
	}
}

// A snapshot signed by an admin that contradicts the verified position of
// this device stops the approval; a file in the folder that does not verify
// never does.
func TestIssueSnapshotConflict(t *testing.T) {
	other := wire.Hash([]byte("another segment"))
	seg := func(a *node, seq uint64) string { return layout.SegmentPath(a.dev.ID, core, seq) }
	for _, tc := range []struct {
		name     string
		seq      uint64
		change   func(a *node, mem *transport.Memory)
		conflict bool
		gap      bool // nothing shows the conflict, but the new device needs the files
	}{
		{"same seq, segment in the folder", 3, func(*node, *transport.Memory) {}, true, false},
		{"same seq, segment gone", 3, func(a *node, mem *transport.Memory) { mem.Delete(ctx, seg(a, 3)) }, true, false},
		{"prev of the next segment", 2, func(a *node, mem *transport.Memory) { mem.Delete(ctx, seg(a, 2)) }, true, false},
		{"prev further back", 1, func(a *node, mem *transport.Memory) { mem.Delete(ctx, seg(a, 1)) }, true, false},
		{"next segment gone", 2, func(a *node, mem *transport.Memory) {
			mem.Delete(ctx, seg(a, 2))
			mem.Delete(ctx, seg(a, 3))
		}, false, true},
		{"next segment does not verify", 1, func(a *node, mem *transport.Memory) {
			mem.Delete(ctx, seg(a, 1))
			raw, _ := mem.Get(ctx, seg(a, 2))
			raw[len(raw)-1] ^= 1
			mem.Put(seg(a, 2), raw)
		}, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := replayClub(t)
			mem := a.tr.(*transport.Memory)
			own := segmentFloor(t, a, 3)
			path, _ := a.sealSnapshot(core, "fffffffffff0-0000", nil, map[string]segment.Frontier{a.dev.ID: {Seq: tc.seq, Hash: &other}})
			tc.change(a, mem)
			sc, err := a.startOf(core, a.club.Chain())
			var nr *ScopeNotReadyError
			if tc.gap {
				if !errors.Is(err, ErrSnapshotGap) || !errors.As(err, &nr) || nr.Author != "" {
					t.Fatalf("error %v", err)
				}
				return
			}
			if !tc.conflict {
				if err != nil {
					t.Fatal(err)
				}
				wantPinned(t, mem, sc, path)
				wantIssued(t, sc, a.dev.ID, own)
				return
			}
			if !errors.Is(err, ErrSnapshotConflict) || !errors.As(err, &nr) || nr.Scope != core || nr.Author != a.dev.ID {
				t.Fatalf("error %v", err)
			}
		})
	}
}

// The newest snapshot is never skipped for an older one because this app
// cannot use it yet.
func TestIssueNewestSnapshotNotUsable(t *testing.T) {
	t.Parallel()
	t.Run("purges", func(t *testing.T) {
		mem := transport.NewMemory()
		a := newNode(t, "a", mem)
		a.create()
		initial := a.initialSnapshot(core)
		snapshotsWithMarks(t, mem, a, newNode(t, "w", transport.NewMemory()).dev.ID)
		// An older snapshot with purges is no obstacle.
		wantPinned(t, mem, a.mustStart(core), initial)
		if err := mem.Delete(ctx, initial); err != nil {
			t.Fatal(err)
		}
		if _, err := a.startOf(core, a.club.Chain()); !errors.Is(err, ErrSnapshotPurges) {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("ACL version not here yet", func(t *testing.T) {
		a := replayClub(t)
		a.admit(newNode(t, "b", a.tr), acl.RoleSecretary)
		a.writeSnapshot(core, 1, nil)
		if _, err := a.startOf(core, a.club.Chain()[:1]); !errors.Is(err, ErrSnapshotACLPending) {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("newer app", func(t *testing.T) {
		a := replayClub(t)
		_, raw := a.sealSnapshot(core, "fffffffffff0-0000", nil, a.frontiers(core))
		f, err := segment.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		h, err := f.SnapshotHeader()
		if err != nil {
			t.Fatal(err)
		}
		h.Schema, h.HLC = segment.SchemaVersion+1, "fffffffffff1-0000"
		key, err := a.club.ScopeKey(ctx, core, h.Epoch)
		if err != nil {
			t.Fatal(err)
		}
		data, err := segment.Seal(*h, h.Nonce, []byte("newer"), key, a.dev.Sign)
		if err != nil {
			t.Fatal(err)
		}
		a.tr.(*transport.Memory).Put(layout.SnapshotPath(core, h.Epoch, h.HLC, a.dev.ID), data)
		if _, err := a.startOf(core, a.club.Chain()); !errors.Is(err, ErrSnapshotNewer) {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("segment in the folder does not match", func(t *testing.T) {
		// The newest snapshot is ahead of x, or behind a; the folder holds
		// another file at its frontier. Nobody is blamed.
		a, x, b, _, c := cutoffClub(t)
		a.member(9, "Mia", "Muster")
		a.sync()
		a.tr.(*transport.Memory).Put(layout.SegmentPath(b.dev.ID, core, 2), []byte("replaced"))
		x.refresh()
		for _, n := range []*node{a, x} {
			var nr *ScopeNotReadyError
			if _, err := n.startOf(core, n.club.Chain()); !errors.Is(err, ErrSnapshotSegment) || !errors.As(err, &nr) || nr.Author != "" {
				t.Errorf("%s: error %v", n.name, err)
			}
		}
		// Without the wrong file the snapshot is valid again.
		a.tr.Delete(ctx, layout.SegmentPath(b.dev.ID, core, 2))
		wantPinned(t, a.tr, a.mustStart(core), c.path)
	})
	t.Run("scope key missing", func(t *testing.T) {
		a := replayClub(t)
		a.exec(`DELETE FROM sync_keys WHERE scope = ?`, core)
		if _, err := a.startOf(core, a.club.Chain()); !errors.Is(err, club.ErrMissingKey) {
			t.Fatalf("error %v", err)
		}
	})
	t.Run("scope not started", func(t *testing.T) {
		a := replayClub(t)
		a.exec(`DELETE FROM sync_scopes WHERE scope = ?`, core)
		if _, err := a.startOf(core, a.club.Chain()); !errors.Is(err, ErrScopeNotStarted) {
			t.Fatalf("error %v", err)
		}
	})
}

// request lets m ask to join n's club and returns the safety code.
func (n *node) request(m *node, role string) string {
	n.t.Helper()
	inv, err := n.club.CreateInvite(ctx, role, "", 0)
	if err != nil {
		n.t.Fatal(err)
	}
	c, err := club.Join(ctx, m.conn, m.dev, m.tr, inv.Code, "Person "+m.name, "Laptop")
	if err != nil {
		n.t.Fatal(err)
	}
	m.attach(c)
	safety, err := clubtest.Exchange(ctx, n.club, c)
	if err != nil {
		n.t.Fatal(err)
	}
	return safety
}

// finish fixes m's checkpoint file, reads out the receipt, types the code n
// releases for it, and returns the pinned checkpoint.
func (n *node) finish(m *node) *checkpoint.Checkpoint {
	n.t.Helper()
	m.refresh()
	st, err := m.club.JoinStep(ctx)
	if err != nil || st.State != club.CheckpointFixed {
		n.t.Fatalf("join step: %+v, %v", st, err)
	}
	code, err := n.club.ReleaseCheckpointCode(ctx, m.dev.ID, st.Receipt)
	if err != nil {
		n.t.Fatal(err)
	}
	if st, err := m.club.EnterCheckpointCode(ctx, code); err != nil || st.State != club.CheckpointPinned {
		n.t.Fatalf("code: %+v, %v", st, err)
	}
	cp, err := m.club.PinnedCheckpoint(ctx)
	if err != nil || cp == nil {
		n.t.Fatalf("pinned checkpoint: %v", err)
	}
	return cp
}

// The whole join with a checkpoint the admin device wrote: the new device
// starts exactly the scopes its role reads, from the pinned snapshots, and
// reaches every floor.
func TestApproveJoinsDevice(t *testing.T) {
	t.Parallel()
	for _, role := range []string{acl.RoleBoard, acl.RoleCoach} {
		t.Run(role, func(t *testing.T) {
			a, j := pinnedClub(t)
			c := a.writeSnapshot(core, 1, nil)
			a.member(4, "Mia", "Muster")
			a.sync()
			if _, err := a.eng.Approve(ctx, j.dev.ID, a.request(j, role)); err != nil {
				t.Fatal(err)
			}
			cp := a.finish(j)
			want := readable(a.club.Head(), j.dev.ID)
			if got := slices.Sorted(maps.Keys(cp.Scopes)); !slices.Equal(got, slices.Sorted(slices.Values(want))) {
				t.Fatalf("checkpoint names %v, readable %v", got, want)
			}
			wantPinned(t, a.tr, cp.Scopes[core], c.path)
			if rep := j.sync(); len(rep.Incomplete) != 0 || len(rep.Starts) != 0 {
				t.Fatalf("incomplete %v, starts %+v", rep.Incomplete, rep.Starts)
			}
			if j.coreBase() != c.path {
				t.Errorf("started from %s", j.coreBase())
			}
			a.sync()
			converged(t, want, a, j)
		})
	}
}

// A scope without a valid snapshot, which a cannot write either: the new device
// waits for one and then starts from it, against the floors of the checkpoint.
func TestApproveScopeWithoutSnapshot(t *testing.T) {
	a, j := pinnedClub(t)
	deleteSnapshots(t, a, core)
	a.cannotWrite(core)
	if _, err := a.eng.Approve(ctx, j.dev.ID, a.request(j, acl.RoleBoard)); err != nil {
		t.Fatal(err)
	}
	if cp := a.finish(j); cp.Scopes[core].Kind != checkpoint.KindStreams {
		t.Fatalf("entry %+v", cp.Scopes[core])
	}
	if rep := j.sync(); !slices.Contains(rep.Incomplete, core) {
		t.Fatalf("complete without a base: %+v", rep)
	}
	c := a.writeSnapshot(core, 1, nil)
	wantStarted(t, j, j.sync(), c.path)
}

// An approval the checkpoint cannot be built for writes no ACL version and
// no file.
func TestApproveRefusedByScope(t *testing.T) {
	a, j := pinnedClub(t)
	safety := a.request(j, acl.RoleBoard)
	a.exec(`DELETE FROM sync_scopes WHERE scope = ?`, db.ScopeFinance)
	version := a.club.Head().ACL.Version
	ap, err := a.eng.Approve(ctx, j.dev.ID, safety)
	var nr *ScopeNotReadyError
	if ap != nil || !errors.As(err, &nr) || nr.Scope != db.ScopeFinance || !errors.Is(err, ErrScopeNotStarted) {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	a.refresh()
	files, err := a.tr.List(ctx, layout.CheckpointsDir)
	if err != nil || len(files) != 0 || a.club.Head().ACL.Version != version {
		t.Fatalf("written although refused: %v, %v", files, err)
	}
}

// An approval interrupted after the ACL version is finished by the next
// run, with positions of that time.
func TestResumeApprovals(t *testing.T) {
	a, j := pinnedClub(t)
	safety := a.request(j, acl.RoleBoard)
	a.exec(`CREATE TRIGGER store_fails BEFORE UPDATE ON sync_issued_checkpoints BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	if ap, err := a.eng.Approve(ctx, j.dev.ID, safety); ap == nil || err == nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	a.exec(`DROP TRIGGER store_fails`)
	a.member(4, "Mia", "Muster")
	a.sync()
	if err := a.eng.ResumeApprovals(ctx); err != nil {
		t.Fatal(err)
	}
	wantIssued(t, a.finish(j).Scopes[core], a.dev.ID, segmentFloor(t, a, 4))
	if rep := j.sync(); len(rep.Incomplete) != 0 {
		t.Fatalf("incomplete %v", rep.Incomplete)
	}
}
