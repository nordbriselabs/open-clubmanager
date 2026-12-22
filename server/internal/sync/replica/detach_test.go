package replica

import (
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// A row whose referenced row is gone waits with its values and clocks, and
// comes back unchanged once the referenced row does. A column with a default
// that no change wrote (created_at here) gets its default again and leaves no
// clock behind.
func TestDetachOrphans(t *testing.T) {
	conn := open(t)
	m := Change{T: "finance_transactions", PK: map[string]any{"id": "m"}, Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0001", Device: devA},
		Set: map[string]any{"id": "m", "date": "x", "description": "D", "amount_cents": int64(1), "type": "income", "created_at": "x"}}
	apply(t, conn, m)
	bank := db.ScopeMembersBank
	inTx := func(fn func(tx *sql.Tx) error) {
		t.Helper()
		tx, err := conn.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`PRAGMA defer_foreign_keys = ON`); err != nil {
			t.Fatal(err)
		}
		if err := fn(tx); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	query := func(q string) string {
		t.Helper()
		var out string
		if err := conn.QueryRow(q).Scan(&out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	details := func(hlc, dev string, set map[string]any) Change {
		return Change{T: "finance_transaction_bank", PK: map[string]any{"transaction_id": "m"}, Set: set, Clock: Clock{Epoch: 1, HLC: hlc, Device: dev}}
	}
	apply(t, conn, details("0000019a1b2c-0002", devA, map[string]any{"transaction_id": "m", "counterparty_iban": "DE1", "counterparty_name": "N1"}),
		details("0000019a1b2c-0003", devB, map[string]any{"counterparty_name": "N2"}))
	const values = `SELECT counterparty_iban || ',' || counterparty_name || ',' || is_return || ',' || updated_at || ',' || (created_at != '') FROM finance_transaction_bank`
	const clocks = `SELECT COALESCE(group_concat(x), '') FROM (SELECT col || clock_epoch || hlc || device_id AS x FROM sync_field_clock WHERE tbl = 'finance_transaction_bank' ORDER BY col)`
	wantValues, wantClocks := query(values), query(clocks)

	inTx(func(tx *sql.Tx) error {
		if _, err := tx.Exec(`DELETE FROM finance_transactions`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM sync_field_clock WHERE tbl = 'finance_transactions'`); err != nil {
			return err
		}
		return DetachOrphans(ctx, tx)
	})
	if got := query(`SELECT (SELECT COUNT(*) FROM finance_transaction_bank) || ',' || (SELECT COUNT(*) FROM sync_field_clock) || ',' || (SELECT COUNT(*) FROM sync_pending WHERE scope = 'members.bank')`); got != "0,0,1" {
		t.Fatalf("rows, clocks, waiting changes: %s, want 0,0,1", got)
	}
	// What waits is part of a snapshot, which admits valid clocks only.
	inTx(func(tx *sql.Tx) error {
		s, err := ReadState(ctx, tx, bank)
		if err != nil {
			return err
		}
		plain, err := s.Encode()
		if err != nil {
			return err
		}
		_, err = DecodeSnapshot(ctx, tx, PurgeSchema, bank, plain)
		return err
	})

	apply(t, conn, m)
	inTx(func(tx *sql.Tx) error {
		a := NewApplier(ctx, tx)
		if n, err := a.RetryPending([]db.Scope{bank}); err != nil || n != 0 {
			t.Errorf("%d changes still wait, %v", n, err)
		}
		return a.Finish()
	})
	if got := query(values); got != wantValues {
		t.Errorf("values %s, want %s", got, wantValues)
	}
	if got := query(clocks); got != wantClocks {
		t.Errorf("clocks %s, want %s", got, wantClocks)
	}
}
