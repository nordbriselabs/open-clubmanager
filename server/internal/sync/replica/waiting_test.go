package replica

import (
	"database/sql"
	"errors"
	"maps"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// The tests of this file cover rows of a snapshot that have to wait for the row
// they refer to: what waits becomes part of the next snapshot of this device.

const bank = db.ScopeMembersBank

func bankRow(hlcStr string, set map[string]any) Change {
	return Change{T: "finance_transaction_bank", PK: map[string]any{"transaction_id": "m"}, Set: set, Clock: Clock{Epoch: 1, HLC: hlcStr, Device: devA}}
}

// transaction is the row bankRow refers to. It is in another scope.
func transaction() Change {
	return Change{T: "finance_transactions", PK: map[string]any{"id": "m"}, Clock: Clock{Epoch: 1, HLC: h1, Device: devA},
		Set: map[string]any{"id": "m", "date": "x", "description": "D", "amount_cents": int64(1), "type": "income", "created_at": "x"}}
}

// recode returns s as another device reads it.
func recode(t *testing.T, conn *sql.DB, s *Snapshot) (*Snapshot, error) {
	t.Helper()
	plain, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return DecodeSnapshot(ctx, conn, PurgeSchema, bank, plain)
}

// loadBank loads s, as another device reads it, into a new database.
func loadBank(t *testing.T, s *Snapshot) *sql.DB {
	t.Helper()
	conn := open(t)
	s, err := recode(t, conn, s)
	if err != nil {
		t.Fatalf("snapshot to load is not valid: %v", err)
	}
	before := encoded(t, s)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	a := NewApplier(ctx, tx)
	if err := a.Load(bank, s); err != nil {
		t.Fatal(err)
	}
	if err := a.Finish(); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if after := encoded(t, s); after != before {
		t.Errorf("Load changed the snapshot:\n%s\nwant\n%s", after, before)
	}
	return conn
}

func encoded(t *testing.T, s *Snapshot) string {
	t.Helper()
	plain, err := s.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return string(plain)
}

// bankState returns the state of members.bank without the values each device
// fills in itself.
func bankState(t *testing.T, conn *sql.DB) string {
	t.Helper()
	s := readScope(t, conn, bank)
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if err := dropLocalValues(ctx, tx, s); err != nil {
		t.Fatal(err)
	}
	return encoded(t, s)
}

func wantCounts(t *testing.T, conn *sql.DB, table string, rows, waiting int) {
	t.Helper()
	var r, w int
	if err := conn.QueryRow(`SELECT (SELECT COUNT(*) FROM `+table+`), (SELECT COUNT(*) FROM sync_pending)`).Scan(&r, &w); err != nil {
		t.Fatal(err)
	}
	if r != rows || w != waiting {
		t.Fatalf("%d rows of %s and %d waiting changes, want %d and %d", r, table, w, rows, waiting)
	}
}

// A device whose loaded row still waits can write a snapshot other devices
// accept, and once the missing row arrives, nothing but created_at differs.
func TestLoadWaitingRow(t *testing.T) {
	src := open(t)
	apply(t, src, transaction())
	// transaction_id, is_return and created_at get no clock.
	changes := []Change{bankRow(h1, map[string]any{"counterparty_iban": "DE1", "counterparty_name": "N1"}),
		bankRow(h2, map[string]any{"counterparty_name": "N2"})}
	applyIn(t, src, bank, changes...)
	first := readScope(t, src, bank)
	for _, c := range []string{"transaction_id", "is_return", "created_at"} {
		if cell, ok := first.Rows[0].Cells[c]; !ok || cell.Clock != (Clock{}) {
			t.Fatalf("%s is %+v, want a value without a clock", c, cell)
		}
	}

	dst := loadBank(t, first)
	wantCounts(t, dst, "finance_transaction_bank", 0, 1)
	second := readScope(t, dst, bank)
	if _, err := recode(t, dst, second); err != nil {
		t.Fatalf("snapshot of a device with a waiting row: %v", err)
	}
	// It equals the replay of its history, from either base.
	for name, base := range map[string]*Snapshot{"first": first, "empty": {}} {
		var after []Change
		if name == "empty" {
			after = changes
		}
		if diff, err := CompareReplay(ctx, bank, second, base, after); err != nil || diff != nil {
			t.Errorf("replay from the %s snapshot: %v, %v", name, diff, err)
		}
	}

	third := loadBank(t, second)
	want := bankState(t, src)
	for name, conn := range map[string]*sql.DB{"second": dst, "third": third} {
		applyIn(t, conn, bank, transaction())
		wantCounts(t, conn, "finance_transaction_bank", 1, 0)
		if got := bankState(t, conn); got != want {
			t.Errorf("%s device:\n%s\nwant\n%s", name, got, want)
		}
		var created string
		if err := conn.QueryRow(`SELECT created_at FROM finance_transaction_bank`).Scan(&created); err != nil || created == "" {
			t.Errorf("%s device: created_at %q, %v", name, created, err)
		}
	}
}

// A value without a clock that no insert fills in again is kept while its row
// waits. A snapshot with it stays invalid for every device, and CheckClocks says
// so until the row is there.
func TestLoadWaitingRowKeepsValueWithoutClock(t *testing.T) {
	src := open(t)
	apply(t, src, transaction())
	applyIn(t, src, bank, bankRow(h1, map[string]any{"counterparty_iban": "DE1", "counterparty_name": "N1", "is_return": int64(1)}))
	first := readScope(t, src, bank)
	for _, c := range []string{"counterparty_name", "is_return"} {
		cell := first.Rows[0].Cells[c]
		cell.Clock = Clock{}
		first.Rows[0].Cells[c] = cell
	}
	if err := first.CheckClocks(); err != nil {
		t.Fatalf("a row may hold values without a clock: %v", err)
	}

	dst := loadBank(t, first)
	wantCounts(t, dst, "finance_transaction_bank", 0, 1)
	waiting := readScope(t, dst, bank)
	set := waiting.Pending[0].Set
	if set["counterparty_name"] != "N1" || set["is_return"] != int64(1) {
		t.Errorf("waiting values %v", set)
	}
	if _, ok := set["created_at"]; ok {
		t.Errorf("created_at waits without a clock: %v", set)
	}
	if err := waiting.CheckClocks(); !errors.Is(err, ErrInvalidOp) {
		t.Errorf("CheckClocks: %v", err)
	}
	if _, err := recode(t, dst, waiting); !errors.Is(err, ErrInvalidOp) {
		t.Errorf("DecodeSnapshot: %v", err)
	}

	applyIn(t, dst, bank, transaction())
	wantCounts(t, dst, "finance_transaction_bank", 1, 0)
	after := readScope(t, dst, bank)
	if err := after.CheckClocks(); err != nil {
		t.Errorf("CheckClocks after the row arrived: %v", err)
	}
	got, want := after.Rows[0].Cells, first.Rows[0].Cells
	delete(got, "created_at")
	delete(want, "created_at")
	if !maps.Equal(got, want) {
		t.Errorf("row %v, want %v", got, want)
	}
}

// CheckClocks and DecodeSnapshot agree on a broken clock of a row as well.
func TestCheckClocksOfRows(t *testing.T) {
	src := open(t)
	apply(t, src, transaction())
	applyIn(t, src, bank, bankRow(h1, map[string]any{"counterparty_name": "N1"}))
	for name, clk := range map[string]Clock{
		"epoch":  {HLC: h1, Device: devA},
		"device": {Epoch: 1, HLC: h1, Device: "x"},
		"hlc":    {Epoch: 1, HLC: "x", Device: devA},
	} {
		s := readScope(t, src, bank)
		s.Rows[0].Cells["counterparty_name"] = Cell{V: "N1", Clock: clk}
		if err := s.CheckClocks(); !errors.Is(err, ErrInvalidOp) {
			t.Errorf("%s: CheckClocks: %v", name, err)
		}
		if _, err := recode(t, src, s); !errors.Is(err, ErrInvalidOp) {
			t.Errorf("%s: DecodeSnapshot: %v", name, err)
		}
	}
}

// A purged row that waits keeps its mark and the clock of the purge, and is
// purged as before once the missing row arrives.
func TestLoadWaitingPurgedRow(t *testing.T) {
	src := open(t)
	apply(t, src, insertMember("m", h1))
	mandate := func(hlcStr string, purge []string, set map[string]any) Change {
		return Change{T: "member_sepa_mandates", PK: map[string]any{"member_id": "m"}, Set: set, Purge: purge,
			Clock: Clock{Epoch: 1, HLC: hlcStr, Device: devA}}
	}
	applyIn(t, src, bank, mandate(h1, nil, map[string]any{"member_id": "m", "mandate_reference": "secret"}),
		mandate(h2, []string{PurgeAll}, map[string]any{"deleted_at": tombstone}))
	first := readScope(t, src, bank)
	mark := Clock{Epoch: 1, HLC: h2, Device: devA}
	if got, ok := first.Rows[0].PurgeMark(); !ok || got != mark {
		t.Fatalf("purge mark %+v, %v", got, ok)
	}

	dst := loadBank(t, first)
	wantCounts(t, dst, "member_sepa_mandates", 0, 1)
	waiting := readScope(t, dst, bank)
	ch := waiting.Pending[0]
	if !IsPurgeAll(ch.Purge) || ch.Clock != mark || ch.Clocks["deleted_at"] != mark || ch.Set["deleted_at"] != tombstone {
		t.Errorf("waiting purge %+v", ch)
	}
	if err := waiting.CheckClocks(); err != nil {
		t.Errorf("CheckClocks: %v", err)
	}

	applyIn(t, dst, bank, insertMember("m", h1))
	wantCounts(t, dst, "member_sepa_mandates", 1, 0)
	if got, want := bankState(t, dst), bankState(t, src); got != want {
		t.Errorf("state:\n%s\nwant\n%s", got, want)
	}
}
