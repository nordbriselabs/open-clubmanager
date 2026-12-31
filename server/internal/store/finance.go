package store

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// ErrFeeHasPayments is returned when the paid date of a fee would be cleared
// although the payments assigned to it cover it in full: it would be listed as
// open with nothing left to pay.
var ErrFeeHasPayments = errors.New("fee is covered by assigned payments")

// Transaction is a cash book entry (scope finance).
type Transaction struct {
	ID          string
	Date        time.Time
	Description string
	Amount      float64
	Type        string // "income" | "expense"
	Category    *string
	Notes       *string
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// TransactionInput holds the writable fields of a transaction.
type TransactionInput struct {
	Date        time.Time
	Description string
	Amount      float64
	Type        string
	Category    *string
	Notes       *string
}

// Fee is a membership fee owed by a member (scope finance).
type Fee struct {
	ID       string
	Member   MemberSummary
	Amount   float64
	DueDate  time.Time
	PaidDate *time.Time
	// PaidDateUnreadable is set when a paid date is stored that cannot be
	// read: the fee counts as paid, PaidDate is nil.
	PaidDateUnreadable bool
	Description        *string
	Year               int
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// FeeInput holds the writable fields of a fee.
type FeeInput struct {
	MemberID    string
	Amount      float64
	DueDate     time.Time
	PaidDate    *time.Time
	Description *string
	Year        int
}

const transactionSelect = `SELECT id, date, description, amount_cents, type, category, notes, created_at, updated_at
FROM finance_transactions WHERE deleted_at IS NULL`

func scanTransaction(row scanner) (Transaction, error) {
	var t Transaction
	var date, createdAt, updatedAt string
	var cents int64
	var category, notes sql.NullString
	if err := row.Scan(&t.ID, &date, &t.Description, &cents, &t.Type, &category, &notes, &createdAt, &updatedAt); err != nil {
		return t, mapErr(err)
	}
	t.Date, t.CreatedAt, t.UpdatedAt = parseTime(date), parseTime(createdAt), parseTime(updatedAt)
	t.Amount = db.FromCents(cents)
	t.Category, t.Notes = nullStr(category), nullStr(notes)
	return t, nil
}

// ListTransactions returns all live transactions, newest first.
func (s *Store) ListTransactions(ctx context.Context) ([]Transaction, error) {
	rows, err := s.db.QueryContext(ctx, transactionSelect+` ORDER BY date DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Transaction{}
	for rows.Next() {
		t, err := scanTransaction(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, t)
	}
	return result, rows.Err()
}

// GetTransaction returns a live transaction.
func (s *Store) GetTransaction(ctx context.Context, id string) (Transaction, error) {
	return scanTransaction(s.db.QueryRowContext(ctx, transactionSelect+` AND id = ?`, id))
}

// CreateTransaction inserts a transaction.
func (s *Store) CreateTransaction(ctx context.Context, in TransactionInput) (Transaction, error) {
	if err := checkDates(in.dates()...); err != nil {
		return Transaction{}, err
	}
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		values := transactionColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("finance_transactions", values)
	})
	if err != nil {
		return Transaction{}, err
	}
	return s.GetTransaction(ctx, id)
}

// UpdateTransaction changes a live transaction. change gets the stored fields,
// read in the transaction that writes them, so a field it leaves alone keeps
// its value; it must not use the store. The year 1 as date keeps the stored one
// (dropStandIn).
func (s *Store) UpdateTransaction(ctx context.Context, id string, change func(in *TransactionInput)) (Transaction, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := scanTransaction(w.QueryRowContext(ctx, transactionSelect+` AND id = ?`, id))
		if err != nil {
			return err
		}
		in := TransactionInput{
			Date: stored.Date, Description: stored.Description, Amount: stored.Amount, Type: stored.Type,
			Category: stored.Category, Notes: stored.Notes,
		}
		change(&in)
		if err := checkDates(in.dates()...); err != nil {
			return err
		}
		set := transactionColumns(in)
		dropStandIn(set, "date", in.Date)
		return affected(w.update("finance_transactions", `id = ? AND deleted_at IS NULL`, []any{id}, set))
	})
	if err != nil {
		return Transaction{}, err
	}
	return s.GetTransaction(ctx, id)
}

func (in TransactionInput) dates() []dateInput {
	return []dateInput{{"date", &in.Date}}
}

func transactionColumns(in TransactionInput) row {
	return row{
		"date": db.FormatTime(in.Date), "description": in.Description, "amount_cents": db.ToCents(in.Amount),
		"type": in.Type, "category": strArg(in.Category), "notes": strArg(in.Notes),
	}
}

// DeleteTransaction tombstones a transaction. Fees it was assigned to are
// settled again without it. Its CAMT.053 import key (finance_import_keys) is
// removed, so that no key outlives the transaction it was imported as.
func (s *Store) DeleteTransaction(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		if err := affected(w.update("finance_transactions", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()})); err != nil {
			return err
		}
		if _, err := w.ExecContext(ctx, `DELETE FROM finance_import_keys WHERE transaction_id = ?`, id); err != nil {
			return err
		}
		return removePayments(w, id)
	})
}

const feeSelect = `SELECT f.id, f.amount_cents, f.due_date, f.paid_date, f.description, f.year, f.created_at, f.updated_at,
       m.id, m.number, m.first_name, m.last_name
FROM member_fees f
JOIN members m ON m.id = f.member_id
WHERE f.deleted_at IS NULL`

func scanFee(row scanner) (Fee, error) {
	var f Fee
	var cents int64
	var dueDate, createdAt, updatedAt string
	var paidDate, description sql.NullString
	err := row.Scan(&f.ID, &cents, &dueDate, &paidDate, &description, &f.Year, &createdAt, &updatedAt,
		&f.Member.ID, &f.Member.Number, &f.Member.FirstName, &f.Member.LastName)
	if err != nil {
		return f, mapErr(err)
	}
	f.Amount = db.FromCents(cents)
	f.DueDate, f.CreatedAt, f.UpdatedAt = parseTime(dueDate), parseTime(createdAt), parseTime(updatedAt)
	f.PaidDate, f.PaidDateUnreadable, f.Description = nullTime(paidDate), unreadableDate(paidDate), nullStr(description)
	return f, nil
}

// ListFees returns all live fees, newest year first.
func (s *Store) ListFees(ctx context.Context) ([]Fee, error) {
	rows, err := s.db.QueryContext(ctx, feeSelect+` ORDER BY f.year DESC, f.due_date DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Fee{}
	for rows.Next() {
		f, err := scanFee(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, f)
	}
	return result, rows.Err()
}

// GetFee returns a live fee.
func (s *Store) GetFee(ctx context.Context, id string) (Fee, error) {
	return scanFee(s.db.QueryRowContext(ctx, feeSelect+` AND f.id = ?`, id))
}

// CreateFee inserts a fee for a live member.
func (s *Store) CreateFee(ctx context.Context, in FeeInput) (Fee, error) {
	if err := checkDates(in.dates()...); err != nil {
		return Fee{}, err
	}
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := requireLiveMember(ctx, w.Tx, in.MemberID); err != nil {
			return err
		}
		values := feeColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("member_fees", values)
	})
	if err != nil {
		return Fee{}, err
	}
	return s.GetFee(ctx, id)
}

// UpdateFee changes a live fee. change gets the stored fields, read in the
// transaction that writes them, so a field it leaves alone keeps its value; it
// must not use the store. The year 1 as due date keeps the stored one
// (dropStandIn), no paid date keeps one that cannot be read
// (keepUnreadableDates). Clearing the paid date of a fee that assigned payments
// cover in full returns ErrFeeHasPayments and saves nothing.
func (s *Store) UpdateFee(ctx context.Context, id string, change func(in *FeeInput)) (Fee, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := scanFee(w.QueryRowContext(ctx, feeSelect+` AND f.id = ?`, id))
		if err != nil {
			return err
		}
		in := FeeInput{
			MemberID: stored.Member.ID, Amount: stored.Amount, DueDate: stored.DueDate, PaidDate: stored.PaidDate,
			Description: stored.Description, Year: stored.Year,
		}
		change(&in)
		if err := checkDates(in.dates()...); err != nil {
			return err
		}
		if err := requireLiveMember(ctx, w.Tx, in.MemberID); err != nil {
			return err
		}
		set := feeColumns(in)
		dropStandIn(set, "due_date", in.DueDate)
		if err := keepStoredDates(w, "member_fees", "id", id, set, "paid_date"); err != nil {
			return err
		}
		if set["paid_date"] == nil {
			if err := requireNotCovered(w, id, db.ToCents(in.Amount)); err != nil {
				return err
			}
		}
		return affected(w.update("member_fees", `id = ? AND deleted_at IS NULL`, []any{id}, set))
	})
	if err != nil {
		return Fee{}, err
	}
	return s.GetFee(ctx, id)
}

// requireNotCovered returns ErrFeeHasPayments for a live fee with a paid date
// if the payments assigned since its last returned debit reach cents, the
// amount it is about to be saved with. A partial payment is no obstacle: only
// the rest is then collected or assigned.
func requireNotCovered(w *writer, feeID string, cents int64) error {
	var settled bool
	var paid int64
	err := w.QueryRowContext(w.ctx, `SELECT f.paid_date IS NOT NULL, `+paidSinceReturnSQL+`
		FROM member_fees f WHERE f.id = ? AND f.deleted_at IS NULL`, feeID).Scan(&settled, &paid)
	if err != nil {
		return mapErr(err)
	}
	if settled && paid > 0 && paid >= cents {
		return ErrFeeHasPayments
	}
	return nil
}

func (in FeeInput) dates() []dateInput {
	return []dateInput{{"dueDate", &in.DueDate}, {"paidDate", in.PaidDate}}
}

func feeColumns(in FeeInput) row {
	return row{
		"member_id": in.MemberID, "amount_cents": db.ToCents(in.Amount), "due_date": db.FormatTime(in.DueDate),
		"paid_date": timeArg(in.PaidDate), "description": strArg(in.Description), "year": in.Year,
	}
}

// DeleteFee tombstones a fee and the payments assigned to it. A period
// charged by it can be charged again.
func (s *Store) DeleteFee(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		tombstone := row{"deleted_at": db.Now()}
		if err := affected(w.update("member_fees", `id = ? AND deleted_at IS NULL`, []any{id}, tombstone)); err != nil {
			return err
		}
		if _, err := w.update("member_fee_payments", `fee_id = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
			return err
		}
		_, err := w.update("fee_charges", `fee_id = ? AND deleted_at IS NULL`, []any{id}, tombstone)
		return err
	})
}

// ResetFinance tombstones all live fees, billing runs, transactions and
// payment assignments and reports how many fees and transactions were
// removed. Fee models and the members' assignments stay. All CAMT.053 import
// keys are removed with the transactions.
func (s *Store) ResetFinance(ctx context.Context) (fees, transactions int, err error) {
	err = s.inWriteTx(ctx, func(w *writer) error {
		tombstone := row{"deleted_at": db.Now()}
		var err error
		if fees, err = w.update("member_fees", `deleted_at IS NULL`, nil, tombstone); err != nil {
			return err
		}
		for _, table := range []string{"fee_charges", "fee_runs", "member_fee_payments"} {
			if _, err := w.update(table, `deleted_at IS NULL`, nil, tombstone); err != nil {
				return err
			}
		}
		if transactions, err = w.update("finance_transactions", `deleted_at IS NULL`, nil, tombstone); err != nil {
			return err
		}
		_, err = w.ExecContext(ctx, `DELETE FROM finance_import_keys`)
		return err
	})
	return fees, transactions, err
}

// requireLiveMember returns ErrInvalidReference unless id names a live member.
func requireLiveMember(ctx context.Context, tx *sql.Tx, id string) error {
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM members WHERE id = ? AND deleted_at IS NULL`, id).Scan(&one)
	if err == sql.ErrNoRows {
		return ErrInvalidReference
	}
	return err
}
