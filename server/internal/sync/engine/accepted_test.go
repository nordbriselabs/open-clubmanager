package engine

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover what a device can vouch for itself when
// snapshots cover void segments (ADR 0010, section 4): its own snapshots and
// the one it started from.

// issueOf returns what n makes of the snapshot at path, with a new engine that
// remembers nothing.
func (n *node) issueOf(path string) snapIssue {
	n.t.Helper()
	n.eng = New(n.conn, n.club, n.tr)
	return n.issueNow(path)
}

// issueNow is issueOf with the engine n has, and what that remembers.
func (n *node) issueNow(path string) snapIssue {
	n.t.Helper()
	n.eng.keys = map[keyRef][]byte{}
	raw, err := n.tr.Get(ctx, path)
	if err != nil {
		n.t.Fatal(err)
	}
	en, _ := layout.Parse(path)
	_, issue, err := n.eng.checkSnapshot(ctx, n.club.Chain(), en, raw)
	if err != nil {
		n.t.Fatal(err)
	}
	return issue
}

// remove deletes a file from the folder and returns what puts it back.
func (c *voidClub) remove(path string) (putBack func()) {
	c.t.Helper()
	s := branchClub{t: c.t, mem: c.mem}
	return s.remove(path)
}

// ownSnapshot lets n write a snapshot of members.core and returns its path.
func (c *voidClub) ownSnapshot(n *node) string {
	c.t.Helper()
	n.eng.SnapshotSegments = 1
	if got := n.written(1); got != 1 {
		c.t.Fatalf("%s wrote %d snapshots, want 1", n.name, got)
	}
	n.eng.SnapshotSegments = 0
	return slices.Max(n.snapshotsBy(core, n.dev.ID))
}

// unprovable is a club in which nobody can replay: the initial snapshot and
// w's void segment 2 are gone.
func unprovable(t *testing.T) *voidClub {
	t.Helper()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	syncAll(c.a, c.r)
	c.want(c.r, 3, "2-2 no_write", 1, 3)
	c.remove(c.path(2))
	c.remove(c.a.initialSnapshot(core))
	return c
}

// A device writes and uses its own snapshot over a void segment without a
// replay; to others it is not checkable. The record does not lift any other
// check, and without it the snapshot is like any other.
func TestOwnSnapshotUsed(t *testing.T) {
	t.Parallel()
	c := unprovable(t)
	own := c.ownSnapshot(c.r)
	if got := c.r.issueOf(own); got != snapOK {
		t.Errorf("own snapshot: issue %d, want used", got)
	}
	if got := c.a.issueOf(own); got != snapUnchecked {
		t.Errorf("another device's: issue %d, want unchecked", got)
	}
	if sc := c.r.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != own {
		t.Errorf("checkpoint entry %+v", sc)
	}

	forged := c.r.frontiers(core)
	forged[c.w.dev.ID] = c.at(2)[c.w.dev.ID]
	path, _ := c.r.sealSnapshot(core, hlcAt(time.Now(), 9), nil, forged)
	c.r.exec(`UPDATE sync_own_snapshots SET hash = ?`, c.fileHash(path))
	if got := c.r.issueOf(path); got != snapInvalid {
		t.Errorf("own one with a frontier at a void segment: issue %d, want invalid", got)
	}
	if got := c.r.issueOf(own); got != snapUnchecked {
		t.Errorf("without its record: issue %d, want unchecked", got)
	}
}

func (c *voidClub) fileHash(path string) string {
	c.t.Helper()
	raw, err := c.mem.Get(ctx, path)
	if err != nil {
		c.t.Fatal(err)
	}
	return wire.Hash(raw)
}

// A device cannot vouch for its state while it may hold or lack changes it did
// not derive itself: it then writes no snapshot over void segments without a
// replay, and pins none.
func TestStateNotSettled(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(c *voidClub)
	}{
		{"own segments missing in the history", func(c *voidClub) {
			// As a restore leaves it: the position is raised, the ops are not back.
			c.r.exec(`INSERT INTO sync_streams (device_id, scope, seq, hash) VALUES (?, ?, 1, ?)`, c.r.dev.ID, core, c.hashes[0])
		}},
		{"own void segment in another scope", func(c *voidClub) {
			c.r.exec(`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, last_hash, causes) VALUES (?, 'finance', 1, 1, 'h', '[]')`, c.r.dev.ID)
		}},
		{"base with a void segment, no proof", func(c *voidClub) {
			c.r.exec(`UPDATE sync_scopes SET accepted = 'accepted', assumed = ? WHERE scope = ?`, `{"`+c.w.dev.ID+`":3}`, core)
		}},
		{"base from before the update is gone", func(c *voidClub) {
			c.r.exec(`UPDATE sync_scopes SET accepted = NULL, assumed = NULL WHERE scope = ?`, core)
		}},
		{"floor not reached", func(c *voidClub) {
			c.r.exec(`INSERT INTO sync_checkpoint_floors (scope, device_id, seq, hash) VALUES (?, ?, 9, 'h')`, core, c.a.dev.ID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := unprovable(t)
			other := c.ownSnapshot(c.a)
			tc.set(c)
			c.r.eng.SnapshotSegments = 1
			// A sync derives the floors from the pinned checkpoint again.
			if tc.name != "floor not reached" {
				if n := c.r.written(2); n != 0 {
					t.Errorf("%d snapshots", n)
				}
			}
			want := ErrSnapshotUnchecked
			// Two are refused before any snapshot is looked at.
			switch tc.name {
			case "own segments missing in the history":
				want = ErrOwnChangesMissing
			case "floor not reached":
				want = ErrFloorsOpen
			}
			if sc, err := c.r.startOf(core, c.r.club.Chain()); !errors.Is(err, want) {
				t.Errorf("checkpoint entry %+v, %v (newest %s)", sc, err, other)
			}
		})
	}
}

// The record is written with the snapshot or not at all, and forgotten on a
// restore.
func TestOwnSnapshotRecord(t *testing.T) {
	c := unprovable(t)
	c.r.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_own_snapshots BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	c.r.refresh()
	if _, err := c.r.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("sync: %v", err)
	}
	if n := c.r.count(`SELECT COUNT(*) FROM sync_uploads`); n != 0 {
		t.Errorf("%d files queued without the record", n)
	}
	c.r.exec(`DROP TRIGGER fail`)
	own := c.ownSnapshot(c.r)
	if n := c.r.count(`SELECT COUNT(*) FROM sync_own_snapshots WHERE path = ?`, own); n != 1 {
		t.Fatal("no record")
	}

	backup := filepath.Join(t.TempDir(), "backup.db")
	c.r.exec(`VACUUM INTO ?`, backup)
	if reason := c.r.restoreBackup(backup); reason != "" {
		t.Fatal(reason)
	}
	if n := c.r.count(`SELECT (SELECT COUNT(*) FROM sync_own_snapshots) + (SELECT COUNT(*) FROM sync_scopes WHERE accepted IS NOT NULL)`); n != 0 {
		t.Errorf("%d records left after the restore", n)
	}
	if got := c.r.issueOf(own); got != snapUnchecked {
		t.Errorf("after the restore: issue %d, want unchecked", got)
	}
}

// A device whose club has no other base left rebuilds from its own snapshot,
// and goes on writing snapshots it can vouch for.
func TestOwnSnapshotRebuild(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	x := newNode(t, "x", c.mem)
	c.a.admit(x, acl.RoleBoard)
	syncAll(c.a, c.r, x)
	c.write("cvc")
	c.r.sync()
	c.remove(c.path(2))
	c.remove(c.a.initialSnapshot(core))
	own := c.ownSnapshot(c.r)
	bad := x.member(20, "Beyond", "Cutoff").ID
	x.sync()
	c.r.sync()
	if _, err := c.a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if rep := c.r.sync(); !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 {
		t.Fatalf("rebuilt %v, incomplete %v, starts %+v", rep.Rebuilt, rep.Incomplete, rep.Starts)
	}
	if c.r.coreBase() != own || c.r.has(bad) {
		t.Errorf("rebuilt from %s, x's member %v", c.r.coreBase(), c.r.has(bad))
	}
	c.want(c.r, 3, "2-2 no_write", 1, 3)
	c.write("cc")
	c.r.sync()
	c.r.eng.SnapshotSegments = 1
	c.write("cc")
	if n := c.r.written(2); n != 1 {
		t.Errorf("%d snapshots after the rebuild, want 1", n)
	}
}

// Without another S0 a replay starts from the snapshot this device itself
// started from. If its author may not write snapshots any more, it can still
// prove one, but not refute it.
func TestReplayFromOwnBase(t *testing.T) {
	t.Parallel()
	change := func(s *replica.Snapshot) {
		for i := range s.Rows {
			if cell, ok := s.Rows[i].Cells["last_name"]; ok {
				cell.V = "Changed"
				s.Rows[i].Cells["last_name"] = cell
			}
		}
	}
	for _, revoked := range []bool{false, true} {
		t.Run(map[bool]string{false: "author active", true: "author revoked"}[revoked], func(t *testing.T) {
			c := newVoidClub(t, acl.RoleBoard)
			c.write("cvc")
			c.a.sync()
			own := c.ownSnapshot(c.a)
			e := newNode(t, "e", c.mem)
			safety := c.r.request(e, acl.RoleBoard)
			c.r.sync()
			if _, err := c.r.eng.Approve(ctx, e.dev.ID, safety); err != nil {
				t.Fatal(err)
			}
			c.r.finish(e)
			syncAll(e, c.r)
			if got := e.rows(`SELECT snapshot, accepted FROM sync_scopes WHERE scope = ?`, core); !strings.Contains(got, own) || !strings.Contains(got, "accepted=proven") {
				t.Fatalf("e started from %s", got)
			}
			c.remove(c.a.initialSnapshot(core))
			c.remove(c.path(2))
			if revoked {
				if _, err := c.r.club.Revoke(ctx, c.a.dev.ID, nil); err != nil {
					t.Fatal(err)
				}
			}
			syncAll(e, c.r)
			c.write("vc")
			syncAll(e, c.r)
			c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
			e.eng = New(e.conn, e.club, e.tr)
			if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapOK {
				t.Errorf("honest snapshot: issue %d, want used", got)
			}
			want := snapInvalid
			if revoked {
				want = snapUnchecked
			}
			if got := c.voidSnapshot(e, 2, change, c.at(5)); got != want {
				t.Errorf("other state: issue %d, want %d", got, want)
			}
			// In a marked scope the base proves and refutes nothing, also if the
			// engine had a result before (ADR 0014, section 5).
			same, _ := c.r.sealSnapshot(core, "0000019a1b2d-0004", nil, c.at(5))
			other, _ := c.r.sealSnapshot(core, "0000019a1b2d-0005", change, c.at(5))
			for _, reason := range []string{"", MarkHandover, MarkOtherBase, ""} {
				e.setMark(core, reason)
				for path, unmarked := range map[string]snapIssue{same: snapOK, other: want} {
					want := unmarked
					if reason != "" {
						want = snapUnchecked
					}
					if got := e.issueNow(path); got != want {
						t.Errorf("mark %q, same state %v: issue %d, want %d", reason, path == same, got, want)
					}
				}
			}
			c.remove(same)
			c.remove(other)
			// Accepted before its void segments were known, it is no S0.
			e.exec(`UPDATE sync_scopes SET accepted = 'accepted' WHERE scope = ?`, core)
			if got := c.voidSnapshot(e, 3, nil, c.at(5)); got != snapUnchecked {
				t.Errorf("with an unproven base: issue %d, want unchecked", got)
			}
		})
	}
}

// A base in which the device finds a void segment only while it checks another
// snapshot is no S0: two snapshots with the same effects of that segment would
// confirm each other.
func TestReplayFromTaintedBase(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleBoard)
	c := &voidClub{t: t, mem: s.mem, a: s.a, r: s.b, w: s.c}
	c.write("cvc")
	syncAll(s.a, s.b)
	// The effect of segment 2: every member but m4 is renamed.
	taint := func(st *replica.Snapshot) {
		for i := range st.Rows {
			if cell, ok := st.Rows[i].Cells["last_name"]; ok && st.Rows[i].PK["id"] != "m4" {
				cell.V = "Changed"
				st.Rows[i].Cells["last_name"] = cell
			}
		}
	}
	fr := s.b.frontiers(core)
	first, _ := s.b.sealSnapshot(core, hlcAt(time.Now(), 1), taint, fr)
	s.remove(s.a.initialSnapshot(core))
	e := newNode(t, "e", s.mem)
	s.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, s.mem, &base{path: first, hdr: &segment.SnapshotHeader{Streams: fr}}, nil))
	e.neverFills() // it would read the files below its base
	e.sync()
	// As an app version before #997, which did not read them for the start either.
	if got := e.voids(s.c, core); got == "" {
		t.Error("the check of the pinned snapshot found no void segment")
	}
	e.exec(`DELETE FROM sync_void_runs`)
	if got := e.rows(`SELECT snapshot, accepted FROM sync_scopes WHERE scope = ?`, core); !strings.Contains(got, first) || !strings.Contains(got, "accepted=accepted") || e.voids(s.c, core) != "" {
		t.Fatalf("e started from %s, void segments %q", got, e.voids(s.c, core))
	}
	c.write("c")
	s.b.sync()
	v, err := s.b.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleBoard)
	if err != nil {
		t.Fatal(err)
	}
	s.choose([]*acl.Version{v}, s.unchanged)
	s.b.refresh()
	e.refresh()
	for name, mutate := range map[string]func(*replica.Snapshot){"same effects": taint, "honest": nil} {
		path, _ := s.b.sealSnapshot(core, hlcAt(time.Now(), 2), mutate, s.b.frontiers(core))
		if got := e.issueOf(path); got != snapUnchecked {
			t.Errorf("%s: issue %d, want unchecked", name, got)
		}
		s.remove(path)
	}
}

// An own snapshot rests on the base of its state: once a void segment in that
// base becomes known, it needs a replay like any other.
func TestOwnSnapshotTaintedBase(t *testing.T) {
	c := unprovable(t)
	c.r.exec(`UPDATE sync_scopes SET accepted = 'accepted', assumed = ? WHERE scope = ?`, `{"`+c.w.dev.ID+`":3}`, core)
	c.r.exec(`CREATE TABLE kept AS SELECT * FROM sync_void_runs`)
	c.r.exec(`DELETE FROM sync_void_runs`)
	own := c.ownSnapshot(c.r)
	if got := c.r.issueOf(own); got != snapOK {
		t.Fatalf("own snapshot: issue %d", got)
	}
	c.r.exec(`INSERT INTO sync_void_runs SELECT * FROM kept`)
	if got := c.r.issueOf(own); got != snapUnchecked {
		t.Errorf("with a void segment in its base: issue %d, want unchecked", got)
	}
	// The same holds for a state rebuilt from it: it rests on the same base.
	raw, err := c.mem.Get(ctx, own)
	if err != nil {
		t.Fatal(err)
	}
	c.r.exec(`DELETE FROM sync_void_runs`)
	en, _ := layout.Parse(own)
	c.r.eng.keys = map[keyRef][]byte{}
	b, issue, err := c.r.eng.checkSnapshot(ctx, c.r.club.Chain(), en, raw)
	if err != nil || issue != snapOK {
		t.Fatalf("issue %d, %v", issue, err)
	}
	b.path = own
	if err := c.r.eng.inTx(ctx, func(tx *sql.Tx) error { return c.r.eng.loadBase(ctx, tx, core, b) }); err != nil {
		t.Fatal(err)
	}
	c.r.exec(`INSERT INTO sync_void_runs SELECT * FROM kept`)
	loaded, err := c.r.eng.ownBase(ctx, core)
	if err != nil || loaded.accepted != baseOwn {
		t.Fatalf("base %+v, %v", loaded, err)
	}
	if loaded.assumed.vouches(map[string]uint64{c.w.dev.ID: 2}) || !loaded.assumed.vouches(map[string]uint64{c.w.dev.ID: 4}) {
		t.Errorf("the state rests on %v", loaded.assumed)
	}
}

// An admin device that wrote segments itself vouches for its state too.
func TestOwnSnapshotOwnSegments(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	for i := range 3 {
		c.r.member(40+i, "Own", "Change")
		c.r.sync()
	}
	c.remove(c.path(2))
	c.remove(c.a.initialSnapshot(core))
	if _, seq := c.r.stream(c.r.dev.ID, core); seq != 3 {
		t.Fatalf("own stream at %d", seq)
	}
	own := c.ownSnapshot(c.r)
	if got := c.r.issueOf(own); got != snapOK {
		t.Errorf("own snapshot: issue %d, want used", got)
	}
	if n := c.r.count(`SELECT COUNT(*) FROM sync_own_snapshots WHERE path = ?`, own); n != 1 {
		t.Error("no record")
	}
}

// The age limit does not trust a clock that ran ahead: an own snapshot from
// the future is passed over for an older one, or for none.
func TestApproveOwnSnapshotFromFuture(t *testing.T) {
	c := unprovable(t)
	own := c.ownSnapshot(c.r)
	c.write("cc")
	c.r.eng.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	future := c.ownSnapshot(c.r)
	c.write("c")
	c.a.eng.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	c.ownSnapshot(c.a)
	c.r.eng.Now = time.Now
	if sc := c.r.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != own {
		t.Errorf("checkpoint entry %+v, want %s, not %s", sc, own, future)
	}
	c.remove(own)
	before := len(c.r.snapshotsBy(core, c.r.dev.ID))
	if sc, err := c.r.startOf(core, c.r.club.Chain()); !errors.Is(err, ErrSnapshotUnchecked) {
		t.Errorf("checkpoint entry %+v, %v", sc, err)
	}
	if n := len(c.r.snapshotsBy(core, c.r.dev.ID)); n != before {
		t.Errorf("%d more snapshots with a clock that runs ahead", n-before)
	}
}

// If the own snapshot is too old, a new one is written at once: what lies
// behind it, here a snapshot of a newer app, does not matter any more.
func TestApproveOwnSnapshotTooOld(t *testing.T) {
	c := unprovable(t)
	path, raw := c.a.sealSnapshot(core, "0000019a1b2d-0001", nil, c.a.frontiers(core))
	f, err := segment.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		t.Fatal(err)
	}
	h.Schema = segment.SchemaVersion + 1
	key, err := c.a.club.ScopeKey(ctx, core, h.Epoch)
	if err != nil {
		t.Fatal(err)
	}
	newer, err := segment.Seal(*h, h.Nonce, []byte("newer"), key, c.a.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	c.mem.Put(path, newer)
	c.write("c")
	own := c.ownSnapshot(c.r)
	c.ownSnapshot(c.a)
	c.r.eng.Now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }
	sc := c.r.mustStart(core)
	mine := c.r.snapshotsBy(core, c.r.dev.ID)
	if len(mine) != 2 || mine[0] != own || sc.Snapshot == nil || sc.Snapshot.Path != mine[1] {
		t.Errorf("checkpoint entry %+v, own snapshots %v", sc, mine)
	}
}

// While newer snapshots cannot be checked, an admin device pins its own newest
// one, whatever other ones are newer, up to an age of 30 days, and then writes
// a new one first. If that cannot be uploaded, the approval fails before the
// ACL version.
func TestApproveWithOwnSnapshot(t *testing.T) {
	t.Parallel()
	c := unprovable(t)
	own := c.ownSnapshot(c.r)
	other := c.ownSnapshot(c.a)
	e := newNode(t, "e", c.mem)
	safety := c.r.request(e, acl.RoleBoard)
	for _, days := range []int{0, 29} {
		c.r.eng.Now = func() time.Time { return time.Now().Add(time.Duration(days) * 24 * time.Hour) }
		if sc := c.r.mustStart(core); sc.Snapshot == nil || sc.Snapshot.Path != own {
			t.Fatalf("after %d days %+v, want %s (newest %s)", days, sc, own, other)
		}
	}
	c.r.eng.Now = func() time.Time { return time.Now().Add(31 * 24 * time.Hour) }

	ft := &failingCreate{Transport: c.mem, fail: "snapshots/"}
	c.r.eng.Tr = ft
	version := c.r.club.Head().ACL.Version
	if ap, err := c.r.eng.Approve(ctx, e.dev.ID, safety); ap != nil || err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("approval %+v, %v", ap, err)
	}
	if c.r.refresh(); c.r.club.Head().ACL.Version != version {
		t.Error("the failed approval wrote an ACL version")
	}
	ft.fail = ""
	c.r.sync()
	if _, err := c.r.eng.Approve(ctx, e.dev.ID, safety); err != nil {
		t.Fatal(err)
	}
	mine := c.r.snapshotsBy(core, c.r.dev.ID)
	if len(mine) != 2 {
		t.Fatalf("own snapshots %v", mine)
	}
	cp := c.r.finish(e)
	wantPinned(t, c.mem, cp.Scopes[core], mine[1])
	if rep := e.sync(); len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v, starts %+v", rep.Incomplete, rep.Starts)
	}
	c.want(e, 3, "", 1, 3)
}

// A snapshot that contradicts what this device verified stops an approval also
// behind one that cannot be checked.
func TestApproveUncheckedConflict(t *testing.T) {
	c := unprovable(t)
	c.ownSnapshot(c.r)
	fr := c.r.frontiers(core)
	fr[c.w.dev.ID] = c.at(3)[c.w.dev.ID]
	h := "sha256:" + strings.Repeat("A", 43)
	forked := fr[c.w.dev.ID]
	forked.Hash = &h
	fr[c.w.dev.ID] = forked
	putBack := c.remove(c.path(3))
	c.a.sealSnapshot(core, hlcAt(time.Now().Add(time.Second), 0), nil, fr)
	if sc, err := c.r.startOf(core, c.r.club.Chain()); !errors.Is(err, ErrSnapshotConflict) {
		t.Errorf("checkpoint entry %+v, %v", sc, err)
	}
	putBack()
}

// Two admin devices that cannot check each other's snapshots write one each
// per ACL version, not one after the other for ever.
func TestNoAlternatingSnapshots(t *testing.T) {
	t.Parallel()
	c := unprovable(t)
	round := func(rounds int) int {
		t.Helper()
		n := 0
		for range rounds {
			c.write("c")
			n += c.r.written(1) + c.a.written(1)
		}
		return n
	}
	if n := round(4); n != 2 {
		t.Errorf("%d snapshots in 4 rounds, want 2", n)
	}
	if _, err := c.a.club.ChangeRole(ctx, c.a.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	if n := round(4); n != 2 {
		t.Errorf("%d snapshots after a new ACL version, want 2", n)
	}
	c.r.eng.SnapshotSegments = 1
	if n := round(4); n == 0 {
		t.Error("the normal thresholds do not apply any more")
	}
}

// countingTransport counts the segments read and can fail to read them.
type countingTransport struct {
	transport.Transport
	reads int
	fail  bool
}

func (t *countingTransport) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if strings.HasPrefix(path, "segments/") {
		t.reads++
		if t.fail {
			return nil, errors.New("not readable now")
		}
	}
	return t.Transport.GetLimited(ctx, path, limit)
}

// A replay that led to nothing is not repeated until something changes that it
// depends on.
func TestProofNotRepeated(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cccccccvc")
	syncAll(c.a, c.r)
	c.ownSnapshot(c.r)
	putBack := c.remove(c.path(8))
	// So that a does not write a snapshot of its own, which ends the search.
	c.a.exec(`UPDATE sync_scopes SET accepted = 'unproven'`)
	ct := &countingTransport{Transport: c.mem}
	c.a.eng = New(c.a.conn, c.a.club, ct)
	c.a.sync()
	first := ct.reads
	ct.reads = 0
	c.a.sync()
	if first < 7 || ct.reads >= 7 {
		t.Errorf("%d segments read, then %d", first, ct.reads)
	}
	own := slices.Max(c.r.snapshotsBy(core, c.r.dev.ID))
	check := func() snapIssue {
		t.Helper()
		raw, err := c.mem.Get(ctx, own)
		if err != nil {
			t.Fatal(err)
		}
		en, _ := layout.Parse(own)
		c.a.eng.keys = map[keyRef][]byte{}
		_, issue, err := c.a.eng.checkSnapshot(ctx, c.a.club.Chain(), en, raw)
		if err != nil {
			t.Fatal(err)
		}
		return issue
	}
	if got := check(); got != snapUnchecked {
		t.Errorf("without the file: issue %d", got)
	}
	putBack()
	if got := check(); got != snapOK {
		t.Errorf("with the file: issue %d, want used", got)
	}
}

// A file that could not be read for the moment is no reason to give up.
func TestProofAfterReadError(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("ccvc")
	syncAll(c.a, c.r)
	// The base covers segments: only reading them shows that none is void.
	first := c.r.writeSnapshotAt(core, 1, nil, c.at(2))
	c.remove(c.a.initialSnapshot(core))
	c.a.eng = New(c.a.conn, c.a.club, &failingGet{Transport: c.mem, path: c.path(1)})
	if got := c.voidSnapshot(c.a, 2, nil, c.at(4)); got != snapUnchecked {
		t.Fatalf("issue %d (base %s)", got, first.path)
	}
	for _, p := range c.a.eng.proofs {
		t.Errorf("remembered %+v", p)
	}
}

// A segment that was void on the lost branch only and that the new base covers
// is no void segment any more: nothing warns about its device.
func TestBranchLeftVoidBelowBase(t *testing.T) {
	t.Parallel()
	for _, gone := range []bool{false, true} {
		t.Run(map[bool]string{false: "files there", true: "files gone before"}[gone], func(t *testing.T) {
			s, member := voidThenCounts(t)
			syncAll(s.a)
			s.a.writeSnapshotHLC(core, "000000000001-0000", nil, s.a.frontiers(core))
			if gone {
				putBack := s.remove(layout.SegmentPath(s.c.dev.ID, core, 1))
				if rep := s.d.sync(); !slices.Contains(rep.Incomplete, core) {
					t.Fatalf("incomplete %v", rep.Incomplete)
				}
				if got := s.d.voids(s.c, core); got != "1-1 no_write" {
					t.Errorf("the verdict changed without the file: %q", got)
				}
				putBack()
			}
			if rep := s.d.sync(); !slices.Contains(rep.Rebuilt, core) {
				t.Fatalf("rebuilt %v, incomplete %v", rep.Rebuilt, rep.Incomplete)
			}
			if en, _ := layout.Parse(s.d.coreBase()); en.HLC != "000000000001-0000" {
				t.Fatalf("rebuilt from %s", s.d.coreBase())
			}
			if got := s.d.voids(s.c, core); got != "" || s.d.warns(s.c) || !s.d.has(member) {
				t.Errorf("void segments %q, warns %v, member %v", got, s.d.warns(s.c), s.d.has(member))
			}
			s.d.wantSettled()
			converged(t, nil, s.a, s.d)
		})
	}
}

// A run splits where a segment in the middle counts now, and keeps what is
// known about the rest.
func TestJudgeRuns(t *testing.T) {
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvcv")
	c.r.sync()
	c.r.exec(`DELETE FROM sync_void_runs`)
	c.r.exec(`INSERT INTO sync_void_runs (device_id, scope, first_seq, last_seq, prev_hash, last_hash, causes, chain_broken) VALUES (?, ?, 2, 4, ?, ?, '[{"reason":"no_write","acl":9,"epoch":1}]', 1)`,
		c.w.dev.ID, core, c.hashes[0], c.hashes[3])
	c.r.eng.keys = map[keyRef][]byte{}
	judge := func(from uint64) []judgedRun {
		t.Helper()
		judged, err := c.r.eng.judgeRuns(ctx, c.r.club.Chain(), from, readable(c.r.club.Head(), c.r.dev.ID))
		if err != nil {
			t.Fatal(err)
		}
		return judged
	}
	if got := judge(10); len(got) != 0 {
		t.Errorf("checked although every branch says the same: %+v", got)
	}
	judged := judge(1)
	if err := c.r.eng.inTx(ctx, func(tx *sql.Tx) error { return saveJudged(ctx, tx, judged) }); err != nil {
		t.Fatal(err)
	}
	if got := c.r.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("runs %q", got)
	}
	if got := c.r.rows(`SELECT first_seq, prev_hash, chain_broken FROM sync_void_runs ORDER BY first_seq`); got !=
		"first_seq=2 prev_hash="+c.hashes[0]+" chain_broken=0 \nfirst_seq=4 prev_hash="+c.hashes[2]+" chain_broken=1 \n" {
		t.Errorf("rows %s", got)
	}
}
