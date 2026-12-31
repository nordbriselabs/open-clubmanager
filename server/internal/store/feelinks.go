package store

import (
	"database/sql"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// feeLink is an assignment to a fee (member_fee_payments).
type feeLink struct {
	id          string
	transaction string
	cents       int64
	date        string // of the transaction, as stored
	// prior is the stored paid date the fee had before the assignment.
	prior *string
	// gone is set if the assignment is taken back or its transaction deleted.
	gone bool
	// made and dated are the clocks of the assignment and of the date of its
	// transaction.
	made, dated string
}

// feeLinks are the live assignments to a fee, oldest first.
type feeLinks struct {
	links []feeLink
	cents int64
	// remembered are the paid dates before all assignments to the fee, oldest
	// first, also of those that were taken back.
	remembered []rememberedDate
	// valued and settled are the clocks of the fee's amount and paid date.
	valued, settled string
	// paid is the stored paid date.
	paid *string
}

// rememberedDate is the prior paid date of an assignment, made at the clock
// made.
type rememberedDate struct {
	id, prior, made string
}

// loadFeeLinks reads the assignments to a live fee, taking those of
// transactionID as gone. It returns ErrNotFound if the fee is not live.
func loadFeeLinks(w *writer, feeID, transactionID string) (feeLinks, error) {
	const clock = `COALESCE((SELECT hlc FROM sync_field_clock WHERE tbl = '`
	var c feeLinks
	var paid sql.NullString
	err := w.QueryRowContext(w.ctx, `SELECT f.amount_cents, f.paid_date,
		`+clock+`member_fees' AND pk = json_object('id', f.id) AND col = 'amount_cents'), ''),
		`+clock+`member_fees' AND pk = json_object('id', f.id) AND col = 'paid_date'), '')
		FROM member_fees f WHERE f.id = ? AND f.deleted_at IS NULL`, feeID).Scan(&c.cents, &paid, &c.valued, &c.settled)
	if err != nil {
		return c, mapErr(err)
	}
	c.paid = nullStr(paid)
	rows, err := w.QueryContext(w.ctx, `SELECT p.id, p.transaction_id, p.amount_cents, p.prior_paid_date, t.date, t.deleted_at IS NOT NULL, p.deleted_at IS NOT NULL,
		`+clock+`member_fee_payments' AND pk = json_object('id', p.id) AND col = 'fee_id'), ''),
		`+clock+`finance_transactions' AND pk = json_object('id', t.id) AND col = 'date'), '')
		FROM member_fee_payments p JOIN finance_transactions t ON t.id = p.transaction_id
		WHERE p.fee_id = ? ORDER BY p.id`, feeID)
	if err != nil {
		return c, err
	}
	defer rows.Close()
	for rows.Next() {
		var l feeLink
		var prior sql.NullString
		var removed bool
		if err := rows.Scan(&l.id, &l.transaction, &l.cents, &prior, &l.date, &l.gone, &removed, &l.made, &l.dated); err != nil {
			return c, err
		}
		if prior.Valid {
			c.remembered = append(c.remembered, rememberedDate{l.id, prior.String, l.made})
		}
		if removed {
			continue
		}
		l.prior, l.gone = nullStr(prior), l.gone || l.transaction == transactionID
		c.links = append(c.links, l)
	}
	return c, rows.Err()
}

// paidAfter returns the paid date assignment i leaves when the fee had prior
// before it: none after a returned debit; after a payment the one it had, or
// the date of the last payment once those since the last return reach the
// amount. If they do, but no payment has a readable date, the fee is paid on a
// day nobody knows: the date is nil and known is false. With onlyLeft the
// assignments that are gone do not count.
func (c feeLinks) paidAfter(i int, prior *string, onlyLeft bool) (date *string, known bool) {
	if c.links[i].cents < 0 {
		return nil, true
	}
	if prior != nil {
		return prior, true
	}
	sum, last := c.payments(i, onlyLeft)
	if sum < c.cents {
		return nil, true
	}
	if last == "" {
		return nil, false
	}
	return &last, true
}

// payments returns the sum of the payments since the last return and the
// latest readable booking date of all payments as a paid date, "" for none, as
// of assignment i.
func (c feeLinks) payments(i int, onlyLeft bool) (sum int64, date string) {
	var last time.Time
	for _, l := range c.links[:i+1] {
		switch {
		case onlyLeft && l.gone:
		case l.cents < 0:
			sum = 0
		default:
			sum += l.cents
			if d, ok := bookingDate(l.date); ok && d.After(last) {
				last = d
			}
		}
	}
	if last.IsZero() {
		return sum, ""
	}
	return sum, db.FormatTime(last)
}

// bookingDate returns the day of a stored booking date and whether it can be
// read. The year 1, and with it the year 0, counts as unreadable: the app
// shows it for a date it cannot read (parseTime), and nothing was booked then.
func bookingDate(stored string) (time.Time, bool) {
	day := dateOnly(parseTime(stored))
	return day, day.Year() > 1
}

// lastLeft returns the last assignment that is not gone, or -1.
func (c feeLinks) lastLeft() int {
	for i := len(c.links) - 1; i >= 0; i-- {
		if !c.links[i].gone {
			return i
		}
	}
	return -1
}

// recordedAfter returns the paid date stored after assignment i: the one the
// next assignment remembers, or that of the fee.
func (c feeLinks) recordedAfter(i int) *string {
	if i+1 < len(c.links) {
		return c.links[i+1].prior
	}
	return c.paid
}

// yearOne reports whether paid is the year 1 that earlier versions gave a fee
// when the booking date of a payment, one up to assignment i, was unreadable.
func (c feeLinks) yearOne(i int, paid string) bool {
	if paid != db.FormatTime(time.Time{}) {
		return false
	}
	return slices.ContainsFunc(c.links[:i+1], func(l feeLink) bool {
		_, ok := bookingDate(l.date)
		return l.cents > 0 && !ok
	})
}

// setElsewhere reports whether paid, the paid date found after assignment i,
// does not come from the assignments up to i: somebody entered or cleared it,
// or a direct debit run was confirmed.
func (c feeLinks) setElsewhere(i int, paid *string) bool {
	l := c.links[i]
	left, _ := c.paidAfter(i, l.prior, false)
	switch {
	case left == nil && paid == nil, left != nil && paid != nil && *left == *paid:
		return false
	case paid == nil:
		// Payments that reach the amount do not always give a date: two
		// devices may have assigned them at the same time.
		return l.prior != nil
	case l.cents > 0 && l.prior == nil && readableDate(*paid):
		return !c.fromChangedPayment(i, *paid)
	}
	return true
}

// fromChangedPayment reports whether paid can be the date the payments up to
// assignment i gave the fee, although they give another one or none today
// because the amount of the fee or a booking date was changed since. The old
// amount and booking date are not stored, so in rare cases it takes a date
// from elsewhere for that of the payments (see
// TestUndoAfterChangedBookingDateLimits and TestUndoAfterChangedAmountLimits).
func (c feeLinks) fromChangedPayment(i int, paid string) bool {
	made := c.links[i].made
	from, to := c.written(i, paid)
	sum, date := c.payments(i, false)
	valued := c.valued > made
	// A changed amount does not change the date the payments gave.
	if valued && c.valued > from && paid == date {
		return true
	}
	// Payments that never reached the amount gave no date.
	if sum < c.cents && !valued {
		return false
	}
	if c.yearOne(i, paid) {
		return true
	}
	// The old booking date is not known. Only a paid date written before the
	// change can be it.
	for _, l := range c.links[:i+1] {
		if l.cents > 0 && l.dated > made && l.dated > to {
			return true
		}
	}
	return false
}

// written returns the earliest and the latest clock at which the paid date
// paid, found after assignment i, can have been written. That is the clock of
// the paid date, unless a later assignment remembers paid: then it is older,
// and taking the assignment back only wrote it again.
func (c feeLinks) written(i int, paid string) (from, to string) {
	for _, m := range c.remembered {
		if m.id > c.links[i].id && m.prior == paid {
			return c.links[i].made, m.made
		}
	}
	return c.settled, c.settled
}

// removePayments tombstones the live assignments of a transaction and gives
// their fees the paid date they would have without them. For that the paid
// date from before a removed assignment goes to the next later one as its
// prior_paid_date, so that it is not lost and the order of removing does not
// matter. A paid date from elsewhere (setElsewhere) stays as it is, and so does
// the current one if the payments left cover the fee, but none has a readable
// booking date.
func removePayments(w *writer, transactionID string) error {
	rows, err := w.QueryContext(w.ctx, `SELECT DISTINCT fee_id FROM member_fee_payments
		WHERE deleted_at IS NULL AND transaction_id = ? ORDER BY fee_id`, transactionID)
	if err != nil {
		return err
	}
	var fees []string
	for rows.Next() {
		var fee string
		if err := rows.Scan(&fee); err != nil {
			rows.Close()
			return err
		}
		fees = append(fees, fee)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for _, fee := range fees {
		if err := unlinkFee(w, fee, transactionID); err != nil && err != ErrNotFound {
			return err
		}
	}
	_, err = w.update("member_fee_payments", `deleted_at IS NULL AND transaction_id = ?`, []any{transactionID},
		row{"deleted_at": db.Now()})
	return err
}

// unlinkFee settles a fee without the assignments of transactionID
// (removePayments). It returns ErrNotFound if the fee is not live.
func unlinkFee(w *writer, feeID, transactionID string) error {
	c, err := loadFeeLinks(w, feeID, transactionID)
	if err != nil {
		return err
	}
	first := 0
	for c.links[first].transaction != transactionID {
		first++
	}
	// paid is the paid date without the removed assignments, as of link i.
	paid := c.links[first].prior
	for i, l := range c.links[first:] {
		i += first
		if i > first && c.setElsewhere(i-1, l.prior) {
			paid = l.prior
		}
		if l.gone {
			continue
		}
		if _, err := w.update("member_fee_payments", `id = ?`, []any{l.id}, row{"prior_paid_date": strArg(paid)}); err != nil {
			return err
		}
		var known bool
		if paid, known = c.paidAfter(i, paid, true); !known {
			paid = c.recordedAfter(i)
		}
	}
	if c.setElsewhere(len(c.links)-1, c.paid) {
		return nil
	}
	if last := c.lastLeft(); paid == nil && last >= 0 {
		// Also if the payments that still cover the fee are older than the
		// removed ones.
		if _, known := c.paidAfter(last, nil, true); !known {
			return nil
		}
	}
	return setPaidDate(w, feeID, strArg(paid))
}
