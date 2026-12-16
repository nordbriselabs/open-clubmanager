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

// A transaction deleted on another device arrives through sync as a
// tombstone, without DeleteTransaction running here, and leaves its import
// key behind. The next import removes such keys and the ones of transactions
// that no longer exist at all; keys of live transactions stay. This holds for
// an import without key too (device without bank permission, no reference).
func TestImportTransactionRemovesOrphanedImportKeys(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	live, synced := importKeyed(t, s, "ka"), importKeyed(t, s, "kb")
	if _, err := conn.Exec(`UPDATE finance_transactions SET deleted_at = '2026-11-01T00:00:00.000Z' WHERE id = ?`, synced.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO finance_import_keys (transaction_id, import_key) VALUES ('gone', 'kc')`); err != nil {
		t.Fatal(err)
	}

	tx, err := s.ImportTransaction(ctx, TransactionInput{
		Date: *date("2026-10-06"), Description: "Spende", Amount: 20, Type: "income",
	}, nil, ImportKey{})
	if err != nil {
		t.Fatal(err)
	}
	if n := importKeyCount(t, conn, `transaction_id IN (?, 'gone')`, synced.ID); n != 0 {
		t.Errorf("orphaned keys after the import = %d, want 0", n)
	}
	if n := importKeyCount(t, conn, `transaction_id = ?`, live.ID); n != 1 {
		t.Errorf("key of the live transaction: %d rows, want 1", n)
	}
	if n := importKeyCount(t, conn, `transaction_id = ?`, tx.ID); n != 0 {
		t.Errorf("import without key stored %d keys, want 0", n)
	}
}

// If the orphaned keys cannot be removed, the entry is not imported either.
func TestImportTransactionOrphanCleanupErrorRollsBack(t *testing.T) {
	ctx := context.Background()
	s, conn := newTestStore(t)
	if _, err := conn.Exec(`CREATE TRIGGER fail_key_delete BEFORE DELETE ON finance_import_keys
		BEGIN SELECT RAISE(ABORT, 'delete refused'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := conn.Exec(`INSERT INTO finance_import_keys (transaction_id, import_key) VALUES ('gone', 'kc')`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.ImportTransaction(ctx, TransactionInput{
		Date: *date("2026-10-06"), Description: "Spende", Amount: 20, Type: "income",
	}, nil, ImportKey{Key: "kd", Occurrence: 1}); err == nil {
		t.Fatal("import succeeded although the orphaned keys could not be removed")
	}
	var n int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_transactions`).Scan(&n); err != nil || n != 0 {
		t.Errorf("transactions = %d (%v), want 0 after the failed import", n, err)
	}
	if n := importKeyCount(t, conn, `1`); n != 1 {
		t.Errorf("import keys = %d, want the 1 orphan left after the failed import", n)
	}
}
