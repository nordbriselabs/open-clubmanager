package engine

import (
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// staleSnapshot writes and uploads a snapshot of the member data from n's state
// as it is, without asking whether own segments are missing: what app versions
// before the read-back of §8.4 did after a restore.
func (n *node) staleSnapshot() {
	n.t.Helper()
	defer n.eng.withKeys()()
	chain := n.club.Chain()
	key, err := n.eng.key(ctx, core, chain[len(chain)-1].Epochs[core])
	if err != nil {
		n.t.Fatal(err)
	}
	if wrote, err := n.eng.writePeriodic(ctx, chain, core, key, nil, true); err != nil || !wrote {
		n.t.Fatalf("stale snapshot: %v, %v", wrote, err)
	}
	if _, err := replica.Upload(ctx, n.conn, n.tr); err != nil {
		n.t.Fatal(err)
	}
}

func snapshotCount(t *testing.T, mem *transport.Memory) int {
	t.Helper()
	files, err := mem.List(ctx, "snapshots/"+string(core)+"/")
	if err != nil {
		t.Fatal(err)
	}
	return len(files)
}

// owed reports whether n still owes a snapshot of the member data.
func (n *node) owed() bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM sync_streams WHERE device_id = ? AND scope = ? AND snapshot_owed = 1`, n.dev.ID, core) == 1
}

// join admits m with a checkpoint n's engine writes, as the app does: it names
// the newest valid snapshot of each scope.
func (n *node) join(m *node, role string) {
	n.t.Helper()
	safety := n.request(m, role)
	n.sync()
	if _, err := n.eng.Approve(ctx, m.dev.ID, safety); err != nil {
		n.t.Fatal(err)
	}
	n.finish(m)
}

// An older app version wrote a snapshot after a restore that claims own
// segments whose changes it lacked. After reading them back the device writes
// exactly one more, although positions and ACL version are the same, and a new
// device starts with all the data.
func TestReadBackReplacesAnIncompleteSnapshot(t *testing.T) {
	mem, a, b, _ := restored(t)
	a.staleSnapshot()
	before := snapshotCount(t, mem)

	rep := a.sync()
	if rep.ReadBack != 2 || len(a.missing()) != 0 {
		t.Fatalf("read back %d, missing %v", rep.ReadBack, a.missing())
	}
	if !slices.Contains(rep.Snapshots, core) || snapshotCount(t, mem) != before+1 {
		t.Errorf("no snapshot replaces the incomplete one: %v", rep.Snapshots)
	}
	// Not another one on every sync, also after a restart.
	a.eng = New(a.conn, a.club, a.tr)
	for range 2 {
		if rep := a.sync(); len(rep.Snapshots) != 0 {
			t.Errorf("wrote the same snapshot again: %v", rep.Snapshots)
		}
	}
	if n := snapshotCount(t, mem); n != before+1 {
		t.Errorf("%d snapshots, want %d", n, before+1)
	}

	syncAll(a, b)
	c := newNode(t, "c", mem)
	a.join(c, acl.RoleBoard)
	syncAll(a, b, c)
	if !c.hasMember(2) || !c.hasMember(3) {
		t.Error("the new device lacks the changes the incomplete snapshot lacked")
	}
	converged(t, []db.Scope{core}, a, b, c)
}

// That a snapshot is owed is stored with the changes read back: it holds when
// the sync stops there, after a restart, and after a restore of a database that
// has the changes and knows nothing of the incomplete snapshot.
func TestOwedSnapshotSurvivesRestartAndRestore(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.member(1, "Anna", "A")
	syncAll(a, b)
	older := a.backupOf()
	a.member(2, "Bert", "B")
	syncAll(a, b)
	complete := a.backupOf()

	a.mustRestore(older)
	a.staleSnapshot()
	before := snapshotCount(t, mem)
	if a.owed() {
		t.Fatal("owed before anything was read back")
	}
	func() {
		defer a.eng.withKeys()()
		rep := &Report{}
		if err := a.eng.readBack(ctx, a.club.Chain(), rep); err != nil || rep.ReadBack != 1 {
			t.Fatalf("read back %d: %v", rep.ReadBack, err)
		}
	}()
	if !a.owed() {
		t.Fatal("no snapshot owed after reading back")
	}

	a.mustRestore(complete)
	if len(a.missing()) != 0 || !a.hasMember(2) {
		t.Fatal("the second backup lacks the change")
	}
	if !a.owed() {
		t.Fatal("the restore forgot that a snapshot is owed")
	}
	if rep := a.sync(); !slices.Contains(rep.Snapshots, core) || snapshotCount(t, mem) != before+1 {
		t.Errorf("no snapshot replaces the incomplete one: %v", rep.Snapshots)
	}
	if rep := a.sync(); len(rep.Snapshots) != 0 || a.owed() {
		t.Errorf("wrote the same snapshot again: %v", rep.Snapshots)
	}
	converged(t, nil, a, b)
}

// While the device cannot write the snapshot it owes, it stays owed, and
// nothing is written meanwhile.
func TestOwedSnapshotWaitsUntilItCanBeWritten(t *testing.T) {
	mem, a, b, _ := restored(t)
	a.staleSnapshot()
	before := snapshotCount(t, mem)
	// A stream that is not ok keeps a device from writing snapshots.
	a.exec(`INSERT OR IGNORE INTO sync_streams (device_id, scope, seq, status) VALUES (?, ?, 0, ?)`, b.dev.ID, core, StatusOK)
	a.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, StatusWaiting, b.dev.ID, core)
	func() {
		defer a.eng.withKeys()()
		chain := a.club.Chain()
		rep := &Report{}
		if err := a.eng.readBack(ctx, chain, rep); err != nil || rep.ReadBack != 2 {
			t.Fatalf("read back %d: %v", rep.ReadBack, err)
		}
		if err := a.eng.periodicSnapshots(ctx, chain, rep); err != nil {
			t.Fatal(err)
		}
		if len(rep.Snapshots) != 0 {
			t.Errorf("wrote a snapshot beside a waiting stream: %v", rep.Snapshots)
		}
	}()
	if !a.owed() || snapshotCount(t, mem) != before {
		t.Fatal("the owed snapshot was given up or written")
	}
	// No new device starts from the incomplete one meanwhile.
	if sc, err := a.startOf(core, a.club.Chain()); !errors.Is(err, ErrSnapshotOwed) || !errors.Is(err, ErrScopeNotStarted) {
		t.Errorf("start for a new device: %+v, %v", sc, err)
	}
	a.exec(`UPDATE sync_streams SET status = ? WHERE device_id = ? AND scope = ?`, StatusOK, b.dev.ID, core)
	if rep := a.sync(); !slices.Contains(rep.Snapshots, core) || a.owed() {
		t.Errorf("no snapshot once it can be written: %v", rep.Snapshots)
	}
}

// The snapshot is queued and the debt cleared in one transaction: if that
// fails, neither happens, and the next sync writes it.
func TestOwedSnapshotIsClearedWithTheSnapshot(t *testing.T) {
	mem, a, _, _ := restored(t)
	a.staleSnapshot()
	before := snapshotCount(t, mem)
	a.exec(`CREATE TRIGGER test_stop BEFORE UPDATE OF snapshot_owed ON sync_streams WHEN NEW.snapshot_owed = 0 BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	a.refresh()
	if _, err := a.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	if !a.owed() || a.count(`SELECT COUNT(*) FROM sync_uploads`) != 0 || snapshotCount(t, mem) != before {
		t.Fatal("a snapshot was queued without clearing the debt, or the debt was dropped")
	}
	if !a.hasMember(2) || !a.hasMember(3) {
		t.Error("the changes read back were dropped")
	}
	a.exec(`DROP TRIGGER test_stop`)
	if rep := a.sync(); !slices.Contains(rep.Snapshots, core) || a.owed() || snapshotCount(t, mem) != before+1 {
		t.Errorf("no snapshot after the failure: %v", rep.Snapshots)
	}
}

// An approval before the next sync wrote the owed snapshot writes it first and
// names it, not the incomplete one.
func TestApprovalWritesTheOwedSnapshotFirst(t *testing.T) {
	mem, a, _, _ := restored(t)
	a.staleSnapshot()
	stale := a.snapshotsBy(core, a.dev.ID)
	func() {
		defer a.eng.withKeys()()
		if err := a.eng.readBack(ctx, a.club.Chain(), &Report{}); err != nil {
			t.Fatal(err)
		}
	}()
	sc, err := a.startOf(core, a.club.Chain())
	if err != nil || sc.Snapshot == nil {
		t.Fatalf("start for a new device: %+v, %v", sc, err)
	}
	if slices.Contains(stale, sc.Snapshot.Path) || a.owed() {
		t.Errorf("the approval names %s, written before the changes were read back", sc.Snapshot.Path)
	}
	if n := snapshotCount(t, mem); n != len(stale)+1 {
		t.Errorf("%d snapshots, want %d", n, len(stale)+1)
	}
}

// If an own segment cannot be read back, a change of it that the backup still
// holds in its outbox is sent again under a new seq. The data stays right; the
// change is in the history twice (§8.4).
func TestMissingOwnFileSendsOutboxChangeAgain(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(2, "Bert", "B")
	backup := a.backupOf()
	syncAll(a, b)
	_, seq := a.stream(a.dev.ID, core)
	path := layout.SegmentPath(a.dev.ID, core, uint64(seq))
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	mem.Delete(ctx, path)

	a.mustRestore(backup)
	rep := a.sync()
	if !slices.Contains(rep.Incomplete, core) || !slices.Equal(a.missing(), []db.Scope{core}) {
		t.Errorf("scope not incomplete without the file: %v", rep.Incomplete)
	}
	if _, got := a.stream(a.dev.ID, core); got != seq+1 {
		t.Fatalf("own position %d, want %d: the change in the outbox is sent", got, seq+1)
	}
	b.sync()
	if st, got := b.stream(a.dev.ID, core); st != StatusOK || got != seq+1 {
		t.Errorf("b sees a's stream as %s at %d, want ok at %d", st, got, seq+1)
	}

	if err := mem.Create(ctx, path, raw); err != nil {
		t.Fatal(err)
	}
	rep = a.sync()
	if len(rep.Incomplete) != 0 || len(a.missing()) != 0 {
		t.Errorf("incomplete after the file came back: %v", rep.Incomplete)
	}
	if _, got := a.stream(a.dev.ID, core); got != seq+1 {
		t.Errorf("own position %d, want %d", got, seq+1)
	}
	for _, n := range []*node{a, b} {
		if got := n.count(`SELECT COUNT(DISTINCT seq) FROM sync_history WHERE device_id = ? AND scope = ? AND op LIKE '%Bert%'`, a.dev.ID, core); got != 2 {
			t.Errorf("%s: the change is in %d segments of the history, want 2", n.name, got)
		}
		if got := n.count(`SELECT COUNT(*) FROM members WHERE first_name = 'Bert'`); got != 1 {
			t.Errorf("%s: %d members Bert, want 1", n.name, got)
		}
	}
	converged(t, nil, a, b)
}
