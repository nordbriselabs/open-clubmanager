package engine

import (
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// backupOf returns a copy of n's database.
func (n *node) backupOf() string {
	n.t.Helper()
	path := filepath.Join(n.t.TempDir(), "backup.db")
	n.exec(`VACUUM INTO ?`, path)
	return path
}

func (n *node) mustRestore(backup string) {
	n.t.Helper()
	if reason := n.restoreBackup(backup); reason != "" {
		n.t.Fatalf("%s: restore blocked: %s", n.name, reason)
	}
}

// missing returns the scopes n lacks own segments of.
func (n *node) missing() []db.Scope {
	n.t.Helper()
	out, err := MissingOwnScopes(ctx, n.conn)
	if err != nil {
		n.t.Fatal(err)
	}
	return out
}

func (n *node) hasMember(number int) bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM members WHERE number = ? AND deleted_at IS NULL`, number) == 1
}

// flushOnly writes the outbox into segments without uploading them.
func (n *node) flushOnly() {
	n.t.Helper()
	defer n.eng.withKeys()()
	if err := n.eng.flush(ctx, n.club.Chain(), nil, &Report{}); err != nil {
		n.t.Fatal(err)
	}
}

// restored returns an admin device a and a board device b in one club, after
// a was restored from a backup that lacks two segments a had sent (members 2
// and 3; member 1 is in the backup).
func restored(t *testing.T) (mem *transport.Memory, a, b *node, backup string) {
	mem = transport.NewMemory()
	a, b = newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	a.member(1, "Anna", "A")
	syncAll(a, b)
	backup = a.backupOf()
	a.member(2, "Bert", "B")
	a.sync()
	a.member(3, "Cleo", "C")
	syncAll(a, b)
	a.mustRestore(backup)
	if a.hasMember(2) || a.hasMember(3) {
		t.Fatal("the backup holds the later changes")
	}
	return mem, a, b, backup
}

// The changes a device sent after the backup are back after the restore, with
// their own clocks and in the history (§8.4).
func TestRestoredDeviceReadsItsOwnSegmentsBack(t *testing.T) {
	t.Parallel()
	_, a, b, _ := restored(t)
	_, seq := a.stream(a.dev.ID, core)
	a.sync()
	if !a.hasMember(2) || !a.hasMember(3) {
		t.Fatal("changes sent before the restore are missing on their own device")
	}
	converged(t, nil, a, b)
	if n := a.count(`SELECT COUNT(DISTINCT seq) FROM sync_history WHERE device_id = ? AND scope = ?`, a.dev.ID, core); n != seq {
		t.Errorf("history holds %d own segments, want %d", n, seq)
	}
	if _, got := a.stream(a.dev.ID, core); got != seq {
		t.Errorf("own position %d after reading back, want %d", got, seq)
	}
	if m := a.missing(); len(m) != 0 {
		t.Errorf("still missing: %v", m)
	}
	a.member(4, "Dora", "D")
	syncAll(a, b)
	if st, got := b.stream(a.dev.ID, core); st != StatusOK || got != seq+1 {
		t.Errorf("b sees a's stream as %s at %d, want ok at %d", st, got, seq+1)
	}
	converged(t, nil, a, b)
}

// The same holds when the person switches to an older copy of the database.
func TestSwitchedDeviceReadsItsOwnSegmentsBack(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	older := a.backupOf()
	a.member(2, "Bert", "B")
	syncAll(a, b)

	prev, err := club.ReadPreviousSyncState(ctx, a.conn)
	if err != nil {
		t.Fatal(err)
	}
	a.useCopyOf(older)
	if reason, err := club.CarryOverSwitched(ctx, a.conn, prev); err != nil || reason != "" {
		t.Fatalf("switch: %q, %v", reason, err)
	}
	a.sync()
	if !a.hasMember(2) {
		t.Error("the change sent before the switch is missing")
	}
	converged(t, nil, a, b)
}

// While own segments are missing, an admin device publishes no snapshot of the
// scope and admits no device: both would claim the missing changes. The scope
// is incomplete, also after a restart, and the next sync tries again.
func TestNoSnapshotWhileOwnSegmentsAreMissing(t *testing.T) {
	t.Parallel()
	mem, a, b, _ := restored(t)
	_, seq := a.stream(a.dev.ID, core)
	path := layout.SegmentPath(a.dev.ID, core, uint64(seq-1))
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	snapshots := func() int {
		files, err := mem.List(ctx, "snapshots/"+string(core)+"/")
		if err != nil {
			t.Fatal(err)
		}
		return len(files)
	}
	before := snapshots()

	for name, damage := range map[string]func(){
		"file missing": func() { mem.Delete(ctx, path) },
		"other content": func() {
			mem.Delete(ctx, path)
			if err := mem.Create(ctx, path, append(slices.Clone(raw), 'x')); err != nil {
				t.Fatal(err)
			}
		},
	} {
		damage()
		// Every accepted segment makes a snapshot due.
		a.eng.SnapshotSegments = 1
		rep := a.sync()
		if !slices.Contains(rep.Incomplete, core) {
			t.Errorf("%s: scope not reported incomplete: %v", name, rep.Incomplete)
		}
		if slices.Contains(rep.Snapshots, core) || snapshots() != before {
			t.Errorf("%s: wrote a snapshot that lacks own changes", name)
		}
		if m := a.missing(); !slices.Equal(m, []db.Scope{core}) {
			t.Errorf("%s: missing own scopes %v", name, m)
		}
		defer a.eng.withKeys()()
		if ok, err := a.eng.writeToPin(ctx, a.club.Chain(), core, "", false); err != nil || ok {
			t.Errorf("%s: snapshot to pin: %v, %v", name, ok, err)
		}
		if _, err := a.eng.scopeStart(ctx, a.club.Chain(), core); !errors.Is(err, ErrOwnChangesMissing) || !errors.Is(err, ErrScopeNotStarted) {
			t.Errorf("%s: start for a new device: %v", name, err)
		}
		if !a.hasMember(1) {
			t.Errorf("%s: local data was dropped", name)
		}
		a.eng = New(a.conn, a.club, a.tr) // restart
	}

	// A change made meanwhile is sent under a new seq.
	a.member(5, "Emil", "E")
	syncAll(a, b)
	if _, got := a.stream(a.dev.ID, core); got != seq+1 {
		t.Errorf("own position %d, want %d", got, seq+1)
	}

	mem.Delete(ctx, path)
	if err := mem.Create(ctx, path, raw); err != nil {
		t.Fatal(err)
	}
	a.eng.SnapshotSegments = 1
	rep := a.sync()
	if len(rep.Incomplete) != 0 || len(a.missing()) != 0 {
		t.Errorf("incomplete after the file came back: %v", rep.Incomplete)
	}
	if !slices.Contains(rep.Snapshots, core) {
		t.Error("no snapshot although the scope is complete again")
	}
	if !a.hasMember(2) || !a.hasMember(3) || !a.hasMember(5) {
		t.Error("changes are missing after the file came back")
	}
	converged(t, nil, a, b)

	// A new device that starts from it has everything.
	c := newNode(t, "c", mem)
	a.admit(c, acl.RoleBoard)
	syncAll(a, b, c)
	converged(t, []db.Scope{core}, a, b, c)
}

// A missing key leaves the scope incomplete like a missing file.
func TestReadBackWaitsForAKey(t *testing.T) {
	_, a, b, _ := restored(t)
	a.exec(`CREATE TABLE test_keys AS SELECT * FROM sync_keys`)
	a.exec(`DELETE FROM sync_keys WHERE scope = 'members.core'`)
	// Without a refresh, which would fetch the key from the folder again.
	rep, err := a.eng.Sync(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rep.Incomplete, core) || a.hasMember(2) {
		t.Errorf("incomplete %v without the key", rep.Incomplete)
	}
	a.exec(`INSERT OR IGNORE INTO sync_keys SELECT * FROM test_keys`)
	a.exec(`DROP TABLE test_keys`)
	a.sync()
	converged(t, nil, a, b)
}

// Segments not uploaded before the restore are taken from the uploads carried
// over, also when the folder cannot be read back yet.
func TestReadBackFromCarriedUploads(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	backup := a.backupOf()
	a.member(2, "Bert", "B")
	a.flushOnly()
	a.mustRestore(backup)
	defer a.eng.withKeys()()
	rep := &Report{}
	if err := a.eng.readBack(ctx, a.club.Chain(), rep); err != nil {
		t.Fatal(err)
	}
	if !a.hasMember(2) || rep.ReadBack != 1 || len(a.missing()) != 0 {
		t.Errorf("read back %d, missing %v", rep.ReadBack, a.missing())
	}
	syncAll(a, b)
	converged(t, nil, a, b)
}

// A change the backup still wanted to send, but that was sent later, is
// neither sent nor recorded twice. One that was never sent goes out.
func TestReadBackDropsSentChangesFromTheOutbox(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	syncAll(a, b)
	a.member(2, "Bert", "B")
	backup := a.backupOf()
	syncAll(a, b)
	_, seq := a.stream(a.dev.ID, core)

	a.mustRestore(backup)
	a.member(3, "Cleo", "C")
	syncAll(a, b)
	if _, got := a.stream(a.dev.ID, core); got != seq+1 {
		t.Errorf("own position %d, want %d: only the new change is sent", got, seq+1)
	}
	if n := b.count(`SELECT COUNT(*) FROM sync_history WHERE device_id = ? AND seq = ? AND op LIKE '%Bert%'`, a.dev.ID, seq+1); n != 0 {
		t.Error("the change sent before the restore was sent again")
	}
	if n := a.count(`SELECT COUNT(*) FROM (SELECT 1 FROM sync_history WHERE device_id = ? GROUP BY tbl, pk, hlc HAVING COUNT(*) > 1)`, a.dev.ID); n != 0 {
		t.Errorf("%d changes are in the history twice", n)
	}
	if !b.hasMember(3) {
		t.Error("the new change did not reach b")
	}
	converged(t, nil, a, b)
}

// A second restore of the same backup, also while segments are missing, does
// not lose track of them, and an interruption goes on where it stopped.
func TestReadBackSurvivesInterruptionAndAnotherRestore(t *testing.T) {
	_, a, b, backup := restored(t)
	_, seq := a.stream(a.dev.ID, core)
	// The second segment cannot be applied: a crash after the first one.
	a.exec(`CREATE TRIGGER test_stop BEFORE INSERT ON sync_history WHEN NEW.seq = ` + strconv.Itoa(seq) + ` BEGIN SELECT RAISE(ABORT, 'stop'); END`)
	a.refresh()
	if _, err := a.eng.Sync(ctx); err == nil {
		t.Fatal("sync went through")
	}
	if !a.hasMember(2) || a.hasMember(3) {
		t.Fatal("not stopped between the two segments")
	}
	if m := a.missing(); !slices.Equal(m, []db.Scope{core}) {
		t.Errorf("missing after the interruption: %v", m)
	}
	half := a.backupOf()
	a.mustRestore(backup)
	if m := a.missing(); !slices.Equal(m, []db.Scope{core}) {
		t.Errorf("missing after another restore: %v", m)
	}
	a.mustRestore(half)
	a.exec(`DROP TRIGGER test_stop`)
	a.sync()
	if _, got := a.stream(a.dev.ID, core); got != seq {
		t.Errorf("own position %d, want %d", got, seq)
	}
	converged(t, nil, a, b)
}

// Newer changes by others and by this device since the restore win over the
// ones read back.
func TestReadBackKeepsNewerValues(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create()
	a.admit(b, acl.RoleBoard)
	m1, m2 := a.member(1, "Anna", "A"), a.member(2, "Bert", "B")
	syncAll(a, b)
	backup := a.backupOf()
	rename := func(n *node, id string, number int, name string) {
		t.Helper()
		if _, err := n.store.UpdateMember(ctx, id, store.MemberInput{Number: number, FirstName: name, LastName: "X"}); err != nil {
			t.Fatal(err)
		}
	}
	rename(a, m1.ID, 1, "Old1")
	rename(a, m2.ID, 2, "Old2")
	syncAll(a, b)
	rename(b, m1.ID, 1, "NewB")
	b.sync()
	a.mustRestore(backup)
	rename(a, m2.ID, 2, "NewA")
	syncAll(a, b)
	converged(t, nil, a, b)
	for id, want := range map[string]string{m1.ID: "NewB", m2.ID: "NewA"} {
		if n := a.count(`SELECT COUNT(*) FROM members WHERE id = ? AND first_name = ?`, id, want); n != 1 {
			t.Errorf("member %s is not %s", id, want)
		}
	}
}

// Reading back never brings erased values back: a purge in the segments read
// back is applied and listed, and one the restored database already has
// holds against older values, in the data and in the history.
func TestReadBackKeepsPurges(t *testing.T) {
	openPurgeGate(t)
	for _, purgedAlready := range []bool{false, true} {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create()
		a.admit(b, acl.RoleBoard)
		m := a.member(2, "Bert", "Geheimname")
		syncAll(a, b)
		backup := a.backupOf()
		in := store.MemberInput{Number: 2, FirstName: "Spaeter", LastName: "Geheimname", ExitDate: ptrTo(time.Now().AddDate(0, 0, -2))}
		if _, err := a.store.UpdateMember(ctx, m.ID, in); err != nil {
			t.Fatal(err)
		}
		a.sync()
		if _, err := a.store.EraseMember(ctx, m.ID, store.EraseInput{ConfirmLastName: "Geheimname", Today: time.Now()},
			func(db.Scope) bool { return true }, replica.PurgeOwn); err != nil {
			t.Fatal(err)
		}
		syncAll(a, b)
		var raw string
		if err := a.conn.QueryRow(`SELECT op FROM sync_history WHERE tbl = 'members' AND json_extract(op, '$.purge') IS NOT NULL`).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		purge, err := decodeOp(raw)
		if err != nil {
			t.Fatal(err)
		}
		a.mustRestore(backup)
		if purgedAlready {
			// A restore applies the purges of the replaced database as well.
			if err := a.eng.inTx(ctx, func(tx *sql.Tx) error { return replica.PurgeOwn(ctx, tx, purge, 1, a.dev.ID) }); err != nil {
				t.Fatal(err)
			}
		}
		a.sync()
		for _, q := range []string{
			`SELECT COUNT(*) FROM members WHERE last_name LIKE '%Geheimname%' OR first_name = 'Spaeter'`,
			`SELECT COUNT(*) FROM sync_history WHERE op LIKE '%Geheimname%' OR op LIKE '%Spaeter%'`,
			`SELECT COUNT(*) FROM sync_pending`,
			`SELECT COUNT(*) FROM sync_outbox`,
		} {
			if n := a.count(q); n != 0 {
				t.Errorf("purged already %v: erased value is back: %s", purgedAlready, q)
			}
		}
		if n := a.count(`SELECT COUNT(*) FROM sync_purge_list WHERE tbl = 'members'`); n != 1 {
			t.Errorf("purged already %v: %d entries in the purge list, want 1", purgedAlready, n)
		}
		converged(t, nil, a, b)
	}
}

// After the device left a branch of the ACL its own segments are read back once
// its streams are settled (ADR 0010, section 2). Until then no snapshot claims
// them either.
func TestReadBackAfterBranchLeft(t *testing.T) {
	_, a, b, _ := restored(t)
	a.exec(`INSERT INTO sync_acl_branches (hash, version, body, sig, left_at, recheck) VALUES ('sha256:lost', 99, x'00', x'00', '2026-01-01T00:00:00Z', 'done')`)
	defer a.eng.withKeys()()
	rep := &Report{}
	if err := a.eng.readBack(ctx, a.club.Chain(), rep); err != nil {
		t.Fatal(err)
	}
	if rep.ReadBack != 0 || a.hasMember(2) || !slices.Contains(rep.Incomplete, core) {
		t.Errorf("read back %d, incomplete %v", rep.ReadBack, rep.Incomplete)
	}
	if key, err := a.eng.snapshotKey(ctx, a.club.Chain(), core, false); err != nil || key != nil {
		t.Errorf("may write a snapshot: %v", err)
	}
	if rep := a.sync(); rep.ReadBack != 2 || len(rep.Incomplete) != 0 || len(a.missing()) != 0 {
		t.Errorf("read back %d, incomplete %v, missing %v", rep.ReadBack, rep.Incomplete, a.missing())
	}
	converged(t, nil, a, b)
}
