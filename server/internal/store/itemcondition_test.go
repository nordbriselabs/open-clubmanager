package store

import (
	"context"
	"database/sql"
	"fmt"
	"reflect"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

// conditionFixture is an item without a status.
type conditionFixture struct {
	t    *testing.T
	s    *Store
	conn *sql.DB
	item string
}

func newConditionFixture(t *testing.T) conditionFixture {
	t.Helper()
	s, conn := newTestStore(t)
	f := conditionFixture{t: t, s: s, conn: conn, item: dateItem(t, s, nil)}
	clearOutbox(t, conn)
	return f
}

func (f conditionFixture) interval(months int) error {
	_, err := f.s.SetItemStatus(context.Background(), f.item, func(st *ItemStatus) { st.IntervalMonths = &months })
	return err
}

func (f conditionFixture) maintain(day string, condition *string) error {
	_, err := f.s.RecordMaintenance(context.Background(), f.item, MaintenanceInput{Date: *date(day), Condition: condition})
	return err
}

func (f conditionFixture) must(err error) {
	f.t.Helper()
	if err != nil {
		f.t.Fatal(err)
	}
}

// want checks the stored status ("none" without a row) and the changes of it
// that are recorded for the sync, and forgets those.
func (f conditionFixture) want(what, status string, changes ...row) {
	f.t.Helper()
	got := "none"
	var condition string
	var months sql.NullInt64
	var next, deleted sql.NullString
	err := f.conn.QueryRow(`SELECT condition, interval_months, next_due_date, deleted_at FROM inventory_item_status WHERE item_id = ?`,
		f.item).Scan(&condition, &months, &next, &deleted)
	if err == nil {
		got = fmt.Sprintf("%s %d %q deleted %v", condition, months.Int64, next.String, deleted.Valid)
	} else if err != sql.ErrNoRows {
		f.t.Fatal(err)
	}
	if got != status {
		f.t.Errorf("%s: status is %s, want %s", what, got, status)
	}
	sets := []row{}
	for _, e := range opsFor(readOutbox(f.t, f.conn), "inventory_item_status") {
		sets = append(sets, e.op.Set)
	}
	if len(sets) != len(changes) || (len(changes) > 0 && !reflect.DeepEqual(sets, changes)) {
		f.t.Errorf("%s: recorded %v, want %v", what, sets, changes)
	}
	clearOutbox(f.t, f.conn)
}

// conditionClocks returns the number of field clocks of the condition.
func (f conditionFixture) conditionClocks() int {
	f.t.Helper()
	var n int
	f.must(f.conn.QueryRow(`SELECT COUNT(*) FROM sync_field_clock WHERE tbl = 'inventory_item_status' AND col = 'condition'`).Scan(&n))
	return n
}

// A condition nobody chose is neither sent nor gets a field clock (#903).
func TestUnchosenConditionIsNotRecorded(t *testing.T) {
	f := newConditionFixture(t)
	f.must(f.maintain("2024-05-06", nil))
	f.want("maintenance without a status", "none")
	f.must(f.interval(12))
	f.want("interval", `ready 12 "" deleted false`, row{"item_id": f.item, "interval_months": int64(12)})
	f.must(f.maintain("2024-05-06", nil))
	f.want("maintenance", `ready 12 "2025-05-06T00:00:00.000Z" deleted false`, row{"next_due_date": "2025-05-06T00:00:00.000Z"})
	if n := f.conditionClocks(); n != 0 {
		t.Errorf("%d field clocks of the condition, want none", n)
	}
}

// "Ready" chosen in a maintenance is sent, also when the item was ready only by
// default, and only once.
func TestMaintenanceRecordsChosenReady(t *testing.T) {
	t.Run("no stored status", func(t *testing.T) {
		f := newConditionFixture(t)
		f.must(f.maintain("2024-05-06", ptr(ConditionReady)))
		f.want("maintenance", `ready 0 "" deleted false`, row{"item_id": f.item, "condition": "ready"})
		f.must(f.maintain("2024-05-07", ptr(ConditionReady)))
		f.want("second maintenance", `ready 0 "" deleted false`)
	})
	t.Run("status without a condition", func(t *testing.T) {
		f := newConditionFixture(t)
		f.must(f.interval(12))
		clearOutbox(t, f.conn)
		f.must(f.maintain("2024-05-06", ptr(ConditionReady)))
		f.want("maintenance", `ready 12 "2025-05-06T00:00:00.000Z" deleted false`,
			row{"next_due_date": "2025-05-06T00:00:00.000Z"}, row{"condition": "ready"})
		if n := f.conditionClocks(); n != 1 {
			t.Errorf("%d field clocks of the condition, want 1", n)
		}
		// updated_at follows the newest change, as on the other devices.
		var updated, newest string
		f.must(f.conn.QueryRow(`SELECT updated_at, (SELECT hlc FROM sync_field_clock WHERE tbl = 'inventory_item_status' AND col = 'condition')
			FROM inventory_item_status`).Scan(&updated, &newest))
		ts, err := hlc.Parse(newest)
		f.must(err)
		if want := db.FormatTime(ts.Time()); updated != want {
			t.Errorf("updated_at is %s, want %s", updated, want)
		}
	})
}

// A status deleted with its item does not come back with a maintenance: neither
// its condition nor its schedule.
func TestMaintenanceKeepsDeletedStatusValuesAway(t *testing.T) {
	setup := func(t *testing.T) conditionFixture {
		f := newConditionFixture(t)
		_, err := f.s.SetItemStatus(context.Background(), f.item, itemStatus(ItemStatus{Condition: ConditionDamaged, IntervalMonths: ptr(12), NextDue: date("2024-05-06")}))
		f.must(err)
		mustExec(t, f.conn, `UPDATE inventory_item_status SET deleted_at = '2024-05-07T00:00:00.000Z'`)
		clearOutbox(t, f.conn)
		return f
	}
	t.Run("without a condition", func(t *testing.T) {
		f := setup(t)
		f.must(f.maintain("2024-05-08", nil))
		f.want("maintenance", `damaged 12 "2024-05-06T00:00:00.000Z" deleted true`)
		states, err := f.s.MaintenanceStates(context.Background(), *date("2024-05-08"), 30)
		if err != nil || len(states) != 1 || states[0].Condition != ConditionReady || states[0].IntervalMonths != nil {
			t.Errorf("states = %+v, %v, want the item ready without a schedule", states, err)
		}
	})
	t.Run("with a condition", func(t *testing.T) {
		f := setup(t)
		f.must(f.maintain("2024-05-08", ptr(ConditionInRepair)))
		f.want("maintenance", `in_repair 0 "" deleted false`,
			row{"condition": "in_repair", "interval_months": nil, "next_due_date": nil, "deleted_at": nil})
	})
	// The old condition would come back if only the schedule were sent.
	t.Run("interval only", func(t *testing.T) {
		f := setup(t)
		f.must(f.interval(6))
		f.want("interval", `ready 6 "" deleted false`,
			row{"condition": "ready", "interval_months": int64(6), "next_due_date": nil, "deleted_at": nil})
	})
}

// If recording the chosen condition fails, nothing of the input is saved.
func TestChosenConditionFailureSavesNothing(t *testing.T) {
	f := newConditionFixture(t)
	f.must(f.interval(12))
	clearOutbox(t, f.conn)
	mustExec(t, f.conn, `CREATE TRIGGER refuse BEFORE INSERT ON sync_outbox WHEN NEW.op LIKE '%"condition"%'
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if err := f.maintain("2024-05-06", ptr(ConditionReady)); err == nil {
		t.Error("maintenance: no error")
	}
	if _, err := f.s.SetItemStatus(context.Background(), f.item, func(st *ItemStatus) {
		st.Condition, st.IntervalMonths = ConditionReady, ptr(6)
	}); err == nil {
		t.Error("status: no error")
	}
	f.want("refused", `ready 12 "" deleted false`)
	if n := f.conditionClocks(); n != 0 {
		t.Errorf("%d field clocks of the condition, want none", n)
	}
	if list, err := f.s.ListMaintenance(context.Background(), f.item); err != nil || len(list) != 0 {
		t.Errorf("maintenances = %+v, %v, want none", list, err)
	}
}
