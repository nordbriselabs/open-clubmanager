package replica

import (
	"database/sql"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// Clocks of the rebuild tests: the mark this device holds, its last
// verified state, and snapshot marks newer and older than that state.
const (
	rbHeld     = "0000019a1b2c-0002"
	rbOlder    = "0000019a1b2c-0004"
	rbVerified = "0000019a1b2c-0005"
	rbNewer    = "0000019a1b2c-0006"
)

// rebuildFixture holds members m1 to m3 with a value that must never reach
// the copy, the ["*"] purge of m1 by devB (the mark this device holds) and,
// when verified, an op of the scope in sync_history at rbVerified (the last
// verified state).
func rebuildFixture(t *testing.T, verified bool) *sql.DB {
	t.Helper()
	conn := open(t)
	var chs []Change
	for i, id := range []string{"m1", "m2", "m3"} {
		chs = append(chs, member(id, "0000019a1b2c-0001", devA, 1, map[string]any{"id": id, "number": int64(i + 1),
			"first_name": "Geheim", "last_name": "Wert", "created_at": "2026-01-01T00:00:00.000Z"}))
	}
	chs = append(chs, purgeChange("m1", rbHeld, devB, tombstone))
	apply(t, conn, chs...)
	if verified {
		if _, err := conn.Exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op)
			VALUES ('members.core', ?, 1, 'members', '{"id":"other"}', 1, ?, '{}')`, devA, rbVerified); err != nil {
			t.Fatal(err)
		}
	}
	return conn
}

// markRow is a members row of a snapshot with a ["*"] purge mark of clock
// hlcStr by devB.
func markRow(id, hlcStr string) Row {
	return Row{T: "members", PK: map[string]any{"id": id}, Purge: []string{PurgeAll},
		Cells: map[string]Cell{"id": {V: id}, "deleted_at": {V: tombstone, Clock: Clock{Epoch: 1, HLC: hlcStr, Device: devB}}}}
}

// rebuildSnapshot holds the mark this device holds (m1) and marks on m2
// (newer than the last verified state) and m3 (older).
func rebuildSnapshot() *Snapshot {
	return &Snapshot{Rows: []Row{markRow("m1", rbHeld), markRow("m2", rbNewer), markRow("m3", rbOlder)}}
}

// inTx runs fn in a transaction and commits it.
func inTx(t *testing.T, conn *sql.DB, fn func(tx *sql.Tx) error) error {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// rebuildWith saves the copy (unless prepare replaces it), drops every local
// mark as a rebuild does, and compares s against the copy. It returns the
// purge list by member id.
func rebuildWith(t *testing.T, conn *sql.DB, s *Snapshot, prepare func(tx *sql.Tx)) map[string]PurgeEntry {
	t.Helper()
	err := inTx(t, conn, func(tx *sql.Tx) error {
		if err := SaveRebuildCopy(ctx, tx, db.ScopeMembersCore); err != nil {
			return err
		}
		if prepare != nil {
			prepare(tx)
		}
		// The rebuild replaces the local marks; the snapshot may even carry
		// the same marks, so comparing with this state would warn about none.
		if _, err := tx.ExecContext(ctx, `UPDATE sync_field_clock SET purged = 0`); err != nil {
			return err
		}
		return CompareRebuildMarks(ctx, tx, db.ScopeMembersCore, devA, s)
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := ReadPurgeList(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]PurgeEntry{}
	for _, e := range list {
		if len(e.Members) == 1 {
			out[e.Members[0].ID] = e
		}
	}
	return out
}

func checkRebuildEntry(t *testing.T, got map[string]PurgeEntry, id string, notReceived bool, order string) {
	t.Helper()
	e, ok := got[id]
	if !ok {
		t.Errorf("%s: not listed", id)
		return
	}
	if e.Source != PurgeSourceSnapshot || e.Author != devA || e.PurgeDevice != devB || e.Scope != db.ScopeMembersCore {
		t.Errorf("%s: %+v", id, e)
	}
	if e.NotReceived != notReceived || e.ClockVsVerified != order || e.Suspicious != notReceived {
		t.Errorf("%s: not received %v, clock %q, suspicious %v; want %v, %q", id, e.NotReceived, e.ClockVsVerified, e.Suspicious, notReceived, order)
	}
}

func copyRows(t *testing.T, conn *sql.DB) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_rebuild_marks`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// The copy holds this device's ["*"] marks of the scope and its last
// verified state: tables, keys and clocks only, never a value.
func TestSaveRebuildCopy(t *testing.T) {
	conn := rebuildFixture(t, true)
	if err := inTx(t, conn, func(tx *sql.Tx) error { return SaveRebuildCopy(ctx, tx, db.ScopeMembersCore) }); err != nil {
		t.Fatal(err)
	}
	var epoch int
	var verified, marks string
	if err := conn.QueryRow(`SELECT verified_epoch, verified_hlc, marks FROM sync_rebuild_marks WHERE scope = ?`, db.ScopeMembersCore).
		Scan(&epoch, &verified, &marks); err != nil {
		t.Fatal(err)
	}
	pk := op.EncodePK(map[string]any{"id": "m1"})
	if epoch != 1 || verified != rbVerified || !strings.Contains(marks, rbHeld) || !strings.Contains(marks, devB) ||
		strings.Count(marks, `"t":"members"`) != 1 || !strings.Contains(marks, strings.ReplaceAll(pk, `"`, `\"`)) {
		t.Errorf("copy: epoch %d, verified %s, marks %s", epoch, verified, marks)
	}
	for _, v := range []string{"Geheim", "Wert", tombstone} {
		if strings.Contains(marks, v) {
			t.Errorf("copy holds the value %q: %s", v, marks)
		}
	}
	// A copy that is already there (its rebuild has not compared yet) is
	// kept: it was written before anything was reset.
	apply(t, conn, purgeChange("m2", rbNewer, devB, tombstone))
	if err := inTx(t, conn, func(tx *sql.Tx) error { return SaveRebuildCopy(ctx, tx, db.ScopeMembersCore) }); err != nil {
		t.Fatal(err)
	}
	var again string
	if err := conn.QueryRow(`SELECT marks FROM sync_rebuild_marks`).Scan(&again); err != nil || again != marks {
		t.Errorf("copy replaced: %s, %v", again, err)
	}
}

// After the rebuild the snapshot's marks are compared with the copy, not
// with the rebuilt state: a mark this device held does not warn, every other
// one does, whatever its clock, with whether that clock is newer or older
// than the last verified state. The copy is removed afterwards.
func TestCompareRebuildMarks(t *testing.T) {
	conn := rebuildFixture(t, true)
	got := rebuildWith(t, conn, rebuildSnapshot(), nil)
	if len(got) != 3 {
		t.Fatalf("entries: %+v", got)
	}
	checkRebuildEntry(t, got, "m1", false, "")
	checkRebuildEntry(t, got, "m2", true, ClockNewer)
	checkRebuildEntry(t, got, "m3", true, ClockOlder)
	if n := copyRows(t, conn); n != 0 {
		t.Errorf("%d copies left after the comparison", n)
	}
}

// A mark on a row this device held a mark of, but with another clock (a
// later purge it did not receive), is not the held mark.
func TestCompareRebuildMarksOtherClock(t *testing.T) {
	conn := rebuildFixture(t, true)
	got := rebuildWith(t, conn, &Snapshot{Rows: []Row{markRow("m1", rbNewer)}}, nil)
	checkRebuildEntry(t, got, "m1", true, ClockNewer)
}

// Without a last verified state (no op of the scope was applied) the marks
// this device held still do not warn; the others warn with an unknown
// comparison.
func TestCompareRebuildMarksWithoutVerifiedState(t *testing.T) {
	conn := rebuildFixture(t, false)
	got := rebuildWith(t, conn, rebuildSnapshot(), nil)
	checkRebuildEntry(t, got, "m1", false, "")
	checkRebuildEntry(t, got, "m2", true, ClockUnknown)
	checkRebuildEntry(t, got, "m3", true, ClockUnknown)
}

// Fail closed: if the copy is missing or unreadable, every mark of the
// snapshot counts as not received and warns, also the one this device held.
func TestCompareRebuildMarksFailClosed(t *testing.T) {
	for name, damage := range map[string]string{
		"missing":      `DELETE FROM sync_rebuild_marks`,
		"marks broken": `UPDATE sync_rebuild_marks SET marks = '[{"t":'`,
		"marks null":   `UPDATE sync_rebuild_marks SET marks = 'null'`,
		"bad mark":     `UPDATE sync_rebuild_marks SET marks = '[{"t":"members","pk":"x","e":1,"h":"later","d":"d"}]'`,
		"bad verified": `UPDATE sync_rebuild_marks SET verified_hlc = 'yesterday'`,
		"half state":   `UPDATE sync_rebuild_marks SET verified_epoch = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			conn := rebuildFixture(t, true)
			got := rebuildWith(t, conn, rebuildSnapshot(), func(tx *sql.Tx) {
				if res, err := tx.ExecContext(ctx, damage); err != nil {
					t.Fatal(err)
				} else if n, _ := res.RowsAffected(); n != 1 {
					t.Fatalf("%d copies damaged", n)
				}
			})
			for _, id := range []string{"m1", "m2", "m3"} {
				checkRebuildEntry(t, got, id, true, ClockUnknown)
			}
			if n := copyRows(t, conn); n != 0 {
				t.Errorf("%d copies left", n)
			}
		})
	}
}

// A purge in the snapshot's pending part is compared like a mark, and
// always warns, as on joining (an honest snapshot carries an applied purge
// as the mark of its row).
func TestCompareRebuildPendingPurge(t *testing.T) {
	conn := rebuildFixture(t, true)
	held := purgeChange("m1", rbHeld, devB, tombstone)
	newer := purgeChange("m2", rbNewer, devB, tombstone)
	got := rebuildWith(t, conn, &Snapshot{Pending: []Change{held, newer}}, nil)
	for _, w := range []struct {
		id          string
		notReceived bool
		order       string
	}{{"m1", false, ""}, {"m2", true, ClockNewer}} {
		e := got[w.id]
		if e.NotReceived != w.notReceived || e.ClockVsVerified != w.order || !e.Suspicious {
			t.Errorf("%s: %+v", w.id, e)
		}
	}
}

// An entry listed before (the same snapshot taken over on joining) gets the
// warning of the rebuild; a held mark never takes a warning away.
func TestCompareRebuildMarksRaisesExistingEntry(t *testing.T) {
	conn := rebuildFixture(t, true)
	err := inTx(t, conn, func(tx *sql.Tx) error {
		return RecordSnapshotMarks(ctx, tx, db.ScopeMembersCore, devA, &Snapshot{Rows: []Row{markRow("m2", rbNewer)}})
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.Exec(`UPDATE sync_purge_list SET suspicious = 0`)
	// m1's entry warned before; holding its mark now does not clear it.
	err = inTx(t, conn, func(tx *sql.Tx) error {
		return RecordSnapshotMarks(ctx, tx, db.ScopeMembersCore, devA, &Snapshot{Rows: []Row{markRow("m1", rbHeld)}})
	})
	if err != nil {
		t.Fatal(err)
	}
	conn.Exec(`UPDATE sync_purge_list SET suspicious = 1 WHERE pk LIKE '%m1%'`)
	got := rebuildWith(t, conn, rebuildSnapshot(), nil)
	if len(got) != 3 {
		t.Fatalf("entries: %+v", got)
	}
	checkRebuildEntry(t, got, "m2", true, ClockNewer)
	if e := got["m1"]; !e.Suspicious || e.NotReceived || e.ClockVsVerified != "" {
		t.Errorf("m1: %+v", e)
	}
}
