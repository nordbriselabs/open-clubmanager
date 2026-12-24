package replica

import (
	"database/sql"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

// honorFixture holds a member and an honor of it (member_id is a normal
// column of member_honors, not part of its key) and returns the purge of
// the honor, keyed by id only.
func honorFixture(t *testing.T, conn *sql.DB) Change {
	t.Helper()
	apply(t, conn,
		member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1), "first_name": "A", "last_name": "B",
			"exit_date": "2020-01-01"}),
		Change{T: "member_honors", PK: map[string]any{"id": "h"}, Set: map[string]any{"id": "h", "member_id": "m", "kind": "custom",
			"title": "T", "honor_date": "2025-01-01"}, Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0001", Device: devA}},
	)
	return Change{T: "member_honors", PK: map[string]any{"id": "h"}, Set: map[string]any{"deleted_at": tombstone},
		Purge: []string{PurgeAll}, Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0002", Device: devB}}
}

// recordPending lists purge as the pending part of a snapshot by devB and
// returns the only purge list entry. wait puts purge into sync_pending first.
func recordPending(t *testing.T, conn *sql.DB, purge Change, wait bool) PurgeEntry {
	t.Helper()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if wait {
		if err := AddPending(ctx, tx, db.ScopeMembersCore, purge, "test"); err != nil {
			t.Fatal(err)
		}
	}
	if err := RecordSnapshotMarks(ctx, tx, db.ScopeMembersCore, devB, &Snapshot{Pending: []Change{purge}}); err != nil {
		t.Fatal(err)
	}
	list, err := ReadPurgeList(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("purge list: %+v", list)
	}
	return list[0]
}

func checkHonorMember(t *testing.T, e PurgeEntry) {
	t.Helper()
	if len(e.Members) != 1 || e.Members[0] != (PurgeMember{ID: "m", Known: true}) {
		t.Errorf("members %+v, want m (known) from the row in its table", e.Members)
	}
	if !e.Suspicious {
		t.Error("a purge of a snapshot's pending part is not suspicious")
	}
}

// A pending purge whose row is in its table but which still waits in
// sync_pending was not applied: the row counts as unknown. The member is
// read from the row's member column, which the purge's key does not hold.
func TestSnapshotPendingPurgeStillWaiting(t *testing.T) {
	conn := open(t)
	purge := honorFixture(t, conn)
	e := recordPending(t, conn, purge, true)
	if e.RowKnown {
		t.Error("row known although its purge still waits")
	}
	checkHonorMember(t, e)
}

// A pending purge the retry applied (no longer in sync_pending) reached its
// row: the row counts as known, and its member is listed.
func TestSnapshotPendingPurgeApplied(t *testing.T) {
	conn := open(t)
	purge := honorFixture(t, conn)
	apply(t, conn, purge)
	var waiting int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM sync_pending`).Scan(&waiting); err != nil || waiting != 0 {
		t.Fatalf("%d changes pending, %v", waiting, err)
	}
	e := recordPending(t, conn, purge, false)
	if !e.RowKnown {
		t.Error("row unknown although its purge was applied")
	}
	checkHonorMember(t, e)
}

// recordPurgeOp holds member m with the exit date exit, lists a purge op of
// devB on m with the clock at and returns the only purge list entry.
func recordPurgeOp(t *testing.T, exit string, at time.Time) PurgeEntry {
	t.Helper()
	conn := open(t)
	apply(t, conn, member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1),
		"first_name": "A", "last_name": "B", "exit_date": exit}))
	ts := hlc.Timestamp{MS: uint64(at.UnixMilli())}.String()
	purge := Change{T: "members", PK: map[string]any{"id": "m"}, Set: map[string]any{"deleted_at": tombstone},
		Purge: []string{PurgeAll}, Clock: Clock{Epoch: 1, HLC: ts, Device: devB}}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := RecordPurgeOp(ctx, tx, db.ScopeMembersCore, purge); err != nil {
		t.Fatal(err)
	}
	list, err := ReadPurgeList(ctx, tx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 {
		t.Fatalf("purge list: %+v", list)
	}
	e := list[0]
	if e.HLC != ts || e.Time == nil || !e.Time.Equal(time.UnixMilli(at.UnixMilli())) {
		t.Errorf("entry clock %s at %v, want the author's %s at %v", e.HLC, e.Time, ts, at)
	}
	return e
}

// A purge op whose clock lies in the future is compared at this device's
// present: a member with an exit date still ahead has not left, so the
// entry is suspicious even though the op's date is after the exit date. The
// listed time stays the author's clock.
func TestPurgeOpFutureClockComparedAtNow(t *testing.T) {
	exit := time.Now().AddDate(0, 0, 30).Format(time.DateOnly)
	e := recordPurgeOp(t, exit, time.Now().AddDate(0, 0, 60))
	if !e.RowKnown || !e.Suspicious {
		t.Errorf("purge op dated after a planned exit: row known %v, suspicious %v", e.RowKnown, e.Suspicious)
	}
}

// A purge op with a valid clock on a member whose exit date has passed is
// not suspicious.
func TestPurgeOpAfterExitNotSuspicious(t *testing.T) {
	exit := time.Now().AddDate(0, 0, -30).Format(time.DateOnly)
	e := recordPurgeOp(t, exit, time.Now().Add(-time.Minute))
	if !e.RowKnown || e.Suspicious {
		t.Errorf("purge op after the exit: row known %v, suspicious %v", e.RowKnown, e.Suspicious)
	}
}

// An exit date the app cannot read counts as none, also when it sorts before
// the purge's date: the entry warns. A readable one counts by its day,
// including the exit day itself.
func TestPurgeOpStoredExitDate(t *testing.T) {
	at := time.Date(2024, 6, 15, 12, 0, 0, 0, time.Local)
	for _, tc := range []struct {
		exit       string
		suspicious bool
	}{
		{"01.01.2099", true},
		{"0000-kein-Datum", true},
		{"2024-02-30", true},
		{"2024-06-14", false},
		{"2024-06-15", false},
		{"2024-06-15T00:00:00.000Z", false},
		{"2024-06-16", true},
	} {
		t.Run(tc.exit, func(t *testing.T) {
			e := recordPurgeOp(t, tc.exit, at)
			if !e.RowKnown || e.Suspicious != tc.suspicious {
				t.Errorf("row known %v, suspicious %v, want true, %v", e.RowKnown, e.Suspicious, tc.suspicious)
			}
		})
	}
}

// A tombstone counts as left whatever the exit date says.
func TestPurgeMembersDeletedWithUnreadableExitDate(t *testing.T) {
	conn := open(t)
	apply(t, conn, member("m", "0000019a1b2c-0001", devA, 1, map[string]any{"id": "m", "number": int64(1),
		"first_name": "A", "last_name": "B", "exit_date": "01.01.2099", "deleted_at": tombstone}))
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	members, left, err := purgeMembers(ctx, tx, []string{"m"}, time.Now())
	if err != nil || !left || len(members) != 1 || !members[0].Known {
		t.Errorf("deleted member: %+v, left %v, %v", members, left, err)
	}
}
