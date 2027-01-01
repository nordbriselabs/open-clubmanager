package engine

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// The tests of this file cover void segments a device finds only by reading a
// file below its own base (ADR 0010, section 4): the base is no S0 any more,
// also once the file is gone and nothing is left in memory.

// lateVoid is a club in which e, a board device, started from the snapshot
// from, which covers w's void segment 2, while that file was missing: no check
// found it. The file is there now, but e has not read it yet. The initial
// snapshot is gone, and w wrote segments 4 (void) and 5, which e has read. x
// is another board device.
func lateVoid(t *testing.T) (c *voidClub, e, x *node, from string) {
	t.Helper()
	c = newVoidClub(t, acl.RoleBoard)
	x = newNode(t, "x", c.mem)
	c.a.admit(x, acl.RoleBoard)
	c.write("cvc")
	syncAll(c.a, c.r, x)
	fr := c.r.frontiers(core)
	c.remove(c.a.initialSnapshot(core))
	from, _ = c.r.sealSnapshot(core, "0000019a1b2c-0100", nil, fr)
	putBack := c.remove(c.path(2))
	e = newNode(t, "e", c.mem)
	c.a.admitPinned(e, acl.RoleBoard, pinSnapshot(t, c.mem, &base{path: from, hdr: &segment.SnapshotHeader{Streams: fr}}, nil))
	e.sync()
	c.write("vc")
	syncAll(c.r, e)
	c.want(e, 5, "4-4 no_write", 1, 3, 5)
	if got := e.rows(`SELECT snapshot, accepted FROM sync_scopes WHERE scope = ?`, core); got != "snapshot="+from+" accepted=accepted \n" {
		t.Fatalf("e started from %s", got)
	}
	putBack()
	return c, e, x, from
}

// The base stays no S0 after the file is deleted, with a new engine and under a
// new ACL version.
func TestBaseVoidRemembered(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateVoid(t)
	e.exec(`UPDATE sync_streams SET status = 'waiting', failures = 2, detail = 'kept' WHERE device_id = ? AND scope = ?`, c.w.dev.ID, core)
	if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
		t.Fatalf("with the file: issue %d, want unchecked", got)
	}
	c.remove(c.path(2))
	e.restart()
	if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
		t.Errorf("file deleted, new engine: issue %d, want unchecked", got)
	}
	if _, err := c.a.club.ChangeRole(ctx, c.w.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	e.refresh()
	if got := c.voidSnapshot(e, 3, nil, c.at(5)); got != snapUnchecked {
		t.Errorf("new ACL version: issue %d, want unchecked", got)
	}
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
	if got := e.rows(`SELECT seq, status, failures, detail FROM sync_streams WHERE device_id = ? AND scope = ?`, c.w.dev.ID, core); got !=
		"seq=5 status=waiting failures=2 detail=kept \n" {
		t.Errorf("the state of the stream changed: %s", got)
	}
}

// An ordinary sync finds the segment too. The device then vouches for no
// snapshot of its own any more, but goes on receiving.
func TestBaseVoidFoundBySync(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateVoid(t)
	c.r.sealSnapshot(core, hlcAt(time.Now(), 9), nil, c.r.frontiers(core))
	e.eng.SnapshotSegments = 1
	if n := e.written(1); n != 0 {
		t.Errorf("%d snapshots over a void segment of the base", n)
	}
	c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
	c.remove(c.path(2))
	e.restart()
	e.eng.SnapshotSegments = 1
	c.write("c")
	if n := e.written(2); n != 0 {
		t.Errorf("%d snapshots with a new engine", n)
	}
	c.want(e, 6, "2-2 no_write,4-4 no_write", 1, 3, 5, 6)
	if rep := e.sync(); len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v", rep.Incomplete)
	}
}

// The segment is remembered as well if the snapshot that showed it was proven
// from another S0, so that the base itself was not needed.
func TestBaseVoidFoundWithOtherProof(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvc")
	c.r.sync()
	from, _ := c.r.sealSnapshot(core, "0000019a1b2c-0100", nil, c.r.frontiers(core))
	c.write("vc")
	c.r.sync()
	// r as if it had started from that snapshot before the file was there.
	c.r.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'accepted', assumed = NULL WHERE scope = ?`, from, c.fileHash(from), core)
	c.r.exec(`DELETE FROM sync_void_runs WHERE first_seq = 2`)
	path, _ := c.r.sealSnapshot(core, "0000019a1b2d-0100", nil, c.r.frontiers(core))
	if got := c.r.issueOf(path); got != snapOK {
		t.Fatalf("issue %d, want used", got)
	}
	if got := c.r.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
	c.remove(c.path(2))
	c.remove(c.a.initialSnapshot(core))
	if got := c.r.issueOf(path); got != snapUnchecked {
		t.Errorf("issue %d, want unchecked", got)
	}
}

// The record does not take away the only base of a device: after a revocation
// it still rebuilds from it, with or without a checkpoint that pins it. The
// base is no S0 afterwards either.
func TestBaseVoidRebuild(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		set  func(t *testing.T, e *node)
		want bool // rebuilt
		due  bool // incomplete afterwards, as the base is still due to be checked
	}{
		{"pinned", func(*testing.T, *node) {}, true, false},
		{"not pinned", func(_ *testing.T, e *node) {
			e.exec(`UPDATE sync_club SET checkpoint_body = NULL, checkpoint_author = NULL, checkpoint_pinned_at = NULL, checkpoint_required = 0`)
			e.exec(`DELETE FROM sync_checkpoint_floors`)
		}, true, false},
		{"after a restore", func(t *testing.T, e *node) {
			backup := filepath.Join(t.TempDir(), "backup.db")
			e.exec(`VACUUM INTO ?`, backup)
			if reason := e.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
		}, true, false},
		{"known fork", func(_ *testing.T, e *node) {
			e.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at) SELECT 'lost', version, body, sig, '2026-12-01' FROM sync_acl WHERE version = 2`)
		}, true, false},
		// It never left a branch, so it still rebuilds after the restore. But that made
		// the base due to be checked (§8.3), and no replay is possible: it stays due.
		{"known fork, then a restore", func(t *testing.T, e *node) {
			e.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at) SELECT 'lost', version, body, sig, '2026-12-01' FROM sync_acl WHERE version = 2`)
			backup := filepath.Join(t.TempDir(), "backup.db")
			e.exec(`VACUUM INTO ?`, backup)
			if reason := e.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if got := e.rows(`SELECT COALESCE(accepted, 'none') AS accepted FROM sync_scopes WHERE scope = ?`, core); got != "accepted=none \n" {
				t.Fatalf("after the restore: %s", got)
			}
		}, true, true},
		// Left since it was accepted: the base has to be checked anew.
		{"branch left", func(_ *testing.T, e *node) {
			e.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, seen_at, left_at, recheck)
				SELECT 'lost', version, body, sig, '2026-12-01', '2026-12-01', 'done' FROM sync_acl WHERE version = 2`)
			e.exec(`UPDATE sync_scopes SET accepted = NULL`)
		}, false, false},
		// Nobody but the approving device ever vouched for it, as before.
		{"unproven", func(_ *testing.T, e *node) { e.exec(`UPDATE sync_scopes SET accepted = 'unproven'`) }, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			c, e, x, from := lateVoid(t)
			if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
				t.Fatalf("issue %d, want unchecked", got)
			}
			c.remove(c.path(2))
			for _, n := range []*node{c.a, c.r, x} {
				for _, p := range n.snapshotsBy(core, n.dev.ID) {
					if p != from {
						c.remove(p)
					}
				}
			}
			tc.set(t, e)
			e.restart()
			bad := x.member(20, "Beyond", "Cutoff").ID
			x.sync()
			e.sync()
			if !e.has(bad) {
				t.Fatal("e did not apply the change of x")
			}
			if _, err := c.a.club.Revoke(ctx, x.dev.ID, nil); err != nil {
				t.Fatal(err)
			}
			rep := e.sync()
			if got := slices.Contains(rep.Rebuilt, core) && !e.has(bad) && slices.Contains(rep.Incomplete, core) == tc.due; got != tc.want || (e.basesDue() > 0) != tc.due {
				t.Fatalf("rebuilt %v, incomplete %v, starts %+v, %d due", rep.Rebuilt, rep.Incomplete, rep.Starts, e.basesDue())
			}
			c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
			e.restart()
			if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
				t.Errorf("after the rebuild: issue %d, want unchecked", got)
			}
		})
	}
}

// A restore keeps the record from both databases.
func TestBaseVoidRestore(t *testing.T) {
	t.Parallel()
	for _, inBackup := range []bool{false, true} {
		t.Run(map[bool]string{false: "only in the replaced database", true: "only in the backup"}[inBackup], func(t *testing.T) {
			t.Parallel()
			c, e, _, _ := lateVoid(t)
			backup := filepath.Join(t.TempDir(), "backup.db")
			if !inBackup {
				e.exec(`VACUUM INTO ?`, backup)
			}
			if got := c.voidSnapshot(e, 1, nil, c.at(5)); got != snapUnchecked {
				t.Fatalf("issue %d, want unchecked", got)
			}
			if inBackup {
				e.exec(`VACUUM INTO ?`, backup)
				e.exec(`DELETE FROM sync_void_runs WHERE first_seq = 2`)
			}
			c.remove(c.path(2))
			if reason := e.restoreBackup(backup); reason != "" {
				t.Fatal(reason)
			}
			if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
				t.Errorf("void segments %q", got)
			}
			if got := c.voidSnapshot(e, 2, nil, c.at(5)); got != snapUnchecked {
				t.Errorf("issue %d, want unchecked", got)
			}
			e.sync()
			c.want(e, 5, "2-2 no_write,4-4 no_write", 1, 3, 5)
		})
	}
}

// If the record cannot be written, the check fails, and the next one tries it
// again although nothing is read a second time.
func TestBaseVoidRecordFails(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateVoid(t)
	e.exec(`CREATE TRIGGER fail BEFORE INSERT ON sync_void_runs BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	c.r.sealSnapshot(core, hlcAt(time.Now(), 9), nil, c.r.frontiers(core))
	e.refresh()
	if _, err := e.eng.Sync(ctx); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("sync: %v", err)
	}
	if got := e.voids(c.w, core); got != "4-4 no_write" {
		t.Errorf("void segments %q", got)
	}
	e.exec(`DROP TRIGGER fail`)
	c.remove(c.path(2))
	e.sync()
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q after the next sync", got)
	}
}

// Nothing is recorded that the hash chain does not link to the base, that the
// base does not cover, or that was checked under a version the device left.
func TestBaseVoidNotRecorded(t *testing.T) {
	t.Parallel()
	c, e, _, _ := lateVoid(t)
	e.restart()
	e.eng.keys = map[keyRef][]byte{}
	record := func(name string) {
		t.Helper()
		if err := e.eng.rememberBaseFinds(ctx, e.club.Chain(), core); err != nil {
			t.Fatal(err)
		}
		if got := e.voids(c.w, core); got != "4-4 no_write" {
			t.Errorf("%s: void segments %q", name, got)
		}
	}
	putBack := c.remove(c.path(3))
	e.eng.foundVoid(c.w.dev.ID, core, 2)
	record("the segment after it is missing")
	putBack()
	// Kept for the next time if a file is there but cannot be read now.
	ct := &countingTransport{Transport: c.mem, fail: true}
	e.eng.Tr = ct
	e.eng.foundVoid(c.w.dev.ID, core, 2)
	record("not readable now")
	if e.eng.found[core][c.w.dev.ID][2] != findVoid {
		t.Error("the segment is forgotten after a read error")
	}
	e.eng.Tr, e.eng.found = c.mem, nil
	e.eng.foundVoid(c.w.dev.ID, core, 6)
	record("beyond the base")
	var hash string
	if err := e.conn.QueryRow(`SELECT acl_hash FROM sync_club`).Scan(&hash); err != nil {
		t.Fatal(err)
	}
	e.eng.foundVoid(c.w.dev.ID, core, 2)
	e.exec(`UPDATE sync_club SET acl_hash = 'other'`)
	record("another accepted version")
	e.exec(`UPDATE sync_club SET acl_hash = ?`, hash)
	if err := e.eng.rememberBaseFinds(ctx, e.club.Chain(), core); err != nil {
		t.Fatal(err)
	}
	if got := e.voids(c.w, core); got != "2-2 no_write,4-4 no_write" {
		t.Errorf("void segments %q once the version is accepted", got)
	}
}

// A segment between two runs joins them, and what a run already holds stays.
func TestAddRuns(t *testing.T) {
	t.Parallel()
	c := newVoidClub(t, acl.RoleBoard)
	c.write("cvvvc")
	c.r.sync()
	tx, err := c.r.conn.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	at := func(seq uint64) voidSegment {
		return voidSegment{seq: seq, prev: c.hashes[seq-2], hash: c.hashes[seq-1], cause: voidCause{Reason: VoidEpoch, ACL: seq, Epoch: 9}}
	}
	if err := dropRunsAt(ctx, tx, c.w.dev.ID, core, 1, 5); err != nil {
		t.Fatal(err)
	}
	for _, voids := range [][]voidSegment{{at(4)}, {at(2)}, {at(3)}, {at(4), at(3)}} {
		if err := addRuns(ctx, tx, c.w.dev.ID, core, voids); err != nil {
			t.Fatal(err)
		}
	}
	runs, err := streamRuns(ctx, tx, c.w.dev.ID, core)
	if err != nil {
		t.Fatal(err)
	}
	if len(runs) != 1 || runs[0].first != 2 || runs[0].last != 4 || runs[0].prev != c.hashes[0] || runs[0].hash != c.hashes[3] || len(runs[0].causes) != 3 {
		t.Errorf("runs %+v", runs)
	}
}
