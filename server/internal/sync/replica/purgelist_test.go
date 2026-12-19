package replica

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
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
