package engine

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover what happens to a device's incomplete snapshot when
// the corrected one that replaced it is lost or no longer usable (§8.4, "Corrected
// snapshot", issue #687).

// newestOwn returns the newest snapshot of the member data n wrote.
func (n *node) newestOwn() string {
	n.t.Helper()
	all := n.snapshotsBy(core, n.dev.ID)
	if len(all) == 0 {
		n.t.Fatalf("%s: no snapshot of its own", n.name)
	}
	return all[len(all)-1]
}

// floor returns the HLC from which on n's own snapshots of the member data count.
func (n *node) floor() string {
	n.t.Helper()
	return n.text(`SELECT COALESCE(MAX(snapshot_floor), '') FROM sync_streams WHERE scope = 'members.core' AND device_id = '` + n.dev.ID + `'`)
}

func hlcOf(t *testing.T, path string) string {
	t.Helper()
	en, ok := layout.Parse(path)
	if !ok {
		t.Fatalf("unparsable snapshot path %s", path)
	}
	return en.HLC
}

// corrected is restored after a wrote an incomplete snapshot, read its two segments
// back and wrote the corrected one.
func corrected(t *testing.T) (mem *transport.Memory, a, b *node, stale, good string) {
	t.Helper()
	mem, a, b, _ = restored(t)
	a.staleSnapshot()
	stale = a.newestOwn()
	if rep := a.sync(); rep.ReadBack != 2 || !slices.Equal(rep.Snapshots, []db.Scope{core}) || a.owed() {
		t.Fatalf("read back %d, snapshots %v, owed %v", rep.ReadBack, rep.Snapshots, a.owed())
	}
	good = a.newestOwn()
	return mem, a, b, stale, good
}

// wantStart admits a new device with a's engine as it is now and checks that it
// starts from a snapshot of a from floor on and holds all data.
func (n *node) wantStart(floor string, members ...int) *node {
	n.t.Helper()
	c := newNode(n.t, "new", n.tr)
	safety := n.request(c, acl.RoleBoard)
	if _, err := n.eng.Approve(ctx, c.dev.ID, safety); err != nil {
		n.t.Fatal(err)
	}
	sc := n.finish(c).Scopes[core]
	c.sync()
	for _, m := range members {
		if !c.hasMember(m) {
			n.t.Errorf("the new device lacks member %d", m)
		}
	}
	if sc.Kind != checkpoint.KindSnapshot || sc.Snapshot == nil || hlcOf(n.t, sc.Snapshot.Path) < floor {
		n.t.Errorf("the checkpoint names %+v, want a snapshot from %s on", sc.Snapshot, floor)
	}
	return c
}

// The corrected snapshot vanishes from the folder, alone or with others, as when a
// cloud client sets the folder back. An approval before the next sync writes another
// one first: it names neither the incomplete one, nor the first one of the club, and
// it does not leave the new device to the segments alone, which lack the first data.
func TestCorrectedSnapshotVanishes(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name           string
		initial, stale bool // stay in the folder
	}{{"only it", true, true}, {"and the first", false, true}, {"and the incomplete", true, false}, {"all", false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, a, b, stale, good := corrected(t)
			mustDelete(t, mem, good)
			if !tc.initial {
				mustDelete(t, mem, a.initialSnapshot(core))
			}
			if !tc.stale {
				mustDelete(t, mem, stale)
			}
			a.restart()
			before := snapshotCount(t, mem)
			if tc.stale && !tc.initial {
				// A new device replays from the oldest snapshot, here the incomplete
				// one, and stays incomplete with a security warning, also while the
				// first corrected one is there (§8.4, "Limits").
				if sc := a.mustStart(core); sc.Snapshot == nil || hlcOf(t, sc.Snapshot.Path) <= hlcOf(t, good) || snapshotCount(t, mem) != before+1 {
					t.Errorf("entry %+v, %d snapshots", sc.Snapshot, snapshotCount(t, mem))
				}
				return
			}
			c := a.wantStart(hlcOf(t, good), 1, 2, 3)
			if n := snapshotCount(t, mem); n != before+1 {
				t.Errorf("%d snapshots, want %d", n, before+1)
			}
			if n := a.written(2); n != 0 {
				t.Errorf("%d more snapshots, want 0", n)
			}
			syncAll(a, b, c)
			converged(t, []db.Scope{core}, a, b, c)
		})
	}
}

// Without an approval the next sync writes another one, exactly one, also after a
// restart: other admin devices would name the incomplete one.
func TestNextSyncReplacesVanishedCorrectedSnapshot(t *testing.T) {
	t.Parallel()
	mem, a, _, stale, good := corrected(t)
	if n := a.written(2); n != 0 {
		t.Errorf("%d snapshots beside the corrected one", n)
	}
	for range 2 {
		mustDelete(t, mem, a.newestOwn())
		if a.newestOwn() != stale {
			t.Fatalf("newest own snapshot %s, want %s", a.newestOwn(), stale)
		}
		a.restart()
		if n := a.written(3); n != 1 {
			t.Errorf("%d snapshots in 3 syncs, want 1", n)
		}
		if hlcOf(t, a.newestOwn()) < hlcOf(t, good) {
			t.Errorf("%s lies before the lost one", a.newestOwn())
		}
	}
	a.wantStart(hlcOf(t, good), 1, 2, 3)
}

// While the device cannot write another one, an approval fails before anything is
// written.
func TestApprovalFailsWithoutCorrectedSnapshot(t *testing.T) {
	t.Parallel()
	mem, a, b, _, good := corrected(t)
	mustDelete(t, mem, good)
	before := snapshotCount(t, mem)
	version := a.club.Head().ACL.Version
	// A stream that is not ok keeps a device from writing snapshots.
	a.exec(`INSERT INTO sync_streams (device_id, scope, seq, status) VALUES (?, ?, 0, ?) ON CONFLICT DO UPDATE SET status = excluded.status`, b.dev.ID, core, StatusWaiting)
	c := newNode(t, "c", mem)
	safety := a.request(c, acl.RoleBoard)
	if ap, err := a.eng.Approve(ctx, c.dev.ID, safety); ap != nil || !errors.Is(err, ErrSnapshotOwed) {
		t.Errorf("approval %+v, %v", ap, err)
	}
	if a.refresh(); a.club.Head().ACL.Version != version || snapshotCount(t, mem) != before {
		t.Error("the refused approval wrote something")
	}
	a.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, StatusOK, b.dev.ID, core)
	if _, err := a.eng.Approve(ctx, c.dev.ID, safety); err != nil {
		t.Error(err)
	}
}

// The snapshot is queued and its HLC stored in one transaction: if that fails,
// neither happens, and the next sync repeats it.
func TestSnapshotFloorIsStoredWithTheSnapshot(t *testing.T) {
	mem, a, _, _ := restored(t)
	a.staleSnapshot()
	before := snapshotCount(t, mem)
	a.exec(`CREATE TRIGGER test_stop AFTER UPDATE OF snapshot_floor ON sync_streams BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	a.refresh()
	if _, err := a.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	if a.floor() != "" || !a.owed() || a.count(`SELECT COUNT(*) FROM sync_uploads`) != 0 || snapshotCount(t, mem) != before {
		t.Fatalf("floor %q, owed %v, or a snapshot was queued", a.floor(), a.owed())
	}
	a.exec(`DROP TRIGGER test_stop`)
	a.restart()
	if rep := a.sync(); !slices.Equal(rep.Snapshots, []db.Scope{core}) || a.owed() || a.floor() != hlcOf(t, a.newestOwn()) {
		t.Errorf("snapshots %v, owed %v, floor %q, newest %s", rep.Snapshots, a.owed(), a.floor(), a.newestOwn())
	}
	// A device that owed nothing has none.
	if n := a.count(`SELECT COUNT(*) FROM sync_streams WHERE snapshot_floor != ''`); n != 1 {
		t.Errorf("%d floors, want 1", n)
	}
}

// Interrupted between writing and uploading the corrected snapshot, the device goes
// on with the same file.
func TestSnapshotFloorAfterInterruptedUpload(t *testing.T) {
	mem, a, _, _ := restored(t)
	a.staleSnapshot()
	stale := a.newestOwn()
	before := snapshotCount(t, mem)
	a.eng.Tr = &failingCreate{Transport: mem, fail: "snapshots/"}
	a.refresh()
	if rep, err := a.eng.Sync(ctx); err != nil || rep.UploadErr == nil {
		t.Fatalf("sync: %+v, %v", rep, err)
	}
	queued := a.text(`SELECT path FROM sync_uploads`)
	if a.floor() != hlcOf(t, queued) || a.newestOwn() != stale {
		t.Fatalf("floor %q, queued %s", a.floor(), queued)
	}
	a.restart()
	if a.sync(); a.newestOwn() != queued || snapshotCount(t, mem) != before+1 {
		t.Errorf("newest %s, want %s", a.newestOwn(), queued)
	}
	if n := a.written(2); n != 0 {
		t.Errorf("%d more snapshots, want 0", n)
	}
}

// A restore keeps the higher HLC of both databases. The backup here holds all
// changes, so nothing is read back after it and no snapshot is owed.
func TestSnapshotFloorSurvivesRestore(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name    string
		prepare func(a *node, backup string)
	}{
		{"from before the corrected snapshot", func(a *node, backup string) { editBackup(a.t, backup, `UPDATE sync_streams SET snapshot_floor = ''`) }},
		{"from an app version without it", func(a *node, backup string) {
			editBackup(a.t, backup, `ALTER TABLE sync_scopes DROP COLUMN rests_acl`, `ALTER TABLE sync_own_snapshots DROP COLUMN rests_acl`,
				`ALTER TABLE sync_streams DROP COLUMN snapshot_floor`, `DROP TABLE sync_scope_marks`, `DROP TABLE sync_pinned_types`, `DROP TABLE sync_start_floors`, `DROP TABLE sync_snapshot_verdicts`,
				`ALTER TABLE sync_scopes DROP COLUMN filled_acl`, `ALTER TABLE sync_scopes DROP COLUMN fill_gap`,
				`DELETE FROM goose_db_version WHERE version_id >= 66`)
		}},
		{"lower in the backup", func(a *node, backup string) {
			editBackup(a.t, backup, `UPDATE sync_streams SET snapshot_floor = '000000000001-0000' WHERE snapshot_floor != ''`)
		}},
		{"lower in the replaced database", func(a *node, _ string) {
			a.exec(`UPDATE sync_streams SET snapshot_floor = '000000000001-0000' WHERE snapshot_floor != ''`)
		}},
		{"missing in the replaced database", func(a *node, _ string) { a.exec(`UPDATE sync_streams SET snapshot_floor = ''`) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, a, _, _, good := corrected(t)
			floor := a.floor()
			backup := a.backupOf()
			tc.prepare(a, backup)
			a.mustRestore(backup)
			if a.floor() != floor || floor != hlcOf(t, good) || a.owed() {
				t.Fatalf("floor %q after the restore, want %q; owed %v", a.floor(), floor, a.owed())
			}
			mustDelete(t, mem, good)
			if n := a.written(3); n != 1 {
				t.Errorf("%d snapshots in 3 syncs, want 1", n)
			}
			a.wantStart(floor, 1, 2, 3)
		})
	}
}

// A value that is no HLC, in a damaged or altered database, is not taken over: the
// device clock could not go on from it, and every sync that is to write a snapshot
// would fail. A valid one of the other database counts. Without one the device owes
// a snapshot again, as it does not know which of its own are complete.
func TestInvalidSnapshotFloorIsNotRestored(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ name, backup, replaced string }{
		{"in the backup", "zzz", "valid"},
		{"in the replaced database", "valid", "zzz"},
		{"in both", "zzz", "0"},
		{"only in the backup", "zzz", ""},
		{"only in the replaced database", "", "zzz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			mem, a, _, _, good := corrected(t)
			floor := a.floor()
			backup := a.backupOf()
			if tc.backup != "valid" {
				editBackup(t, backup, `UPDATE sync_streams SET snapshot_floor = '`+tc.backup+`'`)
			}
			if tc.replaced != "valid" {
				a.exec(`UPDATE sync_streams SET snapshot_floor = ?`, tc.replaced)
			}
			a.mustRestore(backup)
			want := ""
			if tc.backup == "valid" || tc.replaced == "valid" {
				want = floor
			}
			if a.floor() != want || a.owed() != (want == "") {
				t.Errorf("floor %q, owed %v; want floor %q", a.floor(), a.owed(), want)
			}
			mustDelete(t, mem, good)
			if n := a.written(3); n != 1 || a.floor() < floor {
				t.Errorf("%d snapshots in 3 syncs, want 1; floor %q", n, a.floor())
			}
			a.wantStart(floor, 1, 2, 3)
		})
	}
}

// editBackup runs statements on the database file at path as it is, without
// migrating it.
func editBackup(t *testing.T, path string, statements ...string) {
	t.Helper()
	conn, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, q := range statements {
		if _, err := conn.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// The HLC also survives a restore of a database without a club, in the remembered
// marks, and reading back once more raises it.
func TestSnapshotFloorIsRememberedAndRaised(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	blank := a.backupOf()
	a.create()
	a.admit(b, acl.RoleBoard)
	a.member(1, "Anna", "A")
	syncAll(a, b)
	older := a.backupOf()
	a.member(2, "Bert", "B")
	syncAll(a, b)
	a.mustRestore(older)
	a.staleSnapshot()
	a.sync()
	floor := a.floor()
	if floor != hlcOf(t, a.newestOwn()) {
		t.Fatalf("floor %q, newest %s", floor, a.newestOwn())
	}
	withoutFloor, lower := a.backupOf(), a.backupOf()
	editBackup(t, withoutFloor, `UPDATE sync_streams SET snapshot_floor = ''`)

	prev, err := club.ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := db.Open(ctx, blank)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { empty.Close() })
	if reason, err := club.CarryOverSyncState(ctx, empty, prev); err != nil || reason != "" {
		t.Fatalf("restore of the database without a club: %q, %v", reason, err)
	}
	a.conn = empty
	if marks := a.text(`SELECT marks FROM sync_restore_marks WHERE id = 1`); strings.Count(marks, `"snapshot_floor"`) != 1 {
		t.Errorf("remembered marks: %s", marks)
	}
	a.mustRestore(withoutFloor)
	if a.floor() != floor {
		t.Fatalf("floor %q after both restores, want %q", a.floor(), floor)
	}

	// Another change, and back to the state without it.
	a.member(3, "Cleo", "C")
	syncAll(a, b)
	a.mustRestore(lower)
	if rep := a.sync(); rep.ReadBack != 1 || !slices.Equal(rep.Snapshots, []db.Scope{core}) {
		t.Fatalf("read back %d, snapshots %v", rep.ReadBack, rep.Snapshots)
	}
	if got := a.floor(); got <= floor || got != hlcOf(t, a.newestOwn()) {
		t.Errorf("floor %q, want that of %s, above %q", got, a.newestOwn(), floor)
	}
}

// The corrected snapshot was written while the device clock ran ahead. It counts as
// there meanwhile, and another one lies after it, also if the clock was set back.
func TestSnapshotFloorAheadOfTheClock(t *testing.T) {
	t.Parallel()
	mem, a, b, _ := restored(t)
	b.sync()
	// From before the corrected one, so it alone would leave the scope due.
	b.writeSnapshot(core, 0, nil)
	a.setHLC(time.Now().Add(time.Second).UnixMilli(), 0)
	a.staleSnapshot()
	a.setHLC(futureMS(3*time.Hour), 0)
	a.sync()
	good, floor := a.newestOwn(), a.floor()
	if floor != hlcOf(t, good) || floor <= hlcAt(time.Now().Add(2*time.Hour), 0) {
		t.Fatalf("floor %q, newest %s", floor, good)
	}
	for i := range 3 {
		a.member(10+i, "Later", "Change")
		if rep := a.sync(); len(rep.Snapshots) != 0 {
			t.Errorf("another snapshot beside the one ahead: %v", rep.Snapshots)
		}
	}
	mustDelete(t, mem, good)
	a.setHLC(time.Now().UnixMilli(), 0)
	if n := a.written(3); n != 1 || hlcOf(t, a.newestOwn()) < floor {
		t.Errorf("%d snapshots in 3 syncs, want 1; newest %s, floor %s", n, a.newestOwn(), floor)
	}
	a.wantStart(floor, 1, 2, 3, 10, 11, 12)

	// Nor does the next debt lower it.
	a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`, a.dev.ID, core)
	if n := a.written(1); n != 1 || a.floor() <= floor || a.floor() != hlcOf(t, a.newestOwn()) {
		t.Errorf("%d snapshots, floor %s after %s, newest %s", n, a.floor(), floor, a.newestOwn())
	}
}

// Snapshots of other devices count as before, also from before that HLC: an approval
// passes over the own incomplete one and names an older one of b.
func TestSnapshotFloorKeepsOthers(t *testing.T) {
	t.Parallel()
	mem, a, b, _ := restored(t)
	b.sync()
	others := b.writeSnapshot(core, 0, nil).path
	a.setHLC(time.Now().Add(time.Second).UnixMilli(), 0)
	a.staleSnapshot()
	stale := a.newestOwn()
	a.sync()
	good := a.newestOwn()
	if hlcOf(t, others) >= hlcOf(t, stale) || good == stale {
		t.Fatalf("snapshots %s, %s, %s", others, stale, good)
	}
	mustDelete(t, mem, good)
	wantPinned(t, mem, a.mustStart(core), others)
	// For other devices the incomplete one is the newest again, so the next sync
	// writes another one.
	if n := a.written(3); n != 1 {
		t.Errorf("%d snapshots in 3 syncs, want 1", n)
	}
	// Also with the incomplete one gone: b may have started from it.
	mustDelete(t, mem, a.newestOwn())
	mustDelete(t, mem, stale)
	wantPinned(t, mem, a.mustStart(core), others)
	if n := a.written(3); n != 1 {
		t.Errorf("%d snapshots beside the older one of b, want 1", n)
	}
	for i := range 3 {
		a.member(10+i, "Later", "Change")
		if n := a.written(1); n != 0 {
			t.Errorf("%d snapshots after change %d, want 0", n, i)
		}
	}
	// One of b from after the corrected one is enough.
	syncAll(a, b)
	mustDelete(t, mem, a.newestOwn())
	newer := b.writeSnapshotHLC(core, hlcAt(time.Now().Add(time.Minute), 0), nil, b.frontiers(core)).path
	if hlcOf(t, newer) <= a.floor() {
		t.Fatalf("%s lies before %s", newer, a.floor())
	}
	if n := a.written(2); n != 0 {
		t.Errorf("%d snapshots beside the newer one of b, want 0", n)
	}
	a.wantStart(hlcOf(t, newer), 1, 2, 3, 10, 11, 12)
}

// Without a debt the device's older snapshots stay usable when the newest is gone.
func TestOlderOwnSnapshotCountsWithoutFloor(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a := newNode(t, "a", mem)
	a.create()
	a.member(1, "Anna", "A")
	a.sync()
	older := a.writeSnapshot(core, 0, nil).path
	a.member(2, "Bert", "B")
	a.sync()
	newer := a.writeSnapshot(core, 1, nil).path
	mustDelete(t, mem, newer)
	wantPinned(t, mem, a.mustStart(core), older)
	if n := a.written(2); n != 0 || a.floor() != "" {
		t.Errorf("%d snapshots, floor %q", n, a.floor())
	}
}

// The corrected snapshot becomes invalid when the device leaves a branch of the
// access list: it covers a segment that is void now. The sync that rebuilds the
// scope writes another one, without a new debt, and the older incomplete one, which
// is valid on both branches, is not named.
func TestCorrectedSnapshotInvalidAfterBranch(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	d := s.d
	backup := d.backupOf()
	own := d.member(20, "Read", "Back").ID
	syncAll(d, s.a, s.b, s.c)
	d.mustRestore(backup)
	d.staleSnapshot()
	stale := d.newestOwn()
	// Without a new epoch, which alone would make the snapshots invalid.
	v := s.b.oldRaise(s.c, acl.RoleBoard)
	s.follow(s.b, s.c)
	bad := s.c.member(21, "Not", "Allowed").ID
	s.follow(s.c, s.b)
	d.refresh()
	d.sync()
	d.sync()
	good := d.newestOwn()
	if good == stale || !d.has(own) || !d.has(bad) {
		t.Fatalf("newest %s, members %v %v", good, d.has(own), d.has(bad))
	}
	if c := d.validSnapshot(good).hdr.Streams[s.c.dev.ID]; c.Seq == 0 {
		t.Fatal("the corrected snapshot does not cover the segment of c")
	}
	s.choose([]*acl.Version{v}, s.unchanged)

	rep := d.sync()
	if !slices.Contains(rep.Rebuilt, core) || len(rep.Incomplete) != 0 || d.has(bad) || !d.has(own) || d.owed() {
		t.Fatalf("rebuilt %v, incomplete %v, members %v %v, owed %v", rep.Rebuilt, rep.Incomplete, d.has(bad), d.has(own), d.owed())
	}
	if d.issueOf(good) != snapInvalid || d.issueOf(stale) != snapOK {
		t.Fatalf("issues %d and %d", d.issueOf(good), d.issueOf(stale))
	}
	// Before an approval, which would write one itself.
	if !slices.Equal(rep.Snapshots, []db.Scope{core}) || hlcOf(t, d.newestOwn()) <= hlcOf(t, good) {
		t.Errorf("snapshots %v, newest %s", rep.Snapshots, d.newestOwn())
	}
	if e := d.wantStart(hlcOf(t, good), 1, 20); e.has(bad) {
		t.Error("the new device has the member that does not count")
	}
	if d.floor() != hlcOf(t, good) {
		t.Errorf("floor %q, want that of %s", d.floor(), good)
	}
	if n := d.written(3); n != 0 {
		t.Errorf("%d more snapshots, want 0", n)
	}
}

// The lost branch is two versions long and starts a new epoch, and the selected one
// has as many versions. So the corrected snapshot names the number of the head and
// the same positions, but not the head's epoch. It is invalid and does not stand in
// the way of another one, which another admin device then names.
func TestCorrectedSnapshotInvalidUnderTheSameNumber(t *testing.T) {
	t.Parallel()
	s := newBranchClub(t, acl.RoleCoach)
	d := s.d
	backup := d.backupOf()
	own := d.member(20, "Read", "Back").ID
	syncAll(d, s.a, s.b, s.c)
	d.mustRestore(backup)
	d.staleSnapshot()
	stale := d.newestOwn()
	var lost []*acl.Version
	for _, n := range []*node{s.b, s.c} {
		v, err := s.b.club.ChangeRole(ctx, n.dev.ID, acl.RoleBoard)
		if err != nil {
			t.Fatal(err)
		}
		lost = append(lost, v)
	}
	d.sync()
	d.sync()
	good := d.newestOwn()
	h := d.validSnapshot(good).hdr
	s.choose(lost, s.unchanged)
	d.refresh()
	head := d.club.Head()
	if good == stale || !d.has(own) || h.ACLVersion != head.ACL.Version || h.Epoch == head.Epochs[core] {
		t.Fatalf("%s names version %d, epoch %d; head %d, epoch %d", good, h.ACLVersion, h.Epoch, head.ACL.Version, head.Epochs[core])
	}

	rep := d.sync()
	if d.issueOf(good) != snapInvalid || d.issueOf(stale) != snapOK || d.owed() {
		t.Fatalf("issues %d and %d, owed %v", d.issueOf(good), d.issueOf(stale), d.owed())
	}
	next := d.newestOwn()
	if !slices.Equal(rep.Snapshots, []db.Scope{core}) || hlcOf(t, next) <= hlcOf(t, good) {
		t.Errorf("snapshots %v, newest %s", rep.Snapshots, next)
	} else if !sameFrontiers(d.validSnapshot(next).hdr.Streams, h.Streams) {
		t.Error("the new snapshot has other positions")
	}
	if n := d.written(3); n != 0 {
		t.Errorf("%d more snapshots, want 0", n)
	}
	s.a.sync()
	wantPinned(t, s.mem, s.a.mustStart(core), next)
	s.a.wantStart(hlcOf(t, next), 1, 20)
}

// A segment file in the folder that is not the one this device verified makes its
// snapshot invalid, and would make every other one with the same positions invalid
// too. So it writes none until the file is back, also not for an approval.
func TestNoSnapshotOverAReplacedSegment(t *testing.T) {
	t.Parallel()
	mem, a, b, _, good := corrected(t)
	b.member(4, "Dora", "D")
	syncAll(b, a)
	owe := func() {
		a.exec(`UPDATE sync_streams SET snapshot_owed = 1 WHERE device_id = ? AND scope = ?`, a.dev.ID, core)
	}
	owe()
	if n := a.written(1); n != 1 {
		t.Fatalf("%d snapshots, want 1", n)
	}
	newest := a.newestOwn()
	path := layout.SegmentPath(b.dev.ID, core, a.validSnapshot(newest).hdr.Streams[b.dev.ID].Seq)
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(path, append(slices.Clone(raw), ' '))
	a.restart()
	if a.issueOf(newest) != snapInvalid {
		t.Fatal("the snapshot is not invalid")
	}
	if n := a.written(3); n != 0 {
		t.Errorf("%d snapshots in 3 syncs, want 0", n)
	}
	owe()
	before := a.newestOwn()
	for range 2 {
		if _, err := a.startOf(core, a.club.Chain()); !errors.Is(err, ErrSnapshotOwed) {
			t.Errorf("start of an approval: %v", err)
		}
	}
	if a.newestOwn() != before {
		t.Errorf("an approval wrote %s", a.newestOwn())
	}
	mem.Put(path, raw)
	if n := a.written(3); n != 1 {
		t.Errorf("%d snapshots in 3 syncs, want 1", n)
	}
	a.wantStart(hlcOf(t, good), 1, 2, 3, 4)
}

// While the base of the scope is due to be checked, the corrected snapshot is not
// checkable, as it covers a segment that cannot be read. The older incomplete one
// does not cover it and would pass. The device may write no other one now, so an
// approval fails before anything is written. Once the base was rebuilt or passed the
// check, an approval succeeds with all data.
func TestCorrectedSnapshotUncheckedWhileBaseDue(t *testing.T) {
	t.Parallel()
	for _, void := range []bool{true, false} {
		t.Run(fmt.Sprintf("rebuilt %v", void), func(t *testing.T) {
			t.Parallel()
			s := newDueClub(t, void, true)
			s.a.member(20, "Read", "Back")
			s.a.sync()
			if !void {
				// Not void, but found invalid on another branch.
				s.a.exec(`INSERT INTO sync_base_invalid (scope, base_hash, device_id, seq) SELECT scope, hash, ?, 1 FROM sync_scopes WHERE scope = ?`, s.b.dev.ID, core)
			}
			// As writePeriodic wrote both before the base was due.
			own := s.positions()
			delete(own, s.author.dev.ID)
			now := time.Now()
			stale, _ := s.a.sealSnapshot(core, hlcAt(now, 0), func(snap *replica.Snapshot) {
				snap.Rows = slices.DeleteFunc(snap.Rows, func(r replica.Row) bool { return fmt.Sprint(r.Cells["number"].V) != "1" })
			}, own)
			good, _ := s.a.sealSnapshot(core, hlcAt(now, 1), nil, s.positions())
			s.a.exec(`UPDATE sync_streams SET snapshot_floor = ? WHERE device_id = ? AND scope = ?`, hlcAt(now, 1), s.a.dev.ID, core)
			if s.a.issueOf(stale) != snapOK || s.a.issueOf(good) != snapUnchecked {
				t.Fatalf("issues %d and %d", s.a.issueOf(stale), s.a.issueOf(good))
			}

			before := s.a.snapshotsBy(core, s.a.dev.ID)
			version := s.a.club.Head().ACL.Version
			e, err := s.approve(s.a)
			if err == nil {
				e.sync()
				t.Fatalf("approved, and the new device has the change read back: %v", e.hasMember(20))
			}
			if !errors.Is(err, ErrSnapshotUnchecked) {
				t.Error(err)
			}
			if s.a.refresh(); s.a.club.Head().ACL.Version != version || !slices.Equal(s.a.snapshotsBy(core, s.a.dev.ID), before) {
				t.Error("the refused approval wrote something")
			}
			s.wantDue()

			s.putBase()
			s.putSegment()
			if rep := s.a.sync(); len(rep.Incomplete) != 0 || slices.Contains(rep.Rebuilt, core) != void || s.a.basesDue() != 0 {
				t.Fatalf("incomplete %v, rebuilt %v, %d due", rep.Incomplete, rep.Rebuilt, s.a.basesDue())
			}
			if s.a.floor() != hlcAt(now, 1) {
				t.Errorf("floor %q, want %q", s.a.floor(), hlcAt(now, 1))
			}
			if e := s.a.wantStart(hlcAt(now, 1), 1, 20); e.has(s.member) == void {
				t.Errorf("the new device has the member of the segment: %v", e.has(s.member))
			}
			if n := s.a.written(3); n != 0 {
				t.Errorf("%d more snapshots, want 0", n)
			}
		})
	}
}

// A snapshot of its own from before that HLC vouches for nothing either, neither as
// one this device recorded nor as the base of the scope.
func TestSnapshotFloorVouchesForNothing(t *testing.T) {
	t.Parallel()
	_, a, _, stale, good := corrected(t)
	record := func(path string) string {
		raw, err := a.tr.Get(ctx, path)
		if err != nil {
			t.Fatal(err)
		}
		a.exec(`INSERT INTO sync_own_snapshots (path, scope, hash, assumed) VALUES (?, ?, ?, '{}') ON CONFLICT DO UPDATE SET assumed = '{}'`, path, core, wire.Hash(raw))
		a.exec(`UPDATE sync_scopes SET snapshot = ?, hash = ?, accepted = 'own', assumed = '{}' WHERE scope = ?`, path, wire.Hash(raw), core)
		return wire.Hash(raw)
	}
	for path, want := range map[string]bool{stale: false, good: true} {
		hash := record(path)
		if _, _, mine, err := a.eng.wroteSettled(ctx, core, hash); err != nil || mine != want {
			t.Errorf("%s: recorded as an own one %v, %v, want %v", path, mine, err, want)
		}
		// Without the record the state rests on all the base covers.
		b, err := a.eng.ownBase(ctx, core)
		if err != nil || b == nil || (b.assumed[a.dev.ID] == 0) != want {
			t.Errorf("%s: base %+v, %v", path, b, err)
		}
	}
}

// An own snapshot that every device refuses for its content, as an app version
// before the check of waiting changes wrote it, does not stand in the way of a valid
// one with the same positions. Without a valid one, none is written.
func TestInvalidOwnSnapshotDoesNotCountAsTheSame(t *testing.T) {
	t.Parallel()
	c := newWaitingClub(t)
	j := c.j
	j.eng.SnapshotAge = 0
	j.sync()
	waiting := j.text(`SELECT op FROM sync_pending WHERE json_extract(op, '$.pk.member_id') = '` + c.m1 + `'`)
	j.exec(`UPDATE sync_pending SET op = json_set(op, '$.clocks.mandate_reference', json('{"e":0,"h":"","d":""}')) WHERE op = ?`, waiting)
	pos, err := j.eng.ownPositions(ctx, j.club.Head(), bankScope)
	if err != nil {
		t.Fatal(err)
	}
	for d, fr := range pos {
		if fr.Seq == 0 {
			delete(pos, d)
		}
	}
	invalid, _ := j.sealSnapshot(bankScope, hlcAt(time.Now(), 0), nil, pos)
	if j.issueOf(invalid) != snapInvalid {
		t.Fatal("the snapshot is not refused")
	}
	j.eng.SnapshotAge = time.Nanosecond
	none := func(when string) {
		t.Helper()
		for range 2 {
			if j.sync(); len(j.snapshotsBy(bankScope, j.dev.ID)) != 1 {
				t.Fatalf("%s: snapshots %v", when, j.snapshotsBy(bankScope, j.dev.ID))
			}
		}
	}
	none("while the value without a clock waits")
	// A state this device would refuse for another reason is not written again either.
	j.exec(`UPDATE sync_pending SET op = json_set(?, '$.set.unknown_column', 'x') WHERE json_extract(op, '$.pk.member_id') = ?`, waiting, c.m1)
	none("while a change with an unknown column waits")
	// Nor for a debt or an approval, which ask for one whatever the folder holds.
	j.exec(`INSERT INTO sync_streams (device_id, scope, seq, snapshot_owed) VALUES (?, ?, 0, 1) ON CONFLICT DO UPDATE SET snapshot_owed = 1`, j.dev.ID, bankScope)
	none("while that change waits and a snapshot is owed")
	j.exec(`UPDATE sync_streams SET snapshot_owed = 0 WHERE device_id = ? AND scope = ?`, j.dev.ID, bankScope)
	j.exec(`UPDATE sync_pending SET op = ? WHERE json_extract(op, '$.pk.member_id') = ?`, waiting, c.m1)

	c.mem.Put(c.heldPath, c.held)
	for range 3 {
		j.sync()
	}
	got := j.snapshotsBy(bankScope, j.dev.ID)
	if len(got) != 2 || got[0] != invalid {
		t.Fatalf("snapshots %v, want one more than %s", got, invalid)
	}
	c.a.validSnapshot(got[1])
}
