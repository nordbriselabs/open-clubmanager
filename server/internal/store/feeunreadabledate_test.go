package store

import (
	"context"
	"database/sql"
	"errors"
	"reflect"
	"testing"
)

// wantFeePaid checks every place that tells paid from open fees: each has to
// count the only fee of the store as paid, or each as open.
func wantFeePaid(t *testing.T, s *Store, step string, want bool) {
	t.Helper()
	ctx := context.Background()
	check := func(place string, paid bool, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		if paid != want {
			t.Errorf("%s: %s: fee paid = %v, want %v", step, place, paid, want)
		}
	}
	fees, err := s.ListFees(ctx)
	check("fee list", len(fees) == 1 && (fees[0].PaidDate != nil || fees[0].PaidDateUnreadable), err)
	reconcilable, err := s.ReconcileFees(ctx)
	check("reconciliation", len(reconcilable) == 1 && !reconcilable[0].Open(), err)
	check("paid amount", len(reconcilable) == 1 && reconcilable[0].PaidCents == reconcilable[0].AmountCents, nil)
	candidates, err := s.SEPACandidates(ctx)
	check("direct debit", len(candidates) == 0, err)
	recipients, err := s.MailRecipients(ctx, RecipientFilter{Status: StatusAll, FeeOpen: true})
	check("recipients", len(recipients) == 0, err)
	counts, err := s.Counts(ctx)
	check("dashboard", counts.PaidFees == 1, err)
}

// bankTransaction imports a transaction of 12, the amount of the fee of
// dateRows.
func bankTransaction(t *testing.T, s *Store, day string, isReturn bool) string {
	t.Helper()
	kind := "income"
	if isReturn {
		kind = "expense"
	}
	tx, err := s.ImportTransaction(context.Background(), TransactionInput{Date: *date(day), Description: "Fee", Amount: 12, Type: kind},
		&BankEntry{IsReturn: isReturn}, ImportKey{})
	if err != nil {
		t.Fatal(err)
	}
	return tx.ID
}

func assignFee(t *testing.T, s *Store, transaction, fee string, cents int64) {
	t.Helper()
	if _, err := s.ConfirmReconciliation(context.Background(), transaction, []Allocation{{FeeID: fee, AmountCents: cents}}); err != nil {
		t.Fatal(err)
	}
}

// A paid date the app cannot read counts as paid everywhere. It is marked as
// unreadable and comes without a made-up date.
func TestUnreadablePaidDateCountsAsPaid(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name             string
		stored           any
		paid, unreadable bool
	}{
		{"none", nil, false, false},
		{"readable", "2024-05-07T00:00:00.000Z", true, false},
		{"text", unreadableDates[0], true, true},
		{"after 9999", unreadableDates[1], true, true},
		{"empty text", "", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, conn := newTestStore(t)
			r := dateRows["fee"](t, s)
			income := bankTransaction(t, s, "2024-06-01", false)
			mustExec(t, conn, `UPDATE member_fees SET paid_date = ? WHERE id = ?`, tc.stored, r.id)

			wantFeePaid(t, s, "stored", tc.paid)
			fee, err := s.GetFee(ctx, r.id)
			if err != nil {
				t.Fatal(err)
			}
			fees, err := s.ReconcileFees(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if fee.PaidDateUnreadable != tc.unreadable || fees[0].PaidDateUnreadable != tc.unreadable {
				t.Errorf("unreadable = %v and %v, want %v", fee.PaidDateUnreadable, fees[0].PaidDateUnreadable, tc.unreadable)
			}
			if readable := tc.paid && !tc.unreadable; (fee.PaidDate != nil) != readable || (fees[0].PaidDate != nil) != readable {
				t.Errorf("paid date = %v and %v, want one: %v", fee.PaidDate, fees[0].PaidDate, readable)
			}

			_, err = s.ConfirmReconciliation(ctx, income, []Allocation{{FeeID: r.id, AmountCents: 1200}})
			var invalid *AllocationError
			if refused := errors.As(err, &invalid); refused != tc.paid || (!refused && err != nil) {
				t.Errorf("assigning a payment = %v, want it refused: %v", err, tc.paid)
			}
		})
	}
}

// A returned debit opens a fee also when its paid date cannot be read. Undoing
// it, or deleting its transaction, restores the stored text.
func TestReturnReopensFeeWithUnreadablePaidDate(t *testing.T) {
	ctx := context.Background()
	for name, undo := range map[string]func(s *Store, id string) error{
		"undone":  func(s *Store, id string) error { _, err := s.ReopenReconciliation(ctx, id); return err },
		"deleted": func(s *Store, id string) error { return s.DeleteTransaction(ctx, id) },
	} {
		for size, cents := range map[string]int64{"part": 500, "all": 1200} {
			t.Run(name+" "+size, func(t *testing.T) {
				forUnreadableDates(t, func(t *testing.T, text string) {
					s, conn := newTestStore(t)
					r := dateRows["fee"](t, s)
					r.set(t, conn, "paid_date", text)
					returned := bankTransaction(t, s, "2024-06-02", true)
					clearOutbox(t, conn)

					assignFee(t, s, returned, r.id, cents)
					if got := r.stored(t, conn, "paid_date"); got.Valid {
						t.Errorf("paid date after the return = %+v, want none", got)
					}
					wantFeePaid(t, s, "returned", false)

					if err := undo(s, returned); err != nil {
						t.Fatal(err)
					}
					if got := r.stored(t, conn, "paid_date"); got.String != text {
						t.Errorf("paid date after undoing the return = %+v, want %q", got, text)
					}
					wantFeePaid(t, s, "return taken back", true)

					var sent []any
					for _, e := range opsFor(readOutbox(t, conn), "member_fees") {
						sent = append(sent, e.op.Set["paid_date"])
					}
					if want := []any{nil, text}; !reflect.DeepEqual(sent, want) {
						t.Errorf("sent paid dates = %v, want %v", sent, want)
					}
				})
			})
		}
	}
}

// Taking an assignment back does not clear a paid date the app cannot read
// that came from another device after the assignment, nor one that an earlier
// version left in place without remembering it.
func TestReconciliationKeepsUnreadablePaidDate(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		// assign links transactions to the fee and returns the one to undo.
		assign func(t *testing.T, s *Store, conn *sql.DB, fee string) string
	}{
		{"payment", func(t *testing.T, s *Store, _ *sql.DB, fee string) string {
			income := bankTransaction(t, s, "2024-06-01", false)
			assignFee(t, s, income, fee, 1200)
			return income
		}},
		{"first of two payments", func(t *testing.T, s *Store, _ *sql.DB, fee string) string {
			first := bankTransaction(t, s, "2024-06-01", false)
			assignFee(t, s, first, fee, 500)
			assignFee(t, s, bankTransaction(t, s, "2024-06-02", false), fee, 700)
			return first
		}},
		{"payment before a return", func(t *testing.T, s *Store, _ *sql.DB, fee string) string {
			income := bankTransaction(t, s, "2024-06-01", false)
			assignFee(t, s, income, fee, 1200)
			assignFee(t, s, bankTransaction(t, s, "2024-06-02", true), fee, 1200)
			return income
		}},
		{"return of an earlier version", func(t *testing.T, s *Store, conn *sql.DB, fee string) string {
			mustExec(t, conn, `UPDATE member_fees SET paid_date = '2024-05-07T00:00:00.000Z' WHERE id = ?`, fee)
			returned := bankTransaction(t, s, "2024-06-02", true)
			assignFee(t, s, returned, fee, 1200)
			mustExec(t, conn, `UPDATE member_fee_payments SET prior_paid_date = NULL`)
			return returned
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			forUnreadableDates(t, func(t *testing.T, text string) {
				s, conn := newTestStore(t)
				r := dateRows["fee"](t, s)
				mustExec(t, conn, `UPDATE member_fees SET paid_date = NULL WHERE id = ?`, r.id)
				undo := tc.assign(t, s, conn, r.id)
				r.set(t, conn, "paid_date", text)
				clearOutbox(t, conn)
				if _, err := s.ReopenReconciliation(ctx, undo); err != nil {
					t.Fatal(err)
				}
				if got := r.stored(t, conn, "paid_date"); got.String != text {
					t.Errorf("paid date = %+v, want %q", got, text)
				}
				if ops := opsFor(readOutbox(t, conn), "member_fees"); len(ops) != 0 {
					t.Errorf("fee ops = %+v, want none", ops)
				}
			})
		})
	}
}
