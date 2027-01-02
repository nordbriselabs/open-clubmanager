package replica

import (
	"context"
	"database/sql"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// HeldClocks are the newest field clocks of a state, by row and column, with those of the
// changes that wait for their row. The clock of a final erasure is under PurgeAll. A rebuild
// compares those before and after it (ADR 0015, section 4).
type HeldClocks struct {
	cells map[heldRow]map[string]Clock
}

// heldRow is a row by its table and its encoded primary key.
type heldRow struct{ table, pk string }

func NewHeldClocks() *HeldClocks { return &HeldClocks{cells: map[heldRow]map[string]Clock{}} }

// AddState adds the clocks of s for which counts is true, or all of them if it is nil. counts
// gets the table, the encoded primary key and the column, or PurgeAll for a final erasure. That
// stands for the fields it erased as well, which have its clock. A
// field without a clock was written by no change, so it is left out.
func (h *HeldClocks) AddState(s *Snapshot, counts func(table, pk, col string, c Clock) bool) {
	for i := range s.Rows {
		h.add(&s.Rows[i], counts)
	}
	for i := range s.Pending {
		h.add(s.Pending[i].row(), counts)
	}
}

// AddChange adds the clocks of a change that was applied, whatever replaced it since.
func (h *HeldClocks) AddChange(ch Change) { h.add(ch.row(), nil) }

func (h *HeldClocks) add(r *Row, counts func(table, pk, col string, c Clock) bool) {
	k := heldRow{r.T, op.EncodePK(r.PK)}
	put := func(col string, c Clock) {
		if c == (Clock{}) || (counts != nil && !counts(k.table, k.pk, col, c)) {
			return
		}
		if h.cells[k] == nil {
			h.cells[k] = map[string]Clock{}
		}
		if have, ok := h.cells[k][col]; !ok || have.Less(c) {
			h.cells[k][col] = c
		}
	}
	star, erased := r.PurgeMark()
	if erased {
		put(PurgeAll, star)
	}
	for col, cell := range r.Cells {
		if erased && (col == "deleted_at" || (counts != nil && cell.Clock == star)) {
			continue // the erasure set it
		}
		put(col, cell.Clock)
	}
}

// FallsBack returns the first field of h whose clock is older in after, or is gone, or nil.
// What a final erasure in after absorbs did not fall back. Nor did a field that holds the same
// change under another clock epoch, as that depends on the branch of the access list.
func (h *HeldClocks) FallsBack(ctx context.Context, tx *sql.Tx, after *HeldClocks) (*Difference, error) {
	for _, t := range db.SyncedTables {
		m, err := meta(ctx, tx, t.Name)
		if err != nil {
			return nil, err
		}
		absorbed := append(m.purgeable(), "deleted_at")
		for k, cols := range h.cells {
			if k.table != t.Name {
				continue
			}
			now := after.cells[k]
			_, erased := now[PurgeAll]
			for col, c := range cols {
				if _, known := m.columns[col]; col != PurgeAll && !known {
					continue
				}
				if erased && slices.Contains(absorbed, col) {
					continue
				}
				if have, ok := now[col]; !ok || (have.Less(c) && (have.HLC != c.HLC || have.Device != c.Device)) {
					return &Difference{Table: k.table, PK: k.pk, Column: col}, nil
				}
			}
		}
	}
	return nil, nil
}
