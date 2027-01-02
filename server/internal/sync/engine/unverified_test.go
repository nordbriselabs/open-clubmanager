package engine

import (
	"bytes"
	"encoding/binary"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Nothing of the engine uses a snapshot of the type "snapshot-unverified" (§15.1, ADR
// 0014 section 4). Every file here is one that the engine uses as long as it has the
// ordinary type: writeSnapshot checks that before the type is changed.

// unknownType stands for a type that a later app writes: what this code does with it is
// what an app from before "snapshot-unverified" does with that one.
const unknownType = "snapshot-of-a-later-app"

// reseal writes the snapshot of n at path again with the header as edit changes it,
// with a valid signature.
func (n *node) reseal(path string, edit func(h *segment.SnapshotHeader)) {
	n.t.Helper()
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	f, err := segment.Parse(raw)
	if err != nil {
		n.t.Fatal(err)
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		n.t.Fatal(err)
	}
	key, err := n.club.ScopeKey(ctx, h.Scope, h.Epoch)
	if err != nil {
		n.t.Fatal(err)
	}
	plain, err := f.Open(key, h.Nonce)
	if err != nil {
		n.t.Fatal(err)
	}
	edit(h)
	if raw, err = segment.Seal(*h, h.Nonce, plain, key, n.dev.Sign); err != nil {
		n.t.Fatal(err)
	}
	n.tr.(*transport.Memory).Put(path, raw)
}

// retype gives the snapshot of n at path the type typ.
func (n *node) retype(path, typ string) {
	n.t.Helper()
	n.reseal(path, func(h *segment.SnapshotHeader) { h.Type = typ })
}

// An app that does not know the type, over a whole join: the join succeeds, but nothing
// of the scope is loaded, also not from the older snapshot beside it, and there is a
// security warning. The other devices sync as before. This version does the same with
// "snapshot-unverified".
func TestUnverifiedPinnedJoin(t *testing.T) {
	t.Parallel()
	for _, typ := range []string{unknownType, segment.UnverifiedSnapshotType} {
		t.Run(typ, func(t *testing.T) {
			a, j := pinnedClub(t)
			m := newNode(t, "m", a.tr)
			a.admit(m, acl.RoleSecretary)
			syncAll(a, m)
			c := a.writeSnapshot(core, 1, nil)
			a.retype(c.path, typ)
			a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
			if st := j.club.Status(); st != club.StatusMember {
				t.Fatalf("j is %s", st)
			}
			for range 2 {
				wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedInvalid, SecurityWarning: true})
			}

			m.member(4, "Mia", "Muster")
			for range 2 {
				for _, n := range []*node{m, a} {
					if rep := n.sync(); len(rep.Incomplete)+len(rep.Starts)+len(rep.Rebuilt) != 0 {
						t.Errorf("%s: incomplete %v, starts %+v, rebuilt %v", n.name, rep.Incomplete, rep.Starts, rep.Rebuilt)
					}
				}
			}
			if n := m.count(`SELECT COUNT(*) FROM members`); n != 4 {
				t.Errorf("%d members on m, want 4", n)
			}
			converged(t, []db.Scope{core}, a, m)

			// An ordinary snapshot that may replace the pinned one ends the wait.
			r := a.writeSnapshot(core, 2, nil)
			wantStarts(t, j.sync(), ScopeStart{Scope: core, Reason: StartPinnedInvalid, SecurityWarning: true, Replacement: r.path})
			converged(t, []db.Scope{core}, a, j)
		})
	}
}

// No scope starts from it: not without a checkpoint entry, not with kind "streams" and
// not as the replacement of a pinned snapshot.
func TestUnverifiedNoStart(t *testing.T) {
	t.Parallel()
	t.Run("not pinned", func(t *testing.T) {
		a, j := pinnedClub(t)
		first := a.initialSnapshot(core)
		older := a.writeSnapshotHLC(core, hlcAt(time.Now().Add(-time.Hour), 0), nil, a.frontiers(core)).path
		a.retype(older, segment.UnverifiedSnapshotType)
		a.admitPinned(j, acl.RoleBoard, nil)
		j.refresh()
		j.eng.keys = map[keyRef][]byte{}
		if b, _, err := j.eng.findSnapshot(ctx, j.club.Chain(), core); err != nil || b == nil || b.path != first {
			t.Fatalf("base %+v, %v, want %s", b, err, first)
		}
		if err := a.tr.Delete(ctx, first); err != nil {
			t.Fatal(err)
		}
		if b, st, err := j.eng.findSnapshot(ctx, j.club.Chain(), core); err != nil || b != nil || st != nil {
			t.Fatalf("base %+v, %+v, %v, want none", b, st, err)
		}
	})
	t.Run("streams", func(t *testing.T) {
		a, j := pinnedClub(t)
		deleteSnapshots(t, a, core)
		a.retype(a.writeSnapshot(core, 1, nil).path, segment.UnverifiedSnapshotType)
		a.admitPinned(j, acl.RoleBoard, nil)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartNoBase})
	})
	t.Run("replacement", func(t *testing.T) {
		a, j := pinnedClub(t)
		c := a.writeSnapshot(core, 1, nil)
		a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))
		if err := a.tr.Delete(ctx, c.path); err != nil {
			t.Fatal(err)
		}
		a.retype(a.writeSnapshot(core, 2, nil).path, segment.UnverifiedSnapshotType)
		wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedMissing})
	})
}

// No scope is rebuilt from it, with or without a checkpoint entry.
func TestUnverifiedNoRebuild(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T) (j *node, base string) {
		a, b, j, c := rebuildClub(t, false)
		deleteSnapshots(t, a, core)
		revoke(t, a, b)
		a.retype(a.writeSnapshotAt(core, 2, nil, c.hdr.Streams).path, segment.UnverifiedSnapshotType)
		return j, c.path
	}
	t.Run("pinned", func(t *testing.T) {
		j, base := setup(t)
		own := ownChange(j)
		wantNotRebuilt(t, j, j.sync(), base, own, ScopeStart{Reason: StartPinnedMissing})
	})
	for _, tc := range unpinnedCases {
		t.Run(tc.name, func(t *testing.T) {
			j, base := setup(t)
			rep, err := revalidateUnpinned(t, j, tc.entry)
			if err != nil {
				t.Fatal(err)
			}
			if len(rep.Rebuilt) != 0 || !slices.Contains(rep.Incomplete, core) || j.coreBase() != base {
				t.Errorf("rebuilt %v, incomplete %v, base %s", rep.Rebuilt, rep.Incomplete, j.coreBase())
			}
			if p := j.pending()[core]; p.reason != StartNoBase {
				t.Errorf("pending %+v, want %s", p, StartNoBase)
			}
		})
	}
}

// It is no S0: it speaks neither against another snapshot nor for it.
func TestUnverifiedNoProof(t *testing.T) {
	t.Parallel()
	t.Run("against", func(t *testing.T) {
		a := replayClub(t)
		first := a.initialSnapshot(core)
		c := a.writeSnapshot(core, 1, nil)
		forged := a.writeSnapshotHLC(core, hlcAt(time.Now().Add(-time.Hour), 0), mallory, a.frontiers(core)).path
		if res := a.compareReplay(c); res.Verdict != ReplayDifferent || res.Base != forged {
			t.Fatalf("with the ordinary type: %+v", res)
		}
		a.retype(forged, segment.UnverifiedSnapshotType)
		if res := a.compareReplay(c); res.Verdict != ReplayEqual || res.Base != first {
			t.Errorf("replay %+v, want equal from %s", res, first)
		}
		if err := a.tr.Delete(ctx, first); err != nil {
			t.Fatal(err)
		}
		if res := a.compareReplay(c); res.Verdict != ReplayNotApplicable {
			t.Errorf("replay %+v, want none", res)
		}
	})
	t.Run("for", func(t *testing.T) {
		c := newVoidClub(t, acl.RoleBoard)
		c.write("cvc")
		syncAll(c.a, c.r)
		over := c.ownSnapshot(c.r)
		if got := c.a.issueOf(over); got != snapOK {
			t.Fatalf("issue %d with the first snapshot, want used", got)
		}
		c.a.retype(c.a.initialSnapshot(core), segment.UnverifiedSnapshotType)
		if got := c.a.issueOf(over); got != snapUnchecked {
			t.Errorf("issue %d, want unchecked", got)
		}
	})
}

// An approval passes over it, on the device that wrote it and on another admin device,
// also over one that would stop the approval if it were an ordinary snapshot.
func TestUnverifiedNotPinned(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	x, k := newNode(t, "x", a.tr), newNode(t, "k", a.tr)
	a.admit(x, acl.RoleBoard)
	syncAll(a, x)
	good := a.writeSnapshot(core, 0, nil)
	other := wire.Hash([]byte("another segment"))
	for i, tc := range []struct {
		name string
		edit func(h *segment.SnapshotHeader)
		stop error // for the ordinary type; nil: it is pinned
	}{
		{"valid", func(*segment.SnapshotHeader) {}, nil},
		{"contradicts", func(h *segment.SnapshotHeader) {
			h.Streams = map[string]segment.Frontier{a.dev.ID: {Seq: 3, Hash: &other}}
		}, ErrSnapshotConflict},
		{"newer schema", func(h *segment.SnapshotHeader) { h.Schema++ }, ErrSnapshotNewer},
		{"later access list", func(h *segment.SnapshotHeader) { h.ACLVersion = 99 }, ErrSnapshotACLPending},
	} {
		path := a.writeSnapshot(core, i+1, nil).path
		a.reseal(path, tc.edit)
		if sc, err := x.startOf(core, x.club.Chain()); !errors.Is(err, tc.stop) || (err == nil && sc.Snapshot.Path != path) {
			t.Fatalf("%s, with the ordinary type: %+v, %v", tc.name, sc, err)
		}
		a.reseal(path, func(h *segment.SnapshotHeader) { h.Type = segment.UnverifiedSnapshotType })
		for _, n := range []*node{a, x} {
			sc, err := n.startOf(core, n.club.Chain())
			if err != nil {
				t.Fatalf("%s on %s: %v", tc.name, n.name, err)
			}
			wantPinned(t, a.tr, sc, good.path)
		}
	}

	for _, p := range []struct{ admin, joins *node }{{x, j}, {a, k}} {
		if _, err := p.admin.eng.Approve(ctx, p.joins.dev.ID, p.admin.request(p.joins, acl.RoleBoard)); err != nil {
			t.Fatalf("approval by %s: %v", p.admin.name, err)
		}
		wantPinned(t, a.tr, p.admin.finish(p.joins).Scopes[core], good.path)
		rep := p.joins.sync()
		if len(rep.Starts) != 0 {
			t.Errorf("starts %+v", rep.Starts)
		}
		wantStarted(t, p.joins, rep, good.path)
	}
}

// It does not help an admin device whose state cannot be checked either: the approval
// fails as without it.
func TestUnverifiedNoApproval(t *testing.T) {
	t.Parallel()
	s, _, _ := hiddenVoid(t)
	path, _ := s.a.sealSnapshot(core, hlcAt(time.Now(), 1), nil, s.a.frontiers(core))
	s.a.retype(path, segment.UnverifiedSnapshotType)
	s.a.wantNotApproved(s.mem, ErrSnapshotUnchecked)
}

// It does not count when a device decides whether a snapshot is due, whoever wrote it,
// and causes none itself.
func TestUnverifiedNotCounted(t *testing.T) {
	t.Parallel()
	t.Run("due", func(t *testing.T) {
		for _, author := range []string{"own", "other"} {
			t.Run(author, func(t *testing.T) {
				a := replayClub(t)
				x := newNode(t, "x", a.tr)
				a.admit(x, acl.RoleBoard)
				syncAll(a, x)
				by := map[string]*node{"own": a, "other": x}[author]
				path := by.writeSnapshot(core, 1, nil).path
				a.eng.SnapshotSegments = 2
				if rep := a.sync(); len(rep.Snapshots) != 0 {
					t.Fatalf("with the ordinary type: snapshots %v", rep.Snapshots)
				}
				by.retype(path, segment.UnverifiedSnapshotType)
				if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) {
					t.Errorf("snapshots %v, want members.core", rep.Snapshots)
				}
				for range 2 {
					if rep := a.sync(); len(rep.Snapshots) != 0 {
						t.Errorf("another snapshot %v", rep.Snapshots)
					}
				}
			})
		}
	})
	t.Run("author revoked", func(t *testing.T) {
		for _, typ := range []string{segment.SnapshotType, segment.UnverifiedSnapshotType} {
			a := replayClub(t)
			x := newNode(t, "x", a.tr)
			a.admit(x, acl.RoleBoard)
			syncAll(a, x)
			x.retype(x.writeSnapshot(core, 1, nil).path, typ)
			if _, err := a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			// Only an ordinary one has to be replaced.
			if rep := a.sync(); slices.Contains(rep.Snapshots, core) != (typ == segment.SnapshotType) {
				t.Errorf("%s: snapshots %v", typ, rep.Snapshots)
			}
		}
	})
}

// Somebody with access to the folder cannot make an ordinary snapshot of it: the
// signature and the pinned hash no longer match.
func TestUnverifiedRelabelled(t *testing.T) {
	t.Parallel()
	a, j := pinnedClub(t)
	first := a.initialSnapshot(core)
	c := a.writeSnapshot(core, 1, nil)
	a.retype(c.path, segment.UnverifiedSnapshotType)
	a.admitPinned(j, acl.RoleBoard, pinSnapshot(t, a.tr, c, nil))

	raw, err := a.tr.Get(ctx, c.path)
	if err != nil {
		t.Fatal(err)
	}
	f, err := segment.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	hdr := bytes.Replace(f.Header, []byte(`"`+segment.UnverifiedSnapshotType+`"`), []byte(`"`+segment.SnapshotType+`"`), 1)
	forged := binary.BigEndian.AppendUint32([]byte(segment.Magic), uint32(len(hdr)))
	forged = append(append(forged, hdr...), raw[8+len(f.Header):]...)
	if f, err = segment.Parse(forged); err != nil {
		t.Fatal(err)
	}
	if _, err := f.SnapshotHeader(); err != nil {
		t.Fatal(err)
	}
	a.tr.(*transport.Memory).Put(c.path, forged)

	if got := a.issueOf(c.path); got != snapInvalid {
		t.Errorf("issue %d, want invalid", got)
	}
	en, _ := layout.Parse(c.path)
	if h := a.eng.signedSnapshot(a.club.Chain(), en, forged); h != nil {
		t.Errorf("taken for a signed snapshot: %+v", h)
	}
	wantPinned(t, a.tr, a.mustStart(core), first)
	wantIncomplete(t, j, j.sync(), ScopeStart{Reason: StartPinnedSwapped, SecurityWarning: true})
}
