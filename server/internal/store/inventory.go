package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Item is a piece of club inventory.
type Item struct {
	ID            string
	Name          string
	Description   *string
	SerialNumber  *string
	Category      string
	Quantity      int
	Location      string
	PurchaseDate  *time.Time
	PurchasePrice *float64
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// ItemInput holds the writable fields of an item.
type ItemInput struct {
	Name          string
	Description   *string
	SerialNumber  *string
	Category      string
	Quantity      int
	Location      string
	PurchaseDate  *time.Time
	PurchasePrice *float64
}

// Loan records an item lent to a member.
type Loan struct {
	ID         string
	ItemID     string
	MemberID   string
	LoanedAt   time.Time
	DueDate    *time.Time
	ReturnedAt *time.Time
	Notes      string
	CreatedAt  time.Time
}

// LoanInput holds the writable fields of a loan.
type LoanInput struct {
	ItemID     string
	MemberID   string
	LoanedAt   time.Time
	DueDate    *time.Time
	ReturnedAt *time.Time
	Notes      string
}

const itemSelect = `SELECT id, name, description, serial_number, category, quantity, location, purchase_date,
       purchase_price_cents, created_at, updated_at
FROM inventory_items WHERE deleted_at IS NULL`

func scanItem(row scanner) (Item, error) {
	var it Item
	var description, serial, purchaseDate sql.NullString
	var price sql.NullInt64
	var createdAt, updatedAt string
	err := row.Scan(&it.ID, &it.Name, &description, &serial, &it.Category, &it.Quantity, &it.Location, &purchaseDate,
		&price, &createdAt, &updatedAt)
	if err != nil {
		return it, mapErr(err)
	}
	it.Description, it.SerialNumber = nullStr(description), nullStr(serial)
	it.PurchaseDate, it.PurchasePrice = nullTime(purchaseDate), nullAmount(price)
	it.CreatedAt, it.UpdatedAt = parseTime(createdAt), parseTime(updatedAt)
	return it, nil
}

// ListItems returns all live items ordered by name.
func (s *Store) ListItems(ctx context.Context) ([]Item, error) {
	rows, err := s.db.QueryContext(ctx, itemSelect+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Item{}
	for rows.Next() {
		it, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, it)
	}
	return result, rows.Err()
}

// GetItem returns a live item.
func (s *Store) GetItem(ctx context.Context, id string) (Item, error) {
	return scanItem(s.db.QueryRowContext(ctx, itemSelect+` AND id = ?`, id))
}

// CreateItem inserts an item.
func (s *Store) CreateItem(ctx context.Context, in ItemInput) (Item, error) {
	if err := checkDates(in.dates()...); err != nil {
		return Item{}, err
	}
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		values := itemColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("inventory_items", values)
	})
	if err != nil {
		return Item{}, err
	}
	return s.GetItem(ctx, id)
}

// UpdateItem changes a live item. change gets the stored fields, read in the
// transaction that writes them, so a field it leaves alone keeps its value; it
// must not use the store. No purchase date keeps one that cannot be read
// (keepUnreadableDates).
func (s *Store) UpdateItem(ctx context.Context, id string, change func(in *ItemInput)) (Item, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := scanItem(w.QueryRowContext(ctx, itemSelect+` AND id = ?`, id))
		if err != nil {
			return err
		}
		in := ItemInput{
			Name: stored.Name, Description: stored.Description, SerialNumber: stored.SerialNumber,
			Category: stored.Category, Quantity: stored.Quantity, Location: stored.Location,
			PurchaseDate: stored.PurchaseDate, PurchasePrice: stored.PurchasePrice,
		}
		change(&in)
		if err := checkDates(in.dates()...); err != nil {
			return err
		}
		set := itemColumns(in)
		if err := keepStoredDates(w, "inventory_items", "id", id, set, "purchase_date"); err != nil {
			return err
		}
		return affected(w.update("inventory_items", `id = ? AND deleted_at IS NULL`, []any{id}, set))
	})
	if err != nil {
		return Item{}, err
	}
	return s.GetItem(ctx, id)
}

func (in ItemInput) dates() []dateInput {
	return []dateInput{{"purchaseDate", in.PurchaseDate}}
}

func itemColumns(in ItemInput) row {
	return row{
		"name": in.Name, "description": strArg(in.Description), "serial_number": strArg(in.SerialNumber),
		"category": in.Category, "quantity": in.Quantity, "location": in.Location,
		"purchase_date": timeArg(in.PurchaseDate), "purchase_price_cents": centsArg(in.PurchasePrice),
	}
}

// DeleteItem tombstones an item with its loans, status and maintenance history.
func (s *Store) DeleteItem(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		tombstone := row{"deleted_at": db.Now()}
		if err := affected(w.update("inventory_items", `id = ? AND deleted_at IS NULL`, []any{id}, tombstone)); err != nil {
			return err
		}
		for _, table := range []string{"inventory_loans", "inventory_item_status", "inventory_maintenance"} {
			if _, err := w.update(table, `item_id = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
				return err
			}
		}
		return nil
	})
}

const loanSelect = `SELECT id, item_id, member_id, loaned_at, due_date, returned_at, notes, created_at
FROM inventory_loans WHERE deleted_at IS NULL`

func scanLoan(row scanner) (Loan, error) {
	var l Loan
	var loanedAt, createdAt string
	var dueDate, returnedAt sql.NullString
	if err := row.Scan(&l.ID, &l.ItemID, &l.MemberID, &loanedAt, &dueDate, &returnedAt, &l.Notes, &createdAt); err != nil {
		return l, mapErr(err)
	}
	l.LoanedAt, l.CreatedAt = parseTime(loanedAt), parseTime(createdAt)
	l.DueDate, l.ReturnedAt = nullTime(dueDate), nullTime(returnedAt)
	return l, nil
}

// ListLoans returns all live loans, open ones first, newest first.
func (s *Store) ListLoans(ctx context.Context) ([]Loan, error) {
	rows, err := s.db.QueryContext(ctx, loanSelect+` ORDER BY returned_at IS NOT NULL, loaned_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Loan{}
	for rows.Next() {
		l, err := scanLoan(rows)
		if err != nil {
			return nil, err
		}
		result = append(result, l)
	}
	return result, rows.Err()
}

// GetLoan returns a live loan.
func (s *Store) GetLoan(ctx context.Context, id string) (Loan, error) {
	return scanLoan(s.db.QueryRowContext(ctx, loanSelect+` AND id = ?`, id))
}

// CreateLoan inserts a loan of a live, ready item to a live member.
func (s *Store) CreateLoan(ctx context.Context, in LoanInput) (Loan, error) {
	if err := checkDates(in.dates()...); err != nil {
		return Loan{}, err
	}
	id := db.NewID()
	err := s.inWriteTx(ctx, func(w *writer) error {
		if err := requireLiveLoanRefs(ctx, w.Tx, in); err != nil {
			return err
		}
		if err := requireReadyItem(w, in.ItemID); err != nil {
			return err
		}
		values := loanColumns(in)
		values["id"], values["created_at"] = id, db.Now()
		return w.insert("inventory_loans", values)
	})
	if err != nil {
		return Loan{}, err
	}
	return s.GetLoan(ctx, id)
}

// UpdateLoan changes a live loan. change gets the stored fields, read in the
// transaction that writes them, so a field it leaves alone keeps its value; it
// must not use the store. An open loan can only be moved to an item that is
// ready; returning a damaged item works. The year 1 as loan date keeps the
// stored one (dropStandIn), no due or return date keeps one that cannot be read
// (keepUnreadableDates).
func (s *Store) UpdateLoan(ctx context.Context, id string, change func(in *LoanInput)) (Loan, error) {
	err := s.inWriteTx(ctx, func(w *writer) error {
		stored, err := scanLoan(w.QueryRowContext(ctx, loanSelect+` AND id = ?`, id))
		if err != nil {
			return err
		}
		in := LoanInput{
			ItemID: stored.ItemID, MemberID: stored.MemberID, LoanedAt: stored.LoanedAt,
			DueDate: stored.DueDate, ReturnedAt: stored.ReturnedAt, Notes: stored.Notes,
		}
		change(&in)
		if err := checkDates(in.dates()...); err != nil {
			return err
		}
		if err := requireLiveLoanRefs(ctx, w.Tx, in); err != nil {
			return err
		}
		if stored.ItemID != in.ItemID && in.ReturnedAt == nil {
			if err := requireReadyItem(w, in.ItemID); err != nil {
				return err
			}
		}
		set := loanColumns(in)
		dropStandIn(set, "loaned_at", in.LoanedAt)
		if err := keepStoredDates(w, "inventory_loans", "id", id, set, "due_date", "returned_at"); err != nil {
			return err
		}
		return affected(w.update("inventory_loans", `id = ? AND deleted_at IS NULL`, []any{id}, set))
	})
	if err != nil {
		return Loan{}, err
	}
	return s.GetLoan(ctx, id)
}

func (in LoanInput) dates() []dateInput {
	return []dateInput{{"loanedAt", &in.LoanedAt}, {"dueDate", in.DueDate}, {"returnedAt", in.ReturnedAt}}
}

func loanColumns(in LoanInput) row {
	return row{
		"item_id": in.ItemID, "member_id": in.MemberID, "loaned_at": db.FormatTime(in.LoanedAt),
		"due_date": timeArg(in.DueDate), "returned_at": timeArg(in.ReturnedAt), "notes": in.Notes,
	}
}

// DeleteLoan tombstones a loan.
func (s *Store) DeleteLoan(ctx context.Context, id string) error {
	return s.inWriteTx(ctx, func(w *writer) error {
		return affected(w.update("inventory_loans", `id = ? AND deleted_at IS NULL`, []any{id}, row{"deleted_at": db.Now()}))
	})
}

func requireLiveLoanRefs(ctx context.Context, tx *sql.Tx, in LoanInput) error {
	if err := requireLiveMember(ctx, tx, in.MemberID); err != nil {
		return err
	}
	var one int
	err := tx.QueryRowContext(ctx, `SELECT 1 FROM inventory_items WHERE id = ? AND deleted_at IS NULL`, in.ItemID).Scan(&one)
	if err == sql.ErrNoRows {
		return ErrInvalidReference
	}
	return err
}
