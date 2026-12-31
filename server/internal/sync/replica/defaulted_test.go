package replica

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// A new row may arrive without a NOT NULL column that has an SQL default
// (§13.3 step 3): it gets the default without a field clock, so a value
// another device chose wins even if it is older. That holds for both orders of
// arrival, and when the row came from a snapshot.
func TestApplyRowWithoutDefaultedColumn(t *testing.T) {
	item := Change{T: "inventory_items", PK: map[string]any{"id": "i"}, Clock: Clock{Epoch: 1, HLC: "0000019a1b2c-0001", Device: devA},
		Set: map[string]any{"id": "i", "name": "Boat", "category": "Water", "quantity": int64(1), "location": "Shed"}}
	status := func(hlcStr, dev string, set map[string]any) Change {
		set["item_id"] = "i"
		return Change{T: "inventory_item_status", PK: map[string]any{"item_id": "i"}, Set: set, Clock: Clock{Epoch: 1, HLC: hlcStr, Device: dev}}
	}
	damaged := status("0000019a1b2c-0002", devA, map[string]any{"condition": "damaged"})
	interval := status("0000019a1b2c-0003", devB, map[string]any{"interval_months": int64(12)})

	for _, tc := range []struct {
		name     string
		before   []Change // applied before the snapshot
		after    []Change // applied to the database that loaded it
		want     string
		wantLate string
	}{
		{"default only", []Change{item, interval}, nil, "ready", "ready"},
		{"default first", []Change{item, interval, damaged}, nil, "damaged", "damaged"},
		{"default last", []Change{item, damaged, interval}, nil, "damaged", "damaged"},
		{"snapshot between", []Change{item, interval}, []Change{damaged}, "ready", "damaged"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := open(t), open(t)
			apply(t, src, tc.before...)
			check := func(where, want string) {
				t.Helper()
				conn := src
				if where == "loaded" {
					conn = dst
				}
				var condition string
				var months, pending int
				if err := conn.QueryRow(`SELECT condition, interval_months, (SELECT COUNT(*) FROM sync_pending) FROM inventory_item_status`).
					Scan(&condition, &months, &pending); err != nil {
					t.Fatalf("%s: %v", where, err)
				}
				if condition != want || months != 12 || pending != 0 {
					t.Errorf("%s: %s, interval %d, %d pending, want %s, 12, 0", where, condition, months, pending, want)
				}
			}
			check("source", tc.want)

			tx, err := src.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := ReadState(ctx, tx, db.ScopeInventory)
			tx.Rollback()
			if err != nil {
				t.Fatal(err)
			}
			plain, err := snap.Encode()
			if err != nil {
				t.Fatal(err)
			}
			if snap, err = DecodeSnapshot(ctx, dst, segment.SchemaVersion, db.ScopeInventory, plain); err != nil {
				t.Fatal(err)
			}
			if tx, err = dst.BeginTx(ctx, nil); err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			if err := NewApplier(ctx, tx).Load(db.ScopeInventory, snap); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(); err != nil {
				t.Fatal(err)
			}
			apply(t, dst, tc.after...)
			check("loaded", tc.wantLate)
		})
	}
}
