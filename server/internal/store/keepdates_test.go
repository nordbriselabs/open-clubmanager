package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
	"time"
)

// dateRow is a row whose dates are under test, with a save as the app makes it.
type dateRow struct {
	table, key, id string
	// other is the column save changes next to the date.
	other string
	// save loads the row, changes other and writes everything back. With
	// column "" it sends the dates as loaded, otherwise d in that column.
	save func(column string, d *time.Time) error
	// mandatory dates are loaded as the year 1 when they cannot be read,
	// optional ones as empty.
	mandatory, optional []string
}

func (r dateRow) columns() []string {
	return append(append([]string{}, r.mandatory...), r.optional...)
}

func (r dateRow) stored(t *testing.T, conn *sql.DB, column string) sql.NullString {
	t.Helper()
	var v sql.NullString
	if err := conn.QueryRow(`SELECT `+column+` FROM `+r.table+` WHERE `+r.key+` = ?`, r.id).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// set stores text in a column, as a pull from another device would leave it.
func (r dateRow) set(t *testing.T, conn *sql.DB, column, text string) {
	t.Helper()
	mustExec(t, conn, `UPDATE `+r.table+` SET `+column+` = ? WHERE `+r.key+` = ?`, text, r.id)
}

// clock returns the field clock of a column of the row.
func (r dateRow) clock(t *testing.T, conn *sql.DB, column string) string {
	t.Helper()
	var ts string
	if err := conn.QueryRow(`SELECT hlc FROM sync_field_clock WHERE tbl = ? AND col = ? AND instr(pk, ?) > 0`,
		r.table, column, r.id).Scan(&ts); err != nil {
		t.Fatal(err)
	}
	return ts
}

func dateMember(t *testing.T, s *Store) string {
	t.Helper()
	m, err := s.CreateMember(context.Background(), MemberInput{Number: 1, FirstName: "Ada", LastName: "Lovelace"})
	if err != nil {
		t.Fatal(err)
	}
	return m.ID
}

func dateItem(t *testing.T, s *Store, purchased *time.Time) string {
	t.Helper()
	it, err := s.CreateItem(context.Background(), ItemInput{Name: "Tent", Category: "Camp", Quantity: 1, PurchaseDate: purchased})
	if err != nil {
		t.Fatal(err)
	}
	return it.ID
}

// dateRows creates one row for each kind of data, all dates readable.
var dateRows = map[string]func(t *testing.T, s *Store) dateRow{
	"transaction": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		tx, err := s.CreateTransaction(ctx, TransactionInput{Date: *date("2024-05-06"), Description: "Hall", Amount: 12, Type: "expense"})
		if err != nil {
			t.Fatal(err)
		}
		return dateRow{table: "finance_transactions", key: "id", id: tx.ID, other: "description", mandatory: []string{"date"},
			save: func(column string, d *time.Time) error {
				got, err := s.GetTransaction(ctx, tx.ID)
				if err != nil {
					return err
				}
				in := TransactionInput{Date: got.Date, Description: got.Description + "x", Amount: got.Amount, Type: got.Type}
				if column != "" {
					in.Date = *d
				}
				_, err = s.UpdateTransaction(ctx, tx.ID, in)
				return err
			}}
	},
	"fee": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		f, err := s.CreateFee(ctx, FeeInput{MemberID: dateMember(t, s), Amount: 12, DueDate: *date("2024-05-06"),
			PaidDate: date("2024-05-07"), Year: 2024})
		if err != nil {
			t.Fatal(err)
		}
		return dateRow{table: "member_fees", key: "id", id: f.ID, other: "year", mandatory: []string{"due_date"}, optional: []string{"paid_date"},
			save: func(column string, d *time.Time) error {
				got, err := s.GetFee(ctx, f.ID)
				if err != nil {
					return err
				}
				in := FeeInput{MemberID: got.Member.ID, Amount: got.Amount, DueDate: got.DueDate, PaidDate: got.PaidDate, Year: got.Year + 1}
				switch column {
				case "due_date":
					in.DueDate = *d
				case "paid_date":
					in.PaidDate = d
				}
				_, err = s.UpdateFee(ctx, f.ID, in)
				return err
			}}
	},
	"item": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		id := dateItem(t, s, date("2024-05-06"))
		return dateRow{table: "inventory_items", key: "id", id: id, other: "quantity", optional: []string{"purchase_date"},
			save: func(column string, d *time.Time) error {
				got, err := s.GetItem(ctx, id)
				if err != nil {
					return err
				}
				in := ItemInput{Name: got.Name, Category: got.Category, Quantity: got.Quantity + 1, PurchaseDate: got.PurchaseDate}
				if column != "" {
					in.PurchaseDate = d
				}
				_, err = s.UpdateItem(ctx, id, in)
				return err
			}}
	},
	"loan": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		l, err := s.CreateLoan(ctx, LoanInput{ItemID: dateItem(t, s, nil), MemberID: dateMember(t, s), LoanedAt: *date("2024-05-06"),
			DueDate: date("2024-05-07"), ReturnedAt: date("2024-05-08")})
		if err != nil {
			t.Fatal(err)
		}
		return dateRow{table: "inventory_loans", key: "id", id: l.ID, other: "notes",
			mandatory: []string{"loaned_at"}, optional: []string{"due_date", "returned_at"},
			save: func(column string, d *time.Time) error {
				got, err := s.GetLoan(ctx, l.ID)
				if err != nil {
					return err
				}
				in := LoanInput{ItemID: got.ItemID, MemberID: got.MemberID, LoanedAt: got.LoanedAt, DueDate: got.DueDate,
					ReturnedAt: got.ReturnedAt, Notes: got.Notes + "x"}
				switch column {
				case "loaned_at":
					in.LoanedAt = *d
				case "due_date":
					in.DueDate = d
				case "returned_at":
					in.ReturnedAt = d
				}
				_, err = s.UpdateLoan(ctx, l.ID, in)
				return err
			}}
	},
	"item status": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		id := dateItem(t, s, nil)
		if err := s.SetItemStatus(ctx, id, ItemStatus{Condition: ConditionReady, IntervalMonths: ptr(1), NextDue: date("2024-05-06")}); err != nil {
			t.Fatal(err)
		}
		return dateRow{table: "inventory_item_status", key: "item_id", id: id, other: "interval_months", optional: []string{"next_due_date"},
			save: func(column string, d *time.Time) error {
				states, err := s.MaintenanceStates(ctx, *date("2024-05-01"), 30)
				if err != nil {
					return err
				}
				in := states[0].ItemStatus
				*in.IntervalMonths++
				if column != "" {
					in.NextDue = d
				}
				return s.SetItemStatus(ctx, id, in)
			}}
	},
	"task": func(t *testing.T, s *Store) dateRow {
		ctx := context.Background()
		task, err := s.CreateTask(ctx, TaskInput{Title: "Mow", Status: TaskOpen, Recurrence: RecurNone, DueDate: date("2024-05-06")})
		if err != nil {
			t.Fatal(err)
		}
		return dateRow{table: "tasks", key: "id", id: task.ID, other: "title", optional: []string{"due_date"},
			save: func(column string, d *time.Time) error {
				got, err := s.GetTask(ctx, task.ID)
				if err != nil {
					return err
				}
				in := TaskInput{Title: got.Title + "x", Status: got.Status, Recurrence: got.Recurrence, DueDate: got.DueDate}
				if column != "" {
					in.DueDate = d
				}
				_, err = s.UpdateTask(ctx, task.ID, in)
				return err
			}}
	},
}

// forDateRows runs fn for every kind of row, once with each unreadable text.
func forDateRows(t *testing.T, fn func(t *testing.T, conn *sql.DB, r dateRow, text string)) {
	for name, create := range dateRows {
		t.Run(name, func(t *testing.T) {
			forUnreadableDates(t, func(t *testing.T, text string) {
				s, conn := newTestStore(t)
				fn(t, conn, create(t, s), text)
			})
		})
	}
}

// onlyOp fails unless exactly one op is recorded, which sets columns.
func onlyOp(t *testing.T, conn *sql.DB, columns ...string) {
	t.Helper()
	want, got := map[string]bool{}, map[string]bool{}
	for _, c := range columns {
		want[c] = true
	}
	ops := readOutbox(t, conn)
	for _, e := range ops {
		for c := range e.op.Set {
			got[c] = true
		}
	}
	if len(ops) != 1 || !reflect.DeepEqual(got, want) {
		t.Errorf("ops = %+v, want one that sets %v", ops, columns)
	}
}

func noOps(t *testing.T, conn *sql.DB) {
	t.Helper()
	if ops := readOutbox(t, conn); len(ops) != 0 {
		t.Errorf("ops = %+v, want none", ops)
	}
}

// Saving a row as loaded, with another field changed, keeps the dates the app
// cannot read. They get neither an op nor a new field clock, also when the
// year 1 that stands in for a mandatory date comes back.
func TestUpdateKeepsUnreadableDates(t *testing.T) {
	forDateRows(t, func(t *testing.T, conn *sql.DB, r dateRow, text string) {
		clocks := map[string]string{}
		for _, c := range r.columns() {
			clocks[c] = r.clock(t, conn, c)
			r.set(t, conn, c, text)
		}
		clearOutbox(t, conn)
		if err := r.save("", nil); err != nil {
			t.Fatal(err)
		}
		for _, c := range r.columns() {
			if got := r.stored(t, conn, c); got.String != text {
				t.Errorf("%s = %+v, want %q", c, got, text)
			}
			if r.clock(t, conn, c) != clocks[c] {
				t.Errorf("%s got a new field clock", c)
			}
		}
		onlyOp(t, conn, r.other)
	})
}

// A new date replaces an unreadable one and leaves the others alone.
func TestUpdateReplacesUnreadableDates(t *testing.T) {
	forDateRows(t, func(t *testing.T, conn *sql.DB, r dateRow, text string) {
		for _, c := range r.columns() {
			for _, other := range r.columns() {
				r.set(t, conn, other, text)
			}
			clearOutbox(t, conn)
			if err := r.save(c, date("2025-01-02")); err != nil {
				t.Fatal(err)
			}
			for _, other := range r.columns() {
				want := text
				if other == c {
					want = "2025-01-02T00:00:00.000Z"
				}
				if got := r.stored(t, conn, other); got.String != want {
					t.Errorf("setting %s: %s = %+v, want %q", c, other, got, want)
				}
			}
			onlyOp(t, conn, r.other, c)
		}
	})
}

// Readable dates can be changed, and optional ones cleared.
func TestUpdateChangesReadableDates(t *testing.T) {
	for name, create := range dateRows {
		t.Run(name, func(t *testing.T) {
			s, conn := newTestStore(t)
			r := create(t, s)
			for _, c := range r.columns() {
				if err := r.save(c, date("2025-01-02")); err != nil {
					t.Fatal(err)
				}
				if got := r.stored(t, conn, c); got.String != "2025-01-02T00:00:00.000Z" {
					t.Errorf("%s = %+v after a change", c, got)
				}
			}
			for _, c := range r.optional {
				if err := r.save(c, nil); err != nil {
					t.Fatal(err)
				}
				if got := r.stored(t, conn, c); got.Valid {
					t.Errorf("%s = %+v after clearing", c, got)
				}
			}
		})
	}
}

// The year 1 the app loaded for an unreadable mandatory date does not replace
// a readable date that has arrived from another device since then.
func TestUpdateIgnoresStandInForReadableDate(t *testing.T) {
	for _, name := range []string{"transaction", "fee", "loan"} {
		t.Run(name, func(t *testing.T) {
			s, conn := newTestStore(t)
			r := dateRows[name](t, s)
			for _, c := range r.mandatory {
				before := r.stored(t, conn, c)
				clearOutbox(t, conn)
				if err := r.save(c, &time.Time{}); err != nil {
					t.Fatal(err)
				}
				if got := r.stored(t, conn, c); got != before {
					t.Errorf("%s = %+v, want %+v", c, got, before)
				}
				onlyOp(t, conn, r.other)
			}
		})
	}
}

// farDates are valid JSON times that are outside the years 0 to 9999 in UTC.
var farDates = []string{"9999-12-31T23:59:59-05:00", "0000-01-01T00:00:00+05:00"}

func farDate(t *testing.T, s string) *time.Time {
	t.Helper()
	d, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return &d
}

// invalidDate fails unless err names field as the only invalid one.
func invalidDate(t *testing.T, err error, field string) {
	t.Helper()
	var invalid *ValidationError
	if !errors.As(err, &invalid) || !reflect.DeepEqual(invalid.Fields, []FieldError{{Field: field, Code: CodeInvalid}}) {
		t.Errorf("error = %v, want %s invalid", err, field)
	}
}

// A date the app could not read again is refused, whether the stored one is
// readable or not, and nothing is saved.
func TestUpdateRefusesDatesOutsideYears(t *testing.T) {
	for _, tc := range []struct{ name, column, field string }{
		{"transaction", "date", "date"},
		{"fee", "due_date", "dueDate"},
		{"fee", "paid_date", "paidDate"},
		{"item", "purchase_date", "purchaseDate"},
		{"loan", "loaned_at", "loanedAt"},
		{"loan", "due_date", "dueDate"},
		{"loan", "returned_at", "returnedAt"},
	} {
		for _, far := range farDates {
			for _, stored := range []string{"2024-05-06T00:00:00.000Z", unreadableDates[0]} {
				t.Run(tc.name+" "+tc.field+" "+far+" "+stored, func(t *testing.T) {
					s, conn := newTestStore(t)
					r := dateRows[tc.name](t, s)
					r.set(t, conn, tc.column, stored)
					other := r.stored(t, conn, r.other)
					clearOutbox(t, conn)
					invalidDate(t, r.save(tc.column, farDate(t, far)), tc.field)
					if got := r.stored(t, conn, tc.column); got.String != stored {
						t.Errorf("%s = %+v, want %q", tc.column, got, stored)
					}
					if got := r.stored(t, conn, r.other); got != other {
						t.Errorf("%s was saved: %+v", r.other, got)
					}
					noOps(t, conn)
				})
			}
		}
	}
}

func TestCreateRefusesDatesOutsideYears(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	member, item := dateMember(t, s), dateItem(t, s, nil)
	clearOutbox(t, conn)
	day := *date("2024-05-06")
	for _, text := range farDates {
		far := farDate(t, text)
		_, err := s.CreateTransaction(ctx, TransactionInput{Date: *far, Description: "Hall", Type: "expense"})
		invalidDate(t, err, "date")
		_, err = s.CreateFee(ctx, FeeInput{MemberID: member, DueDate: *far, Year: 2024})
		invalidDate(t, err, "dueDate")
		_, err = s.CreateFee(ctx, FeeInput{MemberID: member, DueDate: day, PaidDate: far, Year: 2024})
		invalidDate(t, err, "paidDate")
		_, err = s.CreateItem(ctx, ItemInput{Name: "Tent", PurchaseDate: far})
		invalidDate(t, err, "purchaseDate")
		_, err = s.CreateLoan(ctx, LoanInput{ItemID: item, MemberID: member, LoanedAt: *far})
		invalidDate(t, err, "loanedAt")
		_, err = s.CreateLoan(ctx, LoanInput{ItemID: item, MemberID: member, LoanedAt: day, DueDate: far})
		invalidDate(t, err, "dueDate")
	}
	noOps(t, conn)
	if _, err := s.CreateTransaction(ctx, TransactionInput{Date: *date("9999-12-31"), Description: "Hall", Type: "expense"}); err != nil {
		t.Errorf("last day of 9999: %v", err)
	}
}

// A date the app computes is not stored either when it could not be read
// again: a task gets no follow-up, a maintenance is refused.
func TestComputedDatesOutsideYears(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	in := TaskInput{Title: "Mow", Status: TaskOpen, Recurrence: RecurWeekly, DueDate: date("9999-12-31")}
	task, err := s.CreateTask(ctx, in)
	if err != nil {
		t.Fatal(err)
	}
	in.Status = TaskDone
	if _, err := s.UpdateTask(ctx, task.ID, in); err != nil {
		t.Fatal(err)
	}
	if list, err := s.ListTasks(ctx, TaskFilterAll, "", time.Now()); err != nil || len(list) != 1 {
		t.Errorf("tasks = %+v, %v, want only the finished one", list, err)
	}

	item := dateItem(t, s, nil)
	if err := s.SetItemStatus(ctx, item, ItemStatus{Condition: ConditionReady, IntervalMonths: ptr(1)}); err != nil {
		t.Fatal(err)
	}
	clearOutbox(t, conn)
	_, err = s.RecordMaintenance(ctx, item, MaintenanceInput{Date: *date("9999-12-31")})
	invalidDate(t, err, "date")
	noOps(t, conn)
}

// Assigning a payment to a fee and taking it back does not clear a paid date
// the app cannot read.
func TestReconciliationKeepsUnreadablePaidDate(t *testing.T) {
	forUnreadableDates(t, func(t *testing.T, text string) {
		for name, cents := range map[string]int64{"part": 500, "all": 1200} {
			t.Run(name, func(t *testing.T) {
				ctx := context.Background()
				s, conn := newTestStore(t)
				r := dateRows["fee"](t, s)
				r.set(t, conn, "paid_date", text)
				payment := func(day, kind string, isReturn bool) string {
					t.Helper()
					tx, err := s.ImportTransaction(ctx, TransactionInput{Date: *date(day), Description: "Fee", Amount: 12, Type: kind},
						&BankEntry{IsReturn: isReturn}, ImportKey{})
					if err != nil {
						t.Fatal(err)
					}
					return tx.ID
				}
				income, returned := payment("2024-06-01", "income", false), payment("2024-06-02", "expense", true)
				clearOutbox(t, conn)
				confirm := func(id string) error {
					_, err := s.ConfirmReconciliation(ctx, id, []Allocation{{FeeID: r.id, AmountCents: cents}})
					return err
				}
				for _, step := range []struct {
					name string
					do   func() error
				}{
					{"payment assigned", func() error { return confirm(income) }},
					{"payment returned", func() error { return confirm(returned) }},
					{"return taken back", func() error { _, err := s.ReopenReconciliation(ctx, returned); return err }},
					{"payment taken back", func() error { _, err := s.ReopenReconciliation(ctx, income); return err }},
				} {
					if err := step.do(); err != nil {
						t.Fatalf("%s: %v", step.name, err)
					}
					if got := r.stored(t, conn, "paid_date"); got.String != text {
						t.Errorf("%s: paid date = %+v, want %q", step.name, got, text)
					}
				}
				if ops := opsFor(readOutbox(t, conn), "member_fees"); len(ops) != 0 {
					t.Errorf("fee ops = %+v, want none", ops)
				}
			})
		}
	})
}

// A recorded maintenance moves an unreadable next date: its own date is new
// input the next one follows from.
func TestRecordMaintenanceReplacesUnreadableNextDue(t *testing.T) {
	forUnreadableDates(t, func(t *testing.T, text string) {
		s, conn := newTestStore(t)
		r := dateRows["item status"](t, s)
		r.set(t, conn, "next_due_date", text)
		if _, err := s.RecordMaintenance(context.Background(), r.id, MaintenanceInput{Date: *date("2024-06-01")}); err != nil {
			t.Fatal(err)
		}
		if got := r.stored(t, conn, "next_due_date"); got.String != "2024-07-01T00:00:00.000Z" {
			t.Errorf("next date = %+v", got)
		}
	})
}
