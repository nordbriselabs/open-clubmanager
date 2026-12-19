package replica

import (
	"database/sql"
	"encoding/json"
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
	rbFuture   = "0000019a1b2d-0000"
	// rbSelf is the device the rebuild runs on.
	rbSelf = "ssssssssssssssssssssssssss"
	devC   = "cccccccccccccccccccccccccc"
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
		if err := SaveRebuildCopy(ctx, tx, db.ScopeMembersCore, rbSelf, nil); err != nil {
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
	if err := inTx(t, conn, func(tx *sql.Tx) error { return SaveRebuildCopy(ctx, tx, db.ScopeMembersCore, rbSelf, nil) }); err != nil {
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
	if err := inTx(t, conn, func(tx *sql.Tx) error { return SaveRebuildCopy(ctx, tx, db.ScopeMembersCore, rbSelf, nil) }); err != nil {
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

// Without a last verified state (no op of another device of the scope was
// applied) every mark warns (fail closed): the marks this device held count
// as received but cannot be placed against a verified state, the others
// count as not received; all with an unknown comparison.
func TestCompareRebuildMarksWithoutVerifiedState(t *testing.T) {
	conn := rebuildFixture(t, false)
	got := rebuildWith(t, conn, rebuildSnapshot(), nil)
	if e := got["m1"]; e.NotReceived || e.ClockVsVerified != ClockUnknown || !e.Suspicious {
		t.Errorf("m1: %+v", e)
	}
	checkRebuildEntry(t, got, "m2", true, ClockUnknown)
	checkRebuildEntry(t, got, "m3", true, ClockUnknown)
}

// The last verified state counts only ops of other devices' segments this
// device verified: not its own ops, and not the ops of a revoked device
// beyond its cutoff, which a compromised device may have given a clock in
// the future to make every mark it did not send look older.
func TestSaveRebuildCopyVerifiedState(t *testing.T) {
	history := []struct {
		dev string
		seq int
		hlc string
	}{
		{devA, 1, rbVerified},          // 0: active device
		{rbSelf, 1, rbFuture},          // 1: own op
		{devB, 1, rbOlder},             // 2: revoked device, up to its cutoff
		{devB, 2, rbFuture},            // 3: revoked device, beyond its cutoff
		{devC, 1, "0000019a1b2c-0003"}, // 4: revoked device without cutoff
	}
	revoked := map[string]uint64{devB: 1, devC: 0}
	for _, tc := range []struct {
		name string
		rows []int
		self string
		upTo map[string]uint64
		want string
	}{
		{"cutoff", []int{0, 1, 2, 3, 4}, rbSelf, revoked, rbVerified},
		{"only up to the cutoff", []int{1, 2, 3, 4}, rbSelf, revoked, rbOlder},
		{"only own and beyond cutoffs", []int{1, 3, 4}, rbSelf, revoked, ""},
		{"nothing excluded", []int{0, 1, 2, 3, 4}, "nobody", nil, rbFuture},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := open(t)
			for _, i := range tc.rows {
				h := history[i]
				if _, err := conn.Exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op)
					VALUES ('members.core', ?, ?, 'members', '{"id":"x"}', 1, ?, '{}')`, h.dev, h.seq, h.hlc); err != nil {
					t.Fatal(err)
				}
			}
			if err := inTx(t, conn, func(tx *sql.Tx) error {
				return SaveRebuildCopy(ctx, tx, db.ScopeMembersCore, tc.self, tc.upTo)
			}); err != nil {
				t.Fatal(err)
			}
			var got sql.NullString
			if err := conn.QueryRow(`SELECT verified_hlc FROM sync_rebuild_marks`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got.String != tc.want {
				t.Errorf("verified %q, want %q", got.String, tc.want)
			}
		})
	}
}

// An unknown row or member warns on a rebuild as on joining (ADR 0004
// section 2.1, first point), also for a mark this device held: here bank
// details whose member is missing from members.core, once waiting outside
// its table (ghost1) and once in it (ghost2).
func TestCompareRebuildMarksUnknownMember(t *testing.T) {
	conn := rebuildFixture(t, true)
	conn.SetMaxOpenConns(1)
	if _, err := conn.Exec(`PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO member_bank_details (member_id, deleted_at) VALUES ('ghost2', ?)`, tombstone); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO sync_history (scope, device_id, seq, tbl, pk, clock_epoch, hlc, op)
		VALUES ('members.bank', ?, 1, 'member_bank_details', '{"member_id":"other"}', 1, ?, '{}')`, devA, rbVerified); err != nil {
		t.Fatal(err)
	}
	bank := func(id string) Row {
		return Row{T: "member_bank_details", PK: map[string]any{"member_id": id}, Purge: []string{PurgeAll},
			Cells: map[string]Cell{"member_id": {V: id}, "deleted_at": {V: tombstone, Clock: Clock{Epoch: 1, HLC: rbHeld, Device: devB}}}}
	}
	var marks []rebuildMark
	for _, id := range []string{"ghost1", "ghost2"} {
		marks = append(marks, rebuildMark{T: "member_bank_details", PK: op.EncodePK(map[string]any{"member_id": id}),
			Clock: Clock{Epoch: 1, HLC: rbHeld, Device: devB}})
	}
	data, err := json.Marshal(marks)
	if err != nil {
		t.Fatal(err)
	}
	err = inTx(t, conn, func(tx *sql.Tx) error {
		if err := SaveRebuildCopy(ctx, tx, db.ScopeMembersBank, rbSelf, nil); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_rebuild_marks SET marks = ?`, string(data)); err != nil {
			return err
		}
		return CompareRebuildMarks(ctx, tx, db.ScopeMembersBank, devA, &Snapshot{Rows: []Row{bank("ghost1"), bank("ghost2")}})
	})
	if err != nil {
		t.Fatal(err)
	}
	list, err := ReadPurgeList(ctx, conn)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("entries: %+v", list)
	}
	for _, e := range list {
		if e.NotReceived || e.ClockVsVerified != "" || !e.Suspicious || len(e.Members) != 1 || e.Members[0].Known {
			t.Errorf("%s: %+v", e.PK, e)
		}
		if wantKnown := strings.Contains(e.PK, "ghost2"); e.RowKnown != wantKnown {
			t.Errorf("%s: row known %v", e.PK, e.RowKnown)
		}
	}
}

// When a rebuild raises an entry to not received, the entry takes the purge
// device of the mark not received: a mark with the same HLC by another
// device hits the same entry.
func TestCompareRebuildMarksTakesDeviceNotReceived(t *testing.T) {
	conn := rebuildFixture(t, true)
	err := inTx(t, conn, func(tx *sql.Tx) error {
		return RecordSnapshotMarks(ctx, tx, db.ScopeMembersCore, devA, &Snapshot{Rows: []Row{markRow("m2", rbNewer)}})
	})
	if err != nil {
		t.Fatal(err)
	}
	other := markRow("m2", rbNewer)
	c := other.Cells["deleted_at"]
	c.Clock.Device = devC
	other.Cells["deleted_at"] = c
	got := rebuildWith(t, conn, &Snapshot{Rows: []Row{other}}, nil)
	if e := got["m2"]; e.PurgeDevice != devC || !e.NotReceived || e.ClockVsVerified != ClockNewer || !e.Suspicious {
		t.Errorf("m2: %+v", e)
	}
	// A held mark never replaces the device of a warning.
	got = rebuildWith(t, conn, &Snapshot{Rows: []Row{markRow("m1", rbHeld), markRow("m2", rbNewer)}}, nil)
	if e := got["m2"]; e.PurgeDevice != devC {
		t.Errorf("m2 after a second rebuild: %+v", e)
	}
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
