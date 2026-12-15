package db

import (
	"context"
	"database/sql"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/pressly/goose/v3"
)

// TestFinanceImportKeysMigration checks that the migration adding the import
// keys of the CAMT.053 import leaves existing transactions and their bank data
// unchanged, gives them no key, and that keys survive a hard delete and
// reinsert of their transaction (sync rebuild).
func TestFinanceImportKeysMigration(t *testing.T) {
	ctx := context.Background()
	conn, err := sql.Open("sqlite", filepath.Join(t.TempDir(), "club.db")+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	t.Cleanup(func() { conn.Close() })
	migrations, _ := fs.Sub(embedMigrations, "migrations")
	provider, err := goose.NewProvider(goose.DialectSQLite3, conn, migrations)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 18); err != nil {
		t.Fatal(err)
	}
	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	mustExec(`INSERT INTO finance_transactions (id, date, description, amount_cents, type, updated_at)
		VALUES ('t1', '2026-10-05T00:00:00.000Z', 'Beitrag 2026', 18000, 'income', '2026-10-06T00:00:00.000Z')`)
	mustExec(`INSERT INTO finance_transaction_bank (transaction_id, counterparty_iban, updated_at)
		VALUES ('t1', 'DE12500105170648489890', '2026-10-06T00:00:00.000Z')`)

	if _, err := provider.UpTo(ctx, 19); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	var date, desc, typ, updated, iban, bankUpdated string
	var cents int64
	if err := conn.QueryRow(`SELECT t.date, t.description, t.amount_cents, t.type, t.updated_at, b.counterparty_iban, b.updated_at
		FROM finance_transactions t JOIN finance_transaction_bank b ON b.transaction_id = t.id WHERE t.id = 't1'`).
		Scan(&date, &desc, &cents, &typ, &updated, &iban, &bankUpdated); err != nil {
		t.Fatalf("existing transaction: %v", err)
	}
	if date != "2026-10-05T00:00:00.000Z" || desc != "Beitrag 2026" || cents != 18000 || typ != "income" ||
		updated != "2026-10-06T00:00:00.000Z" || iban != "DE12500105170648489890" || bankUpdated != "2026-10-06T00:00:00.000Z" {
		t.Errorf("existing transaction changed: %s %s %d %s %s %s %s", date, desc, cents, typ, updated, iban, bankUpdated)
	}
	var keys int
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_import_keys`).Scan(&keys); err != nil || keys != 0 {
		t.Errorf("import keys after the migration = %d (%v), want 0", keys, err)
	}

	// The same key may occur on several transactions.
	mustExec(`INSERT INTO finance_transactions (id, date, description, amount_cents, type) VALUES ('t2', '2026-10-05', 'x', 1, 'income')`)
	mustExec(`INSERT INTO finance_import_keys (transaction_id, import_key) VALUES ('t1', 'k'), ('t2', 'k')`)
	// No foreign key: the sync engine's rebuild deletes and reinserts
	// transactions with the same ids, and their keys must survive that.
	mustExec(`DELETE FROM finance_transactions WHERE id = 't2'`)
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_import_keys`).Scan(&keys); err != nil || keys != 2 {
		t.Errorf("import keys after deleting a transaction = %d (%v), want 2 (no cascade)", keys, err)
	}
	mustExec(`INSERT INTO finance_transactions (id, date, description, amount_cents, type) VALUES ('t2', '2026-10-05', 'x', 1, 'income')`)
	var keyOfT2 string
	if err := conn.QueryRow(`SELECT import_key FROM finance_import_keys WHERE transaction_id = 't2'`).Scan(&keyOfT2); err != nil || keyOfT2 != "k" {
		t.Errorf("key of the reinserted transaction = %q (%v), want k", keyOfT2, err)
	}

	if _, err := provider.DownTo(ctx, 18); err != nil {
		t.Fatalf("down: %v", err)
	}
	if err := conn.QueryRow(`SELECT COUNT(*) FROM finance_transactions WHERE id = 't1'`).Scan(&keys); err != nil || keys != 1 {
		t.Errorf("transaction after down = %d (%v), want 1", keys, err)
	}
}
