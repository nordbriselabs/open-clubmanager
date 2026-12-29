package store

import (
	"context"
	"database/sql"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// paidFee is a fee of 12 with bank transactions assigned to it, as the user
// works on it.
type paidFee struct {
	t     *testing.T
	s     *Store
	conn  *sql.DB
	r     dateRow
	links map[string]string // step to transaction
	// payment is the transaction of the last payment.
	payment string
}

// newPaidFee creates a fee whose stored paid date is text, or none for "".
func newPaidFee(t *testing.T, text string) *paidFee {
	t.Helper()
	s, conn := newTestStore(t)
	f := &paidFee{t: t, s: s, conn: conn, r: dateRows["fee"](t, s), links: map[string]string{}}
	mustExec(t, conn, `UPDATE member_fees SET paid_date = NULLIF(?, '') WHERE id = ?`, text, f.r.id)
	return f
}

// next creates another fee like f in the same store, with the stored paid date
// text, or none for "".
func (f *paidFee) next(text string) *paidFee {
	f.t.Helper()
	ctx := context.Background()
	fee, err := f.s.GetFee(ctx, f.r.id)
	if err != nil {
		f.t.Fatal(err)
	}
	created, err := f.s.CreateFee(ctx, FeeInput{MemberID: fee.Member.ID, Amount: fee.Amount, DueDate: fee.DueDate, Year: fee.Year})
	if err != nil {
		f.t.Fatal(err)
	}
	n := *f
	n.r.id, n.links = created.ID, map[string]string{}
	mustExec(f.t, f.conn, `UPDATE member_fees SET paid_date = NULLIF(?, '') WHERE id = ?`, text, created.ID)
	return &n
}

// do runs one step: "return", "pay part", "pay rest" and "pay all" assign a
// transaction of the given day, "confirm run" collects the rest by direct
// debit, "book payment" moves the last payment to another day, the others
// change the fee by hand.
func (f *paidFee) do(step string) {
	f.t.Helper()
	what, day, _ := strings.Cut(step, " on ")
	cents := map[string]int64{"return": 1200, "pay part": 500, "pay rest": 700, "pay all": 1200}
	switch what {
	case "return", "pay part", "pay rest", "pay all":
		id := bankTransaction(f.t, f.s, day, what == "return")
		assignFee(f.t, f.s, id, f.r.id, cents[what])
		f.links[step] = id
		if what != "return" {
			f.payment = id
		}
	case "confirm run":
		f.confirmRun(day)
	case "book payment":
		if _, err := f.s.UpdateTransaction(context.Background(), f.payment,
			TransactionInput{Date: *date(day), Description: "Fee", Amount: 12, Type: "income"}); err != nil {
			f.t.Fatal(err)
		}
	case "raise amount":
		f.edit(func(in *FeeInput) { in.Amount = 15 })
	case "lower amount":
		f.edit(func(in *FeeInput) { in.Amount = 10 })
	case "raise amount and enter paid date":
		f.edit(func(in *FeeInput) { in.Amount, in.PaidDate = 15, date(day) })
	case "enter paid date":
		f.edit(func(in *FeeInput) { in.PaidDate = date(day) })
	case "clear paid date":
		f.edit(func(in *FeeInput) { in.PaidDate = nil })
	default:
		f.t.Fatalf("unknown step %q", step)
	}
}

func (f *paidFee) edit(change func(in *FeeInput)) {
	f.t.Helper()
	fee, err := f.s.GetFee(context.Background(), f.r.id)
	if err != nil {
		f.t.Fatal(err)
	}
	in := FeeInput{MemberID: fee.Member.ID, Amount: fee.Amount, DueDate: fee.DueDate, PaidDate: fee.PaidDate, Year: fee.Year}
	change(&in)
	if _, err := f.s.UpdateFee(context.Background(), f.r.id, in); err != nil {
		f.t.Fatal(err)
	}
}

// want checks the stored paid date; "" is none.
func (f *paidFee) want(when, text string) {
	f.t.Helper()
	if got := f.r.stored(f.t, f.conn, "paid_date"); got.String != text || got.Valid != (text != "") {
		f.t.Errorf("paid date after %s = %+v, want %q", when, got, text)
	}
}

func storedDay(day string) string { return day + "T00:00:00.000Z" }

// paidDates are stored paid dates, readable and not.
var paidDates = append([]string{storedDay("2024-05-07")}, unreadableDates...)

// undoWays are the two ways to take an assignment back.
var undoWays = map[string]func(s *Store, transaction string) error{
	"undone": func(s *Store, id string) error {
		_, err := s.ReopenReconciliation(context.Background(), id)
		return err
	},
	"deleted": func(s *Store, id string) error { return s.DeleteTransaction(context.Background(), id) },
}

func forUndoWays(t *testing.T, fn func(t *testing.T, undo func(f *paidFee, step string))) {
	for name, way := range undoWays {
		t.Run(name, func(t *testing.T) {
			fn(t, func(f *paidFee, step string) {
				f.t.Helper()
				if err := way(f.s, f.links[step]); err != nil {
					f.t.Fatal(err)
				}
			})
		})
	}
}

// Taking a returned debit back restores the paid date from before it, also
// when payments were assigned since (#833).
func TestUndoReturnAfterLaterPayments(t *testing.T) {
	const ret = "return on 2024-06-01"
	for _, later := range [][]string{
		{"pay part on 2024-06-02"},
		{"pay all on 2024-06-02"},
		{"pay part on 2024-06-02", "pay rest on 2024-06-03"},
	} {
		t.Run(strings.Join(later, " then "), func(t *testing.T) {
			forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
				for _, text := range paidDates {
					f := newPaidFee(t, text)
					f.do(ret)
					for _, step := range later {
						f.do(step)
					}
					undo(f, ret)
					f.want("taking the return back", text)
					wantFeePaid(t, f.s, "return taken back", true)
					for _, step := range later {
						undo(f, step)
						f.want("taking back "+step, text)
					}
				}
			})
		})
	}
}

// Whatever order assignments are taken back in, the fee ends up with the date
// it had without them: the one from before, or the last one entered by hand.
func TestUndoOrderDoesNotMatter(t *testing.T) {
	const (
		return1 = "return on 2024-06-01"
		part    = "pay part on 2024-06-02"
		all     = "pay all on 2024-06-02"
		rest    = "pay rest on 2024-06-03"
		return2 = "return on 2024-06-03"
		byHand  = "enter paid date on 2024-07-01"
		return3 = "return on 2024-07-02"
	)
	for _, steps := range [][]string{
		{return1, part},
		{return1, all},
		{return1, part, rest},
		{return1, all, return2},
		{return1, all, return2, "pay part on 2024-06-04"},
		{return1, all, return2, "pay all on 2024-06-04"},
		{return1, part, byHand},
		{return1, all, byHand},
		{return1, byHand, return3},
		{return1, byHand, return3, "pay all on 2024-07-03"},
	} {
		t.Run(strings.Join(steps, " then "), func(t *testing.T) {
			forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
				links := slices.DeleteFunc(slices.Clone(steps), func(s string) bool { return s == byHand })
				first := newPaidFee(t, "")
				for _, text := range paidDates {
					want := text
					if len(links) < len(steps) {
						want = storedDay("2024-07-01")
					}
					for _, order := range permutations(links) {
						f := first.next(text)
						for _, step := range steps {
							f.do(step)
						}
						for _, step := range order {
							undo(f, step)
						}
						f.want(fmt.Sprintf("taking back %q", order), want)
					}
				}
			})
		})
	}
}

func permutations(items []string) [][]string {
	if len(items) < 2 {
		return [][]string{items}
	}
	var out [][]string
	for i, first := range items {
		for _, rest := range permutations(slices.Delete(slices.Clone(items), i, i+1)) {
			out = append(out, append([]string{first}, rest...))
		}
	}
	return out
}

// A fee that was open before its assignments is open again without them, in
// whatever order they are taken back.
func TestUndoOnFeeOpenBefore(t *testing.T) {
	const all, ret = "pay all on 2024-06-01", "return on 2024-06-02"
	for _, steps := range [][]string{
		{all},
		{"pay part on 2024-06-01", "pay rest on 2024-06-02"},
		{all, ret},
		{all, ret, "pay part on 2024-06-03"},
		{all, ret, "pay all on 2024-06-03"},
	} {
		t.Run(strings.Join(steps, " then "), func(t *testing.T) {
			forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
				first := newPaidFee(t, "")
				for _, order := range permutations(steps) {
					f := first.next("")
					for _, step := range steps {
						f.do(step)
					}
					for _, step := range order {
						undo(f, step)
					}
					f.want(fmt.Sprintf("taking back %q", order), "")
				}
			})
		})
	}
}

// A paid date entered by hand after an assignment stays when the assignment is
// taken back (#833), also one on the day of the payment.
func TestUndoKeepsPaidDateEnteredByHand(t *testing.T) {
	const ret, day = "return on 2024-06-01", "2024-07-01"
	for _, tc := range []struct{ before, assigned, entered string }{
		{storedDay("2024-05-07"), ret, day},
		{unreadableDates[0], ret, day},
		{unreadableDates[1], ret, day},
		{"", "pay part on 2024-06-01", day},
		{"", "pay part on 2024-06-01", "2024-06-01"},
		{"", "pay all on 2024-06-01", day},
	} {
		t.Run(tc.before+" "+tc.assigned+" then "+tc.entered, func(t *testing.T) {
			forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
				f := newPaidFee(t, tc.before)
				f.do(tc.assigned)
				f.do("enter paid date on " + tc.entered)
				clearOutbox(t, f.conn)
				undo(f, tc.assigned)
				f.want("taking the assignment back", storedDay(tc.entered))
				if ops := opsFor(readOutbox(t, f.conn), "member_fees"); len(ops) != 0 {
					t.Errorf("fee ops = %+v, want none", ops)
				}
			})
		})
	}
}

// The date a payment gave a fee goes with the payment, also when the amount of
// the fee or the date of the transaction was changed since: it was not entered
// by hand.
func TestUndoPaymentAfterChangedAmountOrBookingDate(t *testing.T) {
	const pay = "pay all on 2024-06-01"
	for name, change := range map[string]func(f *paidFee){
		"amount": func(f *paidFee) { f.edit(func(in *FeeInput) { in.Amount = 15 }) },
		"booking date": func(f *paidFee) {
			if _, err := f.s.UpdateTransaction(context.Background(), f.links[pay],
				TransactionInput{Date: *date("2024-06-05"), Description: "Fee", Amount: 12, Type: "income"}); err != nil {
				f.t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
				f := newPaidFee(t, "")
				f.do(pay)
				change(f)
				f.want("the change", storedDay("2024-06-01"))
				undo(f, pay)
				f.want("taking the payment back", "")
			})
		})
	}
}

// A paid date somebody cleared after it came back is not brought back a second
// time by taking back a payment.
func TestUndoPaymentAfterClearedPaidDate(t *testing.T) {
	forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
		f := newPaidFee(t, paidDates[0])
		f.do("return on 2024-06-01")
		f.do("pay part on 2024-06-02")
		undo(f, "return on 2024-06-01")
		f.do("clear paid date")
		undo(f, "pay part on 2024-06-02")
		f.want("taking the payment back", "")
	})
}

// A transaction assigned to several fees restores each of them.
func TestUndoReturnOfSeveralFees(t *testing.T) {
	ctx := context.Background()
	f := newPaidFee(t, unreadableDates[0])
	fee, err := f.s.GetFee(ctx, f.r.id)
	if err != nil {
		t.Fatal(err)
	}
	other, err := f.s.CreateFee(ctx, FeeInput{MemberID: fee.Member.ID, Amount: 12, DueDate: fee.DueDate, PaidDate: date("2024-05-08"), Year: 2025})
	if err != nil {
		t.Fatal(err)
	}
	both := []Allocation{
		{FeeID: f.r.id, AmountCents: 600},
		{FeeID: other.ID, AmountCents: 600},
	}
	returned, paid := bankTransaction(t, f.s, "2024-06-01", true), bankTransaction(t, f.s, "2024-06-02", false)
	for _, id := range []string{returned, paid} {
		if _, err := f.s.ConfirmReconciliation(ctx, id, both); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.s.ReopenReconciliation(ctx, returned); err != nil {
		t.Fatal(err)
	}
	f.want("taking the return back", unreadableDates[0])
	if got, err := f.s.GetFee(ctx, other.ID); err != nil || got.PaidDate == nil || !got.PaidDate.Equal(*date("2024-05-08")) {
		t.Errorf("other fee = %+v, %v", got.PaidDate, err)
	}
}
