package replica

import (
	"context"
	"testing"
)

// What counts as a field clock that falls back in a rebuild (ADR 0015, section 4).
func TestHeldClocksFallBack(t *testing.T) {
	t.Parallel()
	clk := func(epoch uint64, hlc, device string) Clock { return Clock{Epoch: epoch, HLC: hlc, Device: device} }
	row := func(col string, c Clock) Row {
		return Row{T: "members", PK: map[string]any{"id": "m"}, Cells: map[string]Cell{col: {V: "v", Clock: c}}}
	}
	erased := Row{T: "members", PK: map[string]any{"id": "m"}, Purge: []string{PurgeAll},
		Cells: map[string]Cell{"deleted_at": {V: "2026-01-01T00:00:00.000Z", Clock: clk(1, "5", "a")}}}
	waiting := Change{T: "members", PK: map[string]any{"id": "m"}, Set: map[string]any{"first_name": "v"}, Clock: clk(1, "3", "a")}
	rows := func(r ...Row) *Snapshot { return &Snapshot{Rows: r} }
	for _, tc := range []struct {
		name          string
		before, after *Snapshot
		falls         string // the column, or ""
	}{
		{"the same", rows(row("first_name", clk(1, "3", "a"))), rows(row("first_name", clk(1, "3", "a"))), ""},
		{"newer", rows(row("first_name", clk(1, "3", "a"))), rows(row("first_name", clk(1, "4", "b"))), ""},
		{"older", rows(row("first_name", clk(1, "3", "a"))), rows(row("first_name", clk(1, "2", "b"))), "first_name"},
		{"without the row", rows(row("first_name", clk(1, "3", "a"))), rows(), "first_name"},
		{"without a clock", rows(row("first_name", Clock{})), rows(), ""},
		{"the same change under another epoch", rows(row("first_name", clk(2, "3", "a"))), rows(row("first_name", clk(1, "3", "a"))), ""},
		{"it waits now", rows(row("first_name", clk(1, "3", "a"))), &Snapshot{Pending: []Change{waiting}}, ""},
		{"it waited", &Snapshot{Pending: []Change{waiting}}, rows(), "first_name"},
		{"it waited and is in the row", &Snapshot{Pending: []Change{waiting}}, rows(row("first_name", clk(1, "3", "a"))), ""},
		{"absorbed by an erasure", rows(row("first_name", clk(1, "9", "a"))), rows(erased), ""},
		{"a column an erasure keeps", rows(row("created_at", clk(1, "3", "a"))), rows(erased), "created_at"},
		{"the erasure is gone", rows(erased), rows(row("first_name", clk(1, "9", "a"))), PurgeAll},
		{"a column this version does not know", rows(row("unknown", clk(1, "3", "a"))), rows(), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, err := openScratch(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			tx, err := conn.Begin()
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			before, after := NewHeldClocks(), NewHeldClocks()
			before.AddState(tc.before, nil)
			after.AddState(tc.after, nil)
			diff, err := before.FallsBack(context.Background(), tx, after)
			if err != nil {
				t.Fatal(err)
			}
			if got := ""; diff != nil {
				if got = diff.Column; got != tc.falls {
					t.Errorf("%q falls back, want %q", got, tc.falls)
				}
			} else if tc.falls != "" {
				t.Errorf("nothing falls back, want %q", tc.falls)
			}
		})
	}
}
