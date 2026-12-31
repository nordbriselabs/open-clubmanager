package store

import (
	"context"
	"database/sql"
	"errors"
	"maps"
	"sort"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// Item conditions; only ready items may be lent.
const (
	ConditionReady    = "ready"
	ConditionDamaged  = "damaged"
	ConditionInRepair = "in_repair"
	ConditionRetired  = "retired"
)

// Maintenance due states relative to a date.
const (
	DueNone    = "none" // no schedule, or the item is retired
	DueOK      = "ok"
	DueSoon    = "due"
	DueOverdue = "overdue"
)

// ErrItemNotReady is returned when an item that is not ready is lent.
var ErrItemNotReady = errors.New("item is not ready for use")

// ValidCondition reports whether c is a known condition.
func ValidCondition(c string) bool {
	switch c {
	case ConditionReady, ConditionDamaged, ConditionInRepair, ConditionRetired:
		return true
	}
	return false
}

// ItemStatus is the condition and maintenance schedule of an item.
type ItemStatus struct {
	Condition      string
	IntervalMonths *int
	NextDue        *time.Time
}

// ItemMaintenanceState is an item with its status and due state, for the
// overview of due maintenance.
type ItemMaintenanceState struct {
	ItemID   string
	Name     string
	Category string
	Location string
	ItemStatus
	LastMaintenance *time.Time
	Due             string
}

// Maintenance is a performed inspection or maintenance of an item.
type Maintenance struct {
	ID            string
	ItemID        string
	Date          time.Time
	PerformedBy   *string
	Note          *string
	Cost          *float64
	TransactionID *string
}

// MaintenanceInput records a maintenance. Condition, when set, becomes the
// item's condition (e.g. ready after a repair). Expense, when set and the cost
// is positive, books the cost as an expense in the cash book.
type MaintenanceInput struct {
	Date        time.Time
	PerformedBy *string
	Note        *string
	Cost        *float64
	Condition   *string
	Expense     *ExpenseInput
}

// ExpenseInput names the cash book entry for a maintenance cost.
type ExpenseInput struct {
	Description string
	Category    *string
}

// MaintenanceStates returns every live item with its status and due state as
// of now: due when the next date is within warnDays. Overdue and due items
// come first.
func (s *Store) MaintenanceStates(ctx context.Context, now time.Time, warnDays int) ([]ItemMaintenanceState, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT i.id, i.name, i.category, i.location,
		COALESCE(st.condition, 'ready'), st.interval_months, st.next_due_date,
		(SELECT MAX(m.performed_on) FROM inventory_maintenance m WHERE m.item_id = i.id AND m.deleted_at IS NULL)
		FROM inventory_items i
		LEFT JOIN inventory_item_status st ON st.item_id = i.id AND st.deleted_at IS NULL
		WHERE i.deleted_at IS NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []ItemMaintenanceState{}
	for rows.Next() {
		var it ItemMaintenanceState
		var months any
		var next, last sql.NullString
		if err := rows.Scan(&it.ItemID, &it.Name, &it.Category, &it.Location, &it.Condition, &months, &next, &last); err != nil {
			return nil, err
		}
		it.IntervalMonths = readMonths(months)
		it.NextDue, it.LastMaintenance = nullTime(next), nullTime(last)
		it.Due = dueState(it.ItemStatus, now, warnDays)
		result = append(result, it)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	sortMaintenanceStates(result)
	return result, nil
}

// readMonths reads a stored interval. Another device can send any number or
// text for it: one that is not a whole number reads as none, so that a single
// row does not make a whole answer of the API fail.
func readMonths(stored any) *int {
	n, ok := stored.(int64)
	if !ok {
		return nil
	}
	v := int(n)
	return &v
}

func dueState(st ItemStatus, now time.Time, warnDays int) string {
	if st.NextDue == nil || st.Condition == ConditionRetired {
		return DueNone
	}
	due, today := dateOnly(*st.NextDue), dateOnly(now)
	switch {
	case due.Before(today):
		return DueOverdue
	case !due.After(today.AddDate(0, 0, warnDays)):
		return DueSoon
	}
	return DueOK
}

func sortMaintenanceStates(list []ItemMaintenanceState) {
	rank := map[string]int{DueOverdue: 0, DueSoon: 1, DueOK: 2, DueNone: 3}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if rank[a.Due] != rank[b.Due] {
			return rank[a.Due] < rank[b.Due]
		}
		if a.NextDue != nil && b.NextDue != nil && !a.NextDue.Equal(*b.NextDue) {
			return a.NextDue.Before(*b.NextDue)
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		return a.ItemID < b.ItemID
	})
}

// SetItemStatus changes the condition and schedule of a live item and returns
// them as stored. change gets the stored status, read in the transaction that
// writes it, so a field it leaves alone keeps its value; it must not use the
// store. An item without a stored status is ready and has no schedule. Its
// condition is "" for change while it is ready only because nobody chose one;
// left alone, it is not sent, so that it does not replace the one chosen on
// another device. A next date that cannot be read is nil for change and stays
// unless it sets a new one. An interval that cannot be read is 0 for change and
// nil in the result; it stays unless change sets another one or nil.
func (s *Store) SetItemStatus(ctx context.Context, itemID string, change func(st *ItemStatus)) (ItemStatus, error) {
	var st ItemStatus
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := requireLiveItem(w, itemID); err != nil {
			return err
		}
		var months any
		var next sql.NullString
		err := w.QueryRowContext(ctx, `SELECT condition, interval_months, next_due_date FROM inventory_item_status
			WHERE item_id = ? AND deleted_at IS NULL`, itemID).Scan(&st.Condition, &months, &next)
		found := err == nil
		switch {
		case found && st.Condition == ConditionReady:
			chosen, err := conditionChosen(w, itemID)
			if err != nil {
				return err
			}
			if !chosen {
				st.Condition = ""
			}
		case err != nil && err != sql.ErrNoRows:
			return err
		}
		st.IntervalMonths, st.NextDue = readMonths(months), nullTime(next)
		unreadable := new(int) // tells an interval left alone from a cleared one
		if months != nil && st.IntervalMonths == nil {
			st.IntervalMonths = unreadable
		}

		stored := itemStatusColumns(st)
		change(&st)
		set := itemStatusColumns(st)
		if st.IntervalMonths == unreadable {
			st.IntervalMonths = nil
		}
		if st.Condition == "" {
			st.Condition = ConditionReady
		}
		if maps.Equal(set, stored) {
			return nil
		}
		if !found {
			return createItemStatus(w, itemID, set)
		}
		// Only what change changed: an unreadable date or one stored in
		// another form is not written back.
		maps.DeleteFunc(set, func(col string, v any) bool { return v == stored[col] })
		return updateItemStatus(w, itemID, set)
	})
	return st, err
}

// createItemStatus writes the first status of an item, or a new one in place of
// a deleted one. set holds every column of itemStatusColumns; the condition is
// "" if nobody chose one.
func createItemStatus(w *writer, itemID string, set row) error {
	chosen := set["condition"] != ""
	if !chosen {
		set["condition"] = ConditionReady
	}
	set["deleted_at"] = nil
	// A deleted status must not come back with its old values, so here the
	// default is sent as well.
	n, err := w.update("inventory_item_status", `item_id = ?`, []any{itemID}, set)
	if err != nil {
		return err
	}
	if n == 0 {
		set["item_id"] = itemID
		if !chosen {
			delete(set, "condition") // the database fills in the default (§10)
		}
		return w.insert("inventory_item_status", set)
	}
	if !chosen {
		return nil
	}
	return recordCondition(w, itemID, set["condition"])
}

// updateItemStatus changes the columns in set of a stored, live status. A
// condition in set is one somebody chose.
func updateItemStatus(w *writer, itemID string, set row) error {
	if err := w.upsert("inventory_item_status", row{"item_id": itemID}, set); err != nil {
		return err
	}
	if condition, ok := set["condition"]; ok {
		return recordCondition(w, itemID, condition)
	}
	return nil
}

// conditionChosen reports whether somebody chose the condition of an item with
// a stored status. Otherwise it is the default of the column and has no field
// clock, or the empty one a snapshot leaves for it.
func conditionChosen(w *writer, itemID string) (bool, error) {
	var chosen bool
	err := w.QueryRowContext(w.ctx, `SELECT EXISTS (SELECT 1 FROM sync_field_clock
		WHERE tbl = 'inventory_item_status' AND pk = ? AND col = 'condition' AND hlc <> '')`,
		op.EncodePK(row{"item_id": itemID})).Scan(&chosen)
	return chosen, err
}

// recordCondition sends the stored condition of an item when somebody chose it
// but it equals the default the row already had: update skips a value that does
// not change, and without a field clock an older condition of another device
// would replace the chosen one.
func recordCondition(w *writer, itemID string, condition any) error {
	chosen, err := conditionChosen(w, itemID)
	if err != nil || chosen {
		return err
	}
	updatedAt, err := w.record(syncedTable("inventory_item_status"), row{"item_id": itemID}, row{"condition": condition})
	if err != nil {
		return err
	}
	_, err = w.ExecContext(w.ctx, `UPDATE inventory_item_status SET updated_at = ? WHERE item_id = ?`, updatedAt, itemID)
	return err
}

func itemStatusColumns(st ItemStatus) row {
	return row{"condition": st.Condition, "interval_months": intArg(st.IntervalMonths), "next_due_date": timeArg(st.NextDue)}
}

func requireLiveItem(w *writer, itemID string) error {
	var one int
	err := w.QueryRowContext(w.ctx, `SELECT 1 FROM inventory_items WHERE id = ? AND deleted_at IS NULL`, itemID).Scan(&one)
	if err == sql.ErrNoRows {
		return ErrNotFound
	}
	return err
}

// requireReadyItem returns ErrItemNotReady unless the item may be lent.
func requireReadyItem(w *writer, itemID string) error {
	var condition string
	err := w.QueryRowContext(w.ctx, `SELECT condition FROM inventory_item_status WHERE item_id = ? AND deleted_at IS NULL`,
		itemID).Scan(&condition)
	if err == sql.ErrNoRows || (err == nil && condition == ConditionReady) {
		return nil
	}
	if err != nil {
		return err
	}
	return ErrItemNotReady
}

// ListMaintenance returns the maintenance history of an item, newest first.
func (s *Store) ListMaintenance(ctx context.Context, itemID string) ([]Maintenance, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, item_id, performed_on, performed_by, note, cost_cents, transaction_id
		FROM inventory_maintenance WHERE item_id = ? AND deleted_at IS NULL
		ORDER BY performed_on DESC, created_at DESC`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Maintenance{}
	for rows.Next() {
		var m Maintenance
		var date string
		var by, note, tx sql.NullString
		var cost sql.NullInt64
		if err := rows.Scan(&m.ID, &m.ItemID, &date, &by, &note, &cost, &tx); err != nil {
			return nil, err
		}
		m.Date, m.PerformedBy, m.Note, m.Cost, m.TransactionID = parseTime(date), nullStr(by), nullStr(note), nullAmount(cost), nullStr(tx)
		result = append(result, m)
	}
	return result, rows.Err()
}

// RecordMaintenance stores a maintenance of a live item, moves the next due
// date forward by the interval, optionally sets the condition and books the
// cost as an expense, all in one transaction.
func (s *Store) RecordMaintenance(ctx context.Context, itemID string, in MaintenanceInput) (Maintenance, error) {
	id := db.NewID()
	var txID *string
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := requireLiveItem(w, itemID); err != nil {
			return err
		}
		if in.Expense != nil && in.Cost != nil && *in.Cost > 0 {
			tid := db.NewID()
			values := transactionColumns(TransactionInput{Date: in.Date, Description: in.Expense.Description,
				Amount: *in.Cost, Type: "expense", Category: in.Expense.Category, Notes: in.Note})
			values["id"], values["created_at"] = tid, db.Now()
			if err := w.insert("finance_transactions", values); err != nil {
				return err
			}
			txID = &tid
		}
		if err := w.insert("inventory_maintenance", row{
			"id": id, "item_id": itemID, "performed_on": db.FormatTime(in.Date), "performed_by": strArg(in.PerformedBy),
			"note": strArg(in.Note), "cost_cents": centsArg(in.Cost), "transaction_id": strArg(txID), "created_at": db.Now(),
		}); err != nil {
			return err
		}

		var stored any
		err := w.QueryRowContext(w.ctx, `SELECT interval_months FROM inventory_item_status
			WHERE item_id = ? AND deleted_at IS NULL`, itemID).Scan(&stored)
		switch {
		case err == sql.ErrNoRows && in.Condition == nil:
			return nil // the item stays ready by default and has no schedule
		case err == sql.ErrNoRows:
			return createItemStatus(w, itemID, itemStatusColumns(ItemStatus{Condition: *in.Condition}))
		case err != nil:
			return err
		}
		set := row{}
		if in.Condition != nil {
			set["condition"] = *in.Condition
		}
		if months := readMonths(stored); months != nil {
			next := in.Date.AddDate(0, *months, 0)
			if err := checkDates(dateInput{"date", &next}); err != nil {
				return err
			}
			set["next_due_date"] = db.FormatTime(next)
		}
		if len(set) == 0 {
			return nil // nothing to change
		}
		return updateItemStatus(w, itemID, set)
	})
	if err != nil {
		return Maintenance{}, err
	}
	return Maintenance{ID: id, ItemID: itemID, Date: in.Date, PerformedBy: in.PerformedBy, Note: in.Note,
		Cost: in.Cost, TransactionID: txID}, nil
}

// DeleteMaintenance tombstones a maintenance entry. A booked expense stays in
// the cash book; the next due date is not moved back.
func (s *Store) DeleteMaintenance(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(w.update("inventory_maintenance", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()}))
	})
}
