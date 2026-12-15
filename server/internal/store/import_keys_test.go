package store

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func importKeyCount(t *testing.T, conn *sql.DB, where string, args ...any) int {
	t.Helper()
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_import_keys WHERE `+where, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func importKeyed(t *testing.T, s *Store, key string) Transaction {
	t.Helper()
	tx, err := s.ImportTransaction(context.Background(), TransactionInput{
		Date: *date("2026-10-05"), Description: "Beitrag 2026", Amount: 180, Type: "income",
	}, nil, ImportKey{Key: key, Occurrence: 1})
	if err != nil {
		t.Fatal(err)
	}
	return tx
}

// Deleting an imported transaction removes its import key in the same
// transaction; the keys of other transactions stay.
func TestDeleteTransactionRemovesImportKey(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	a, b := importKeyed(t, s, "ka"), importKeyed(t, s, "kb")

	if err := s.DeleteTransaction(ctx, a.ID); err != nil {
		t.Fatal(err)
	}
	if n := importKeyCount(t, conn, `transaction_id = ?`, a.ID); n != 0 {
		t.Errorf("key of the deleted transaction: %d rows, want 0", n)
	}
	if n := importKeyCount(t, conn, `transaction_id = ?`, b.ID); n != 1 {
		t.Errorf("key of the other transaction: %d rows, want 1", n)
	}
	if err := s.DeleteTransaction(ctx, a.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("second delete: %v, want ErrNotFound", err)
	}
	if n := importKeyCount(t, conn, `1`); n != 1 {
		t.Errorf("keys after the failed delete = %d, want 1", n)
	}
}

// If the key cannot be removed, the transaction is not deleted either.
func TestDeleteTransactionKeyErrorRollsBack(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	a := importKeyed(t, s, "ka")
	if _, err := conn.Exec(`DROP TABLE finance_import_keys`); err != nil {
		t.Fatal(err)
	}
	if err := s.DeleteTransaction(ctx, a.ID); err == nil {
		t.Fatal("delete succeeded without the key table")
	}
	var live int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_transactions WHERE id = ? AND deleted_at IS NULL`, a.ID).Scan(&live); err != nil || live != 1 {
		t.Errorf("transaction live = %d (%v), want 1 after the failed delete", live, err)
	}
}

// Resetting the cash book removes all import keys; a failure to do so leaves
// the cash book as it was.
func TestResetFinanceRemovesImportKeys(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	importKeyed(t, s, "ka")
	importKeyed(t, s, "kb")
	// A key left behind by a transaction deleted elsewhere (e.g. by sync).
	if _, err := conn.Exec(`INSERT INTO finance_import_keys (transaction_id, import_key) VALUES ('gone', 'kc')`); err != nil {
		t.Fatal(err)
	}

	if _, n, err := s.ResetFinance(ctx); err != nil || n != 2 {
		t.Fatalf("ResetFinance = %d, %v; want 2 transactions", n, err)
	}
	if n := importKeyCount(t, conn, `1`); n != 0 {
		t.Errorf("import keys after reset = %d, want 0", n)
	}

	importKeyed(t, s, "kd")
	if _, err := conn.Exec(`DROP TABLE finance_import_keys`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ResetFinance(ctx); err == nil {
		t.Fatal("reset succeeded without the key table")
	}
	var live int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_transactions WHERE deleted_at IS NULL`).Scan(&live); err != nil || live != 1 {
		t.Errorf("live transactions = %d (%v), want 1 after the failed reset", live, err)
	}
}
