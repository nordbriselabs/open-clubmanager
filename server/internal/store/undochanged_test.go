package store

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// setUpCreditor is a change for SetSEPACreditor that fills in all mandatory fields.
func setUpCreditor(c *SEPACreditor) error {
	c.Name, c.CreditorID, c.IBAN = "Club", "DE98ZZZ09999999999", ibanOther
	return nil
}

// confirmRun collects what is still due on the fee in a direct debit run and
// confirms it as paid on day.
func (f *paidFee) confirmRun(day string) {
	f.t.Helper()
	ctx := context.Background()
	fee, err := f.s.GetFee(ctx, f.r.id)
	if err != nil {
		f.t.Fatal(err)
	}
	m := fee.Member
	if _, err := f.s.UpdateMember(ctx, m.ID, MemberInput{Number: m.Number, FirstName: m.FirstName, LastName: m.LastName,
		Bank: MemberBank{IBAN: ptr(ibanShared), SEPAMandateDate: date("2024-01-01")}}); err != nil {
		f.t.Fatal(err)
	}
	if err := f.s.SetMandateReference(ctx, m.ID, ptr("M-1")); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.SetSEPACreditor(ctx, setUpCreditor); err != nil {
		f.t.Fatal(err)
	}
	run, err := f.s.CreateSEPARun(ctx, SEPARunInput{CollectionDate: *date(day), FeeIDs: []string{f.r.id}})
	if err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.s.ConfirmSEPARun(ctx, run.ID, *date(day)); err != nil {
		f.t.Fatal(err)
	}
}

// wantInAnyOrder runs steps on a fee with the stored paid date before ("" for
// none), takes its assignments back in every order and checks the paid date
// that is left.
func wantInAnyOrder(t *testing.T, before string, steps []string, want string) {
	t.Run(before+" "+strings.Join(steps, " then "), func(t *testing.T) {
		links := slices.DeleteFunc(slices.Clone(steps), func(s string) bool {
			return !strings.HasPrefix(s, "pay ") && !strings.HasPrefix(s, "return ")
		})
		forUndoWays(t, func(t *testing.T, undo func(f *paidFee, step string)) {
			for _, order := range permutations(links) {
				f := newPaidFee(t, before)
				for _, step := range steps {
					f.do(step)
				}
				for _, step := range order {
					undo(f, step)
				}
				f.want(fmt.Sprintf("taking back %q", order), want)
			}
		})
	})
}

// A paid date entered by hand or set by a direct debit run stays when an
// earlier assignment is taken back, also when the amount of the fee or the
// booking date of the payment was changed. The exceptions are in
// TestUndoAfterChangedBookingDateLimits and TestUndoAfterChangedAmountLimits.
func TestUndoKeepsLaterPaidDateAfterChanges(t *testing.T) {
	const (
		ret    = "return on 2024-06-01"
		all    = "pay all on 2024-06-02"
		part   = "pay part on 2024-06-02"
		run    = "confirm run on 2024-07-01"
		byHand = "enter paid date on 2024-07-01"
		both   = "raise amount and enter paid date on 2024-07-01"
		book   = "book payment on 2024-06-05"
		again  = "return on 2024-07-02"
	)
	before, later := storedDay("2024-05-07"), storedDay("2024-07-01")
	for _, tc := range []struct {
		before string
		steps  []string
	}{
		{"", []string{part, run}},
		{before, []string{ret, run}},
		{before, []string{ret, part, run}},
		{before, []string{ret, all, both}},
		{before, []string{ret, all, "raise amount", byHand}},
		{before, []string{ret, all, byHand, "raise amount"}},
		{"", []string{all, both}},
		{"", []string{all, "raise amount", byHand}},
		{"", []string{all, byHand, "raise amount"}},
		{"", []string{all, book, byHand}},
		{"", []string{all, book, both}},
		{"", []string{all, book, byHand, "raise amount"}},
		{"", []string{all, "raise amount", book, byHand}},
		{"", []string{part, "lower amount", run}},
		{"", []string{part, run, "lower amount"}},
		{"", []string{part, book, run}},
		{"", []string{part, run, book}},
		// The return remembers the date.
		{"", []string{all, "raise amount", byHand, again}},
		{"", []string{all, byHand, "raise amount", again}},
		{"", []string{all, book, byHand, again}},
	} {
		wantInAnyOrder(t, tc.before, tc.steps, later)
	}
	// Also a date entered for the day of the payment after the amount changed.
	wantInAnyOrder(t, "", []string{part, "raise amount", "enter paid date on 2024-06-02"}, storedDay("2024-06-02"))
}

// The date of a payment is still known as such after a return that followed it
// was taken back: that writes the date again, but nobody entered it.
func TestUndoChangedPaymentAndReturn(t *testing.T) {
	const all, ret = "pay all on 2024-06-01", "return on 2024-06-03"
	for _, steps := range [][]string{
		{all, "raise amount", ret},
		{all, ret, "raise amount"},
		{all, ret, "book payment on 2024-06-05"},
	} {
		wantInAnyOrder(t, "", steps, "")
	}
}

// The limits of telling dates apart once the booking date of a payment was
// changed: a date entered by hand or set by a direct debit run before the
// change goes with the payment. For a part payment that is so only if the
// amount of the fee was changed too, because the old amount is not stored.
// The date of the payment stays if a return was assigned after the change.
func TestUndoAfterChangedBookingDateLimits(t *testing.T) {
	const (
		all   = "pay all on 2024-06-01"
		part  = "pay part on 2024-06-01"
		raise = "raise amount"
		book  = "book payment on 2024-06-05"
	)
	for _, set := range []string{"enter paid date on 2024-07-01", "confirm run on 2024-07-01"} {
		wantInAnyOrder(t, "", []string{part, set, raise, book}, "")
		wantInAnyOrder(t, "", []string{part, set, book, raise}, "")
		wantInAnyOrder(t, "", []string{part, set, book}, storedDay("2024-07-01"))
	}
	wantInAnyOrder(t, "", []string{all, "enter paid date on 2024-07-01", book}, "")
	wantInAnyOrder(t, "", []string{all, book, "return on 2024-07-03"}, storedDay("2024-06-01"))
}

// The limits of telling dates apart once only the amount of the fee was
// changed: a date entered by hand for the very day of a part payment goes with
// the payment if the amount was changed after it, or if the amount was changed
// before it but a return was assigned after it.
func TestUndoAfterChangedAmountLimits(t *testing.T) {
	const part, sameDay = "pay part on 2024-06-01", "enter paid date on 2024-06-01"
	wantInAnyOrder(t, "", []string{part, sameDay, "raise amount"}, "")
	wantInAnyOrder(t, "", []string{part, "raise amount", sameDay, "return on 2024-07-03"}, "")
}
