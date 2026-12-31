package store

import (
	"context"
	"errors"
	"testing"
)

// yearOne is the paid date earlier versions stored for a payment whose
// booking date they could not read.
const yearOne = "0001-01-01T00:00:00.000Z"

// unusableBookingDates are stored booking dates that cannot become a paid
// date. The year 1 is what the app shows for a date it cannot read.
var unusableBookingDates = append([]string{"", "abc", yearOne}, unreadableDates...)

// spoil makes the booking date of the transaction assigned in step unreadable,
// as a change from another device made just now would.
func (f *paidFee) spoil(step, text string) {
	f.t.Helper()
	id := f.links[step]
	if _, err := f.s.UpdateTransaction(context.Background(), id,
		func(in *TransactionInput) { in.Date = *date("1999-01-01") }); err != nil {
		f.t.Fatal(err)
	}
	mustExec(f.t, f.conn, `UPDATE finance_transactions SET date = ? WHERE id = ?`, text, id)
}

func (f *paidFee) setAmount(amount float64) {
	f.t.Helper()
	f.edit(func(in *FeeInput) { in.Amount = amount })
}

// A payment whose booking date cannot be read is not assigned: nothing is
// saved or sent. It can be once the date of the transaction is corrected.
func TestConfirmRefusesUnreadableBookingDate(t *testing.T) {
	ctx := context.Background()
	for _, text := range unusableBookingDates {
		t.Run(text, func(t *testing.T) {
			f := newPaidFee(t, "")
			income := bankTransaction(t, f.s, "2024-06-01", false)
			if _, err := f.s.DismissReconciliation(ctx, income); err != nil {
				t.Fatal(err)
			}
			mustExec(t, f.conn, `UPDATE finance_transactions SET date = ? WHERE id = ?`, text, income)
			clearOutbox(t, f.conn)

			for _, cents := range []int64{500, 1200} {
				_, err := f.s.ConfirmReconciliation(ctx, income, []Allocation{{FeeID: f.r.id, AmountCents: cents}})
				if !errors.Is(err, ErrBookingDateUnreadable) {
					t.Errorf("assigning %d = %v, want %v", cents, err, ErrBookingDateUnreadable)
				}
			}
			f.want("the refused assignment", "")
			entry, err := f.s.reconciliationEntry(ctx, income)
			if err != nil {
				t.Fatal(err)
			}
			if len(entry.Payments) != 0 || entry.DismissedAt == nil || !entry.DateUnreadable {
				t.Errorf("entry = %+v, want it unchanged with an unreadable date", entry)
			}
			if sent := readOutbox(t, f.conn); len(sent) != 0 {
				t.Errorf("recorded changes = %+v, want none", sent)
			}
			if t.Failed() {
				return
			}

			if _, err := f.s.UpdateTransaction(ctx, income, func(in *TransactionInput) { in.Date = *date("2024-06-03") }); err != nil {
				t.Fatal(err)
			}
			assignFee(t, f.s, income, f.r.id, 1200)
			f.want("the corrected date", storedDay("2024-06-03"))
		})
	}
}

// The latest readable booking date counts, whatever text another payment has.
func TestSettleUsesLatestReadableBookingDate(t *testing.T) {
	const part, rest = "pay part on 2024-06-01", "pay rest on 2024-06-03"
	for _, text := range unusableBookingDates {
		t.Run(text, func(t *testing.T) {
			f := newPaidFee(t, "")
			f.do(part)
			f.spoil(part, text)
			f.do(rest)
			f.want("the last payment", storedDay("2024-06-03"))

			// A later one that is readable counts before the one assigned last.
			f = f.next("")
			f.setAmount(17)
			f.do(part)
			f.do("pay part on 2024-06-05")
			f.spoil(part, text)
			f.do(rest)
			f.want("the last of three payments", storedDay("2024-06-05"))
		})
	}
}

// A returned debit sets no paid date, so its own does not matter.
func TestReturnWithUnreadableBookingDate(t *testing.T) {
	for _, text := range unusableBookingDates {
		t.Run(text, func(t *testing.T) {
			f := newPaidFee(t, storedDay("2024-05-07"))
			returned := bankTransaction(t, f.s, "2024-06-01", true)
			mustExec(t, f.conn, `UPDATE finance_transactions SET date = ? WHERE id = ?`, text, returned)
			assignFee(t, f.s, returned, f.r.id, 1200)
			f.want("the return", "")
			if _, err := f.s.ReopenReconciliation(context.Background(), returned); err != nil {
				t.Fatal(err)
			}
			f.want("taking the return back", storedDay("2024-05-07"))
		})
	}
}

// If the payments left still cover the fee, but none has a readable date, the
// paid date stays as it is. It is not sent again either. Once the last payment
// is taken back too, the fee is open.
func TestUndoKeepsPaidDateWithoutReadableBookingDate(t *testing.T) {
	const part, rest, ret = "pay part on 2024-06-01", "pay rest on 2024-06-02", "return on 2024-06-04"
	day := storedDay("2024-06-02")
	forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
		for _, text := range unusableBookingDates {
			for _, tc := range []struct {
				name, removed, left string
				amount              float64
			}{
				{"earlier left", rest, part, 5},
				{"later left", part, rest, 7},
			} {
				t.Run(tc.name+" "+text, func(t *testing.T) {
					f := newPaidFee(t, "")
					f.do(part)
					f.do(rest)
					f.setAmount(tc.amount)
					f.spoil(tc.left, text)
					clearOutbox(t, f.conn)
					undo(f, tc.removed)
					f.want("taking one payment back", day)
					if ops := opsFor(readOutbox(t, f.conn), "member_fees"); len(ops) != 0 {
						t.Errorf("fee ops = %+v, want none", ops)
					}
					undo(f, tc.left)
					f.want("taking both payments back", "")
				})
			}

			t.Run("not covered "+text, func(t *testing.T) {
				f := newPaidFee(t, "")
				f.do(part)
				f.do(rest)
				f.spoil(part, text)
				undo(f, rest)
				f.want("taking the rest back", "")
			})

			// A later return remembers the paid date.
			t.Run("return after it "+text, func(t *testing.T) {
				f := newPaidFee(t, "")
				f.do(part)
				f.do(rest)
				f.do(ret)
				f.setAmount(7)
				f.spoil(rest, text)
				undo(f, part)
				f.want("taking the part payment back", "")
				undo(f, ret)
				f.want("taking the return back", day)
			})
		}
	})
}

// The year 1 an earlier version gave a fee came from the payments, so it goes
// with them.
func TestUndoClearsYearOneOfEarlierVersion(t *testing.T) {
	const all, part, rest = "pay all on 2024-06-01", "pay part on 2024-06-01", "pay rest on 2024-06-03"
	forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
		for _, text := range unreadableDates {
			for _, tc := range []struct{ steps, order []string }{
				{[]string{all}, []string{all}},
				{[]string{part, rest}, []string{rest, part}},
				{[]string{part, rest}, []string{part, rest}},
			} {
				t.Run(tc.order[0]+" "+text, func(t *testing.T) {
					f := newPaidFee(t, "")
					for _, step := range tc.steps {
						f.do(step)
					}
					mustExec(t, f.conn, `UPDATE finance_transactions SET date = ? WHERE id = ?`, text, f.links[tc.steps[0]])
					mustExec(t, f.conn, `UPDATE member_fees SET paid_date = ? WHERE id = ?`, yearOne, f.r.id)
					for _, step := range tc.order {
						undo(f, step)
						f.want("taking back "+step, "")
					}
				})
			}
		}
	})
}
