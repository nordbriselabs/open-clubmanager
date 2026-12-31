package replica

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// The tests of this file cover rows whose insert does not name created_at:
// every device then fills in its own time, without a field clock.

const localCreated = "2026-01-01T00:00:00.000Z"

func inventoryChange(table, hlcStr string, pk, set map[string]any) Change {
	return Change{T: table, PK: pk, Set: set, Clock: Clock{Epoch: 1, HLC: hlcStr, Device: devA}}
}

func insertItem(id, hlcStr string) Change {
	return inventoryChange("inventory_items", hlcStr, map[string]any{"id": id}, map[string]any{"id": id, "name": "Boot",
		"category": "Sport", "quantity": int64(1), "location": "Halle", "created_at": localCreated})
}

// itemStatus writes interval_months of an item's status and what extra holds.
func itemStatus(id, hlcStr string, months int64, extra map[string]any) Change {
	set := map[string]any{"item_id": id, "interval_months": months}
	for c, v := range extra {
		set[c] = v
	}
	return inventoryChange("inventory_item_status", hlcStr, map[string]any{"item_id": id}, set)
}

// statusCase is an inventory history: S0 holds the items i1 and i2 and the
// status of i1; the segments after it change that status and add the one of i2.
// S0 and C come from different devices, so created_at of i1's status differs.
type statusCase struct {
	s0, c   *Snapshot
	changes []Change
}

func newStatusCase(t *testing.T, extra map[string]any) statusCase {
	t.Helper()
	before := []Change{insertItem("i1", h1), insertItem("i2", h1), itemStatus("i1", h1, 6, nil)}
	out := statusCase{changes: []Change{itemStatus("i1", h2, 12, nil), itemStatus("i2", h2, 6, extra)}}
	other, author := open(t), open(t)
	applyIn(t, other, db.ScopeInventory, before...)
	out.s0 = readScope(t, other, db.ScopeInventory)
	applyIn(t, author, db.ScopeInventory, before...)
	applyIn(t, author, db.ScopeInventory, out.changes...)
	out.c = readScope(t, author, db.ScopeInventory)
	// The clocks of the two devices, whatever the test ran at.
	setCell(t, out.s0, "i1", "created_at", func(c *Cell) { c.V = "2026-02-01T00:00:00.000Z" })
	setCell(t, out.c, "i1", "created_at", func(c *Cell) { c.V = "2026-02-02T00:00:00.000Z" })
	return out
}

func statusRow(t *testing.T, s *Snapshot, item string) *Row {
	t.Helper()
	for i := range s.Rows {
		if s.Rows[i].T == "inventory_item_status" && s.Rows[i].PK["item_id"] == item {
			return &s.Rows[i]
		}
	}
	t.Fatalf("no status of %s", item)
	return nil
}

func setCell(t *testing.T, s *Snapshot, item, column string, edit func(c *Cell)) {
	t.Helper()
	r := statusRow(t, s, item)
	c, ok := r.Cells[column]
	if !ok {
		t.Fatalf("no %s in the status of %s", column, item)
	}
	edit(&c)
	r.Cells[column] = c
}

func (sc statusCase) compare(t *testing.T) *Difference {
	t.Helper()
	diff, err := CompareReplay(ctx, db.ScopeInventory, sc.c, sc.s0, sc.changes)
	if err != nil {
		t.Fatal(err)
	}
	return diff
}

// An honest snapshot equals its replay although created_at of some rows was
// filled in on each device: a row that is new since S0, and one that S0 of
// another device holds already.
func TestCompareReplayLocalDefault(t *testing.T) {
	sc := newStatusCase(t, nil)
	for _, item := range []string{"i1", "i2"} {
		if c := statusRow(t, sc.c, item).Cells["created_at"]; c.Clock != (Clock{}) || c.V == nil {
			t.Fatalf("created_at of %s is %+v, want a value without a clock", item, c)
		}
	}
	if diff := sc.compare(t); diff != nil {
		t.Errorf("honest snapshot differs: %v", diff)
	}
}

// The exception covers created_at only (updated_at is never compared). A
// migration that adds another such column widens it and has to be looked at.
func TestLocalDefaultColumns(t *testing.T) {
	conn := open(t)
	for _, table := range db.SyncedTables {
		m, err := meta(ctx, conn, table.Name)
		if err != nil {
			t.Fatal(err)
		}
		for name, c := range m.columns {
			if c.localDefault() && name != "created_at" && name != "updated_at" {
				t.Errorf("%s.%s has the default %s, which is not constant", table.Name, name, c.dflt.String)
			}
		}
	}
}

// Only the value of such a column does not count, and only while no side has a
// field clock for it. Everything else is still reported.
func TestCompareReplayLocalDefaultDifferences(t *testing.T) {
	named := map[string]any{"created_at": localCreated}
	clock := Clock{Epoch: 1, HLC: h2, Device: devA}
	for _, tc := range []struct {
		name   string
		extra  map[string]any // further columns the segment sets for i2
		forge  func(t *testing.T, sc *statusCase)
		column string
	}{
		{"value with a field clock", named, func(t *testing.T, sc *statusCase) {
			setCell(t, sc.c, "i2", "created_at", func(c *Cell) { c.V = "2020-01-01T00:00:00.000Z" })
		}, "created_at"},
		{"field clock in the snapshot only", nil, func(t *testing.T, sc *statusCase) {
			setCell(t, sc.c, "i2", "created_at", func(c *Cell) { c.Clock = clock })
		}, "created_at"},
		{"field clock in the replay only", named, func(t *testing.T, sc *statusCase) {
			setCell(t, sc.c, "i2", "created_at", func(c *Cell) { c.Clock = Clock{} })
		}, "created_at"},
		{"missing row", nil, func(t *testing.T, sc *statusCase) {
			for i := range sc.c.Rows {
				if &sc.c.Rows[i] == statusRow(t, sc.c, "i2") {
					sc.c.Rows = append(sc.c.Rows[:i], sc.c.Rows[i+1:]...)
					return
				}
			}
		}, ""},
		{"additional row", nil, func(t *testing.T, sc *statusCase) {
			sc.changes = sc.changes[:1]
		}, ""},
		{"purge mark", nil, func(t *testing.T, sc *statusCase) {
			r := statusRow(t, sc.c, "i2")
			r.Purge = []string{PurgeAll}
			r.Cells["deleted_at"] = Cell{V: "2026-03-01T00:00:00.000Z", Clock: Clock{Epoch: 1, HLC: h4, Device: devA}}
		}, PurgeAll},
		{"value of a constant default", nil, func(t *testing.T, sc *statusCase) {
			setCell(t, sc.c, "i2", "condition", func(c *Cell) {
				if c.Clock != (Clock{}) {
					t.Fatalf("condition has the clock %+v", c.Clock)
				}
				c.V = "damaged"
			})
		}, "condition"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newStatusCase(t, tc.extra)
			if diff := sc.compare(t); diff != nil {
				t.Fatalf("differs before the change: %v", diff)
			}
			tc.forge(t, &sc)
			want := Difference{Table: "inventory_item_status", PK: op.EncodePK(map[string]any{"item_id": "i2"}), Column: tc.column}
			if diff := sc.compare(t); diff == nil || *diff != want {
				t.Errorf("difference %v, want %v", diff, want)
			}
		})
	}
}
