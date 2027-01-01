package engine

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// An approval names a start from which the new device reaches every floor, or it
// fails before anything is written (§8.4, "Reachable start").

// cannotWrite keeps n from writing a snapshot of s: a stream of it waits.
func (n *node) cannotWrite(s db.Scope) (undo func()) {
	n.t.Helper()
	const other = "waits"
	n.exec(`INSERT INTO sync_streams (device_id, scope, seq, status) VALUES (?, ?, 0, ?)`, other, s, StatusWaiting)
	return func() { n.exec(`DELETE FROM sync_streams WHERE device_id = ?`, other) }
}

// wantNotApproved checks that n refuses to approve a new device for want, and that
// this wrote no file, no ACL version and no record.
func (n *node) wantNotApproved(mem *transport.Memory, want error) {
	n.t.Helper()
	e := newNode(n.t, "refused", mem)
	safety := n.request(e, acl.RoleBoard)
	list := func() (out []string) {
		n.t.Helper()
		files, err := mem.List(ctx, "")
		if err != nil {
			n.t.Fatal(err)
		}
		for _, f := range files {
			out = append(out, f.Path)
		}
		slices.Sort(out)
		return out
	}
	version, before := n.club.Head().ACL.Version, list()
	ap, err := n.eng.Approve(ctx, e.dev.ID, safety)
	var nr *ScopeNotReadyError
	if ap != nil || !errors.Is(err, want) || !errors.As(err, &nr) {
		n.t.Errorf("approval %+v, %v, want %v", ap, err, want)
	}
	if n.refresh(); n.club.Head().ACL.Version != version {
		n.t.Error("the refused approval wrote an ACL version")
	}
	if after := list(); !slices.Equal(after, before) {
		n.t.Errorf("the refused approval wrote files: %v, before %v", after, before)
	}
	if c := n.count(`SELECT (SELECT COUNT(*) FROM sync_uploads) + (SELECT COUNT(*) FROM sync_issued_checkpoints WHERE device_id = ?)`, e.dev.ID); c != 0 {
		n.t.Errorf("%d records left", c)
	}
}

// joins lets n approve a new device, which has to be complete after its first sync
// and hold the same data as n.
func (n *node) joins(mem *transport.Memory) *checkpoint.Checkpoint {
	n.t.Helper()
	e := newNode(n.t, "joins", mem)
	if _, err := n.eng.Approve(ctx, e.dev.ID, n.request(e, acl.RoleBoard)); err != nil {
		n.t.Fatal(err)
	}
	cp := n.finish(e)
	if rep := e.sync(); len(rep.Incomplete)+len(rep.Starts) != 0 {
		n.t.Errorf("incomplete %v, starts %+v, floors %s", rep.Incomplete, rep.Starts, e.rows(`SELECT device_id, seq, reached_at FROM sync_checkpoint_floors`))
	}
	converged(n.t, []db.Scope{core}, n, e)
	return cp
}

// sendOnly writes and uploads n's unsent changes without reading anything.
func (n *node) sendOnly() {
	n.t.Helper()
	defer n.eng.withKeys()()
	rep := &Report{}
	if err := n.eng.send(ctx, n.club.Chain(), nil, rep); err != nil || rep.UploadErr != nil {
		n.t.Fatalf("send: %v, %v", err, rep.UploadErr)
	}
}

// revoke removes w, with the cutoff seq in members.core, or none with 0.
func (c *voidClub) revoke(seq int) {
	c.t.Helper()
	cut := map[db.Scope]acl.Cutoff{}
	if seq > 0 {
		for _, s := range db.Scopes {
			cut[s] = acl.Cutoff{}
		}
		cut[core] = acl.Cutoff{Seq: uint64(seq), Hash: &c.hashes[seq-1]}
	}
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, cut); err != nil {
		c.t.Fatal(err)
	}
}

// The base of a cannot be checked, and a file behind the first snapshot of the club
// is gone: a may not vouch for its state, and the new device would wait for ever.
func TestApproveBaseDueSegmentMissing(t *testing.T) {
	t.Parallel()
	s := newDueClub(t, true, false)
	s.wantDue()
	if s.a.initialSnapshot(core) == "" {
		t.Fatal("no first snapshot")
	}
	s.a.wantNotApproved(s.mem, ErrSnapshotGap)
}

// Without any ACL fork: a file behind the newest snapshot is gone. The device writes
// a snapshot of its own, and the new device is complete.
func TestApproveSegmentMissing(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		other bool          // the file is of another device's stream
		ahead time.Duration // how far the newest snapshot lies ahead of a's clock
	}{{name: "own stream"}, {name: "stream of another device", other: true}, {name: "clock of its author ahead", other: true, ahead: 30 * time.Minute}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			a := replayClub(t)
			mem := a.tr.(*transport.Memory)
			b := newNode(t, "b", mem)
			a.admit(b, acl.RoleBoard)
			syncAll(a, b)
			newest := b.writeSnapshotHLC(core, hlcAt(time.Now().Add(tc.ahead), 1), nil, b.frontiers(core)).path
			w := a
			if tc.other {
				w = b
			}
			at := w.frontiers(core)[w.dev.ID].Seq
			for i := range 3 {
				w.member(4+i, "Later", "Muster")
				w.sync()
			}
			syncAll(a, b)
			mustDelete(t, mem, layout.SegmentPath(w.dev.ID, core, at+2))
			cp := a.joins(mem)
			own := a.snapshotsBy(core, a.dev.ID)
			if got := cp.Scopes[core].Snapshot; got == nil || got.Path == newest || got.Path != own[len(own)-1] {
				t.Errorf("pinned %+v, own snapshots %v", got, own)
			}
			wantIssued(t, cp.Scopes[core], w.dev.ID, segmentFloor(t, w, at+3))
			// The next approval takes the same one.
			a.joins(mem)
			if got := a.snapshotsBy(core, a.dev.ID); len(got) != len(own) {
				t.Errorf("snapshots %v, before %v", got, own)
			}
		})
	}
}

// gapClub is a club of one device whose newest snapshot of core has the segment right
// after it missing.
func gapClub(t *testing.T) (a *node, mem *transport.Memory, putBack func()) {
	t.Helper()
	a = replayClub(t)
	mem = a.tr.(*transport.Memory)
	a.writeSnapshot(core, 1, nil)
	a.member(4, "Mia", "Muster")
	a.sync()
	s := branchClub{t: t, mem: mem}
	return a, mem, s.remove(layout.SegmentPath(a.dev.ID, core, 4))
}

// If the device cannot write a snapshot, the approval fails until the file is back.
func TestApproveSegmentMissingRefused(t *testing.T) {
	t.Parallel()
	t.Run("a stream waits", func(t *testing.T) {
		a, mem, putBack := gapClub(t)
		undo := a.cannotWrite(core)
		a.wantNotApproved(mem, ErrSnapshotGap)
		// The message names the file to look for.
		if _, err := a.startOf(core, a.club.Chain()); err == nil || !strings.Contains(err.Error(), layout.SegmentPath(a.dev.ID, core, 4)) {
			t.Errorf("error %v", err)
		}
		undo()
		putBack()
		a.joins(mem)
	})
	t.Run("only in a later scope", func(t *testing.T) {
		// core could get its snapshot, but is not written for an approval that fails.
		a, mem, _ := gapClub(t)
		a.cannotWrite(db.ScopeFinance)
		a.exec(`INSERT INTO sync_streams (device_id, scope, seq, snapshot_owed) VALUES (?, ?, 0, 1)
			ON CONFLICT (device_id, scope) DO UPDATE SET snapshot_owed = 1`, a.dev.ID, db.ScopeFinance)
		a.wantNotApproved(mem, ErrSnapshotOwed)
	})
	t.Run("newest snapshot too far ahead", func(t *testing.T) {
		// A new one would lie behind it, or the clock would run away.
		a, mem, _ := gapClub(t)
		a.sealSnapshot(core, hlcAt(time.Now().Add(3*time.Hour), 0), nil, a.frontiers(core))
		a.wantNotApproved(mem, ErrSnapshotGap)
	})
}

// The newest snapshot is ahead of x in b's stream and behind it in x's own one, where
// a file is gone. The floor of b's stream stays at the snapshot's position: x's own
// snapshot helps only if the files up to it are there.
func TestApproveSegmentMissingBehindSnapshot(t *testing.T) {
	t.Parallel()
	for _, there := range []bool{true, false} {
		a, x, b, _, _ := cutoffClub(t)
		mem := a.tr.(*transport.Memory)
		x.refresh()
		for i := range 2 {
			x.member(7+i, "Of", "X")
			x.sendOnly()
		}
		if _, seq := x.stream(b.dev.ID, core); seq != 1 {
			t.Fatalf("x holds b's stream at %d, want 1", seq)
		}
		mustDelete(t, mem, layout.SegmentPath(x.dev.ID, core, 1))
		if !there {
			mustDelete(t, mem, layout.SegmentPath(b.dev.ID, core, 2))
			x.wantNotApproved(mem, ErrSnapshotGap)
			continue
		}
		e := newNode(t, "e", mem)
		if _, err := x.eng.Approve(ctx, e.dev.ID, x.request(e, acl.RoleBoard)); err != nil {
			t.Fatal(err)
		}
		cp := x.finish(e)
		wantIssued(t, cp.Scopes[core], b.dev.ID, segmentFloor(t, b, 2))
		if rep := e.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("incomplete %v", rep.Incomplete)
		}
	}
}

// Files no floor needs stop nothing: void segments after the last one that counts,
// and what a removed device wrote beyond its cutoff.
func TestApproveMissingSegmentNotNeeded(t *testing.T) {
	t.Parallel()
	t.Run("void segments at the end", func(t *testing.T) {
		c := newVoidClub(t, acl.RoleBoard)
		c.write("cvcvv")
		c.r.sync()
		c.want(c.r, 3, "2-2 no_write,4-5 no_write", 1, 3)
		c.remove(c.path(4))
		c.remove(c.path(5))
		cp := c.r.joins(c.mem)
		if got := cp.Scopes[core].Snapshot; got == nil || got.Path != c.a.initialSnapshot(core) {
			t.Errorf("pinned %+v, want the first snapshot", got)
		}
	})
	t.Run("void segment in between", func(t *testing.T) {
		// The chain runs through it, so this one is needed.
		c := newVoidClub(t, acl.RoleBoard)
		c.write("cvc")
		c.r.sync()
		c.remove(c.path(2))
		if cp := c.r.joins(c.mem); cp.Scopes[core].Snapshot.Path != c.r.snapshotsBy(core, c.r.dev.ID)[0] {
			t.Errorf("pinned %+v", cp.Scopes[core].Snapshot)
		}
	})
	t.Run("beyond a cutoff", func(t *testing.T) {
		c := newVoidClub(t, acl.RoleBoard)
		c.write("ccc")
		c.r.sync()
		c.revoke(2)
		c.r.sync()
		c.want(c.r, 2, "", 1, 2)
		c.remove(c.path(3))
		c.r.cannotWrite(core)
		cp := c.r.joins(c.mem)
		if got := cp.Scopes[core].Frontiers[c.w.dev.ID]; got.Seq != 2 {
			t.Errorf("floor %+v, want the cutoff", got)
		}
	})
	t.Run("without a cutoff", func(t *testing.T) {
		c := newVoidClub(t, acl.RoleCoach)
		c.write("vv")
		c.r.sync()
		c.revoke(0)
		c.r.sync()
		c.remove(c.path(1))
		c.r.cannotWrite(core)
		c.r.joins(c.mem)
	})
}

// A removed device's stream is taken only with every file up to its cutoff (§13.2
// rule 6), also by a device whose floor lies before it.
func TestApproveSegmentMissingBeforeCutoff(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("c")
	c.r.sync()
	c.write("cc")
	c.revoke(3)
	putBack := c.remove(c.path(3))
	c.r.refresh()
	undo := c.r.cannotWrite(core)
	c.r.wantNotApproved(c.mem, ErrSnapshotGap)
	undo()
	c.r.joins(c.mem)
	if got := c.r.snapshotsBy(core, c.r.dev.ID); len(got) != 1 {
		t.Errorf("snapshots %v", got)
	}
	putBack()
	c.r.sync()
	c.want(c.r, 3, "", 1, 2, 3)
}

// Without a valid snapshot the device writes one. Kind "streams" is left for a device
// that cannot, if all segment files are there and its state is not in doubt.
func TestApproveStreams(t *testing.T) {
	t.Parallel()
	t.Run("writes a snapshot", func(t *testing.T) {
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		mustDelete(t, a.tr.(*transport.Memory), layout.SegmentPath(a.dev.ID, core, 1))
		if cp := a.joins(a.tr.(*transport.Memory)); cp.Scopes[core].Kind != checkpoint.KindSnapshot {
			t.Errorf("entry %+v", cp.Scopes[core])
		}
	})
	t.Run("segment missing", func(t *testing.T) {
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		a.cannotWrite(core)
		if sc := a.mustStart(core); sc.Kind != checkpoint.KindStreams {
			t.Errorf("entry %+v", sc)
		}
		mustDelete(t, a.tr.(*transport.Memory), layout.SegmentPath(a.dev.ID, core, 1))
		a.wantNotApproved(a.tr.(*transport.Memory), ErrSnapshotGap)
	})
	t.Run("base in doubt", func(t *testing.T) {
		a := replayClub(t)
		deleteSnapshots(t, a, core)
		a.exec(`UPDATE sync_scopes SET base_due = 1 WHERE scope = ?`, core)
		a.wantNotApproved(a.tr.(*transport.Memory), ErrScopeUnchecked)
	})
}

// A device that has not reached all floors of its own checkpoint hands nothing on,
// whoever wrote the newest snapshot.
func TestApproveOwnFloorOpen(t *testing.T) {
	t.Parallel()
	a := replayClub(t)
	a.exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES (?, 'other', 9, 'h')`, core)
	a.wantNotApproved(a.tr.(*transport.Memory), ErrFloorsOpen)
}

// An approval interrupted after its ACL version goes on by the same rule. Until then
// nothing goes to the new device.
func TestResumeApprovalSegmentMissing(t *testing.T) {
	t.Parallel()
	for _, writes := range []bool{false, true} {
		a, mem, putBack := gapClub(t)
		putBack()
		j := newNode(t, "j", mem)
		safety := a.request(j, acl.RoleBoard)
		a.exec(`CREATE TRIGGER store_fails BEFORE UPDATE ON sync_issued_checkpoints BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		if ap, err := a.eng.Approve(ctx, j.dev.ID, safety); ap == nil || err == nil {
			t.Fatalf("approve: %+v, %v", ap, err)
		}
		a.exec(`DROP TRIGGER store_fails`)
		mustDelete(t, mem, layout.SegmentPath(a.dev.ID, core, 4))
		if !writes {
			a.cannotWrite(core)
			before := snapshotCount(t, mem)
			for range 2 {
				if err := a.eng.ResumeApprovals(ctx); !errors.Is(err, ErrSnapshotGap) {
					t.Errorf("resume: %v", err)
				}
			}
			files, err := mem.List(ctx, layout.CheckpointsDir)
			if err != nil || len(files) != 0 || snapshotCount(t, mem) != before {
				t.Errorf("written: %v, %d snapshots, %v", files, snapshotCount(t, mem)-before, err)
			}
			putBack()
		}
		if err := a.eng.ResumeApprovals(ctx); err != nil {
			t.Fatal(err)
		}
		a.finish(j)
		if rep := j.sync(); len(rep.Incomplete) != 0 {
			t.Errorf("writes %v: incomplete %v", writes, rep.Incomplete)
		}
		converged(t, []db.Scope{core}, a, j)
	}
}
