package replica

import (
	"context"
	"errors"
	"maps"
	"reflect"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// Holding is the state of a snapshot, with changes applied to it, in the form CompareReplay
// compares. It can be compared with many others, as the snapshots in a folder (ADR 0015,
// section 3), and is built only once for that.
type Holding struct {
	state   *Snapshot
	rows    map[rowKey]*Row
	pending map[pendingKey]bool
	metas   map[string]*tableMeta
}

// NewHolding returns the state of snap with changes, built like one side of CompareReplay.
func NewHolding(ctx context.Context, scope db.Scope, snap *Snapshot, changes []Change) (h *Holding, err error) {
	conn, err := openScratch(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil {
			h, err = nil, errors.Join(err, cerr)
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	h = &Holding{metas: map[string]*tableMeta{}}
	if h.state, err = stateOf(ctx, tx, scope, snap, changes); err != nil {
		return nil, err
	}
	for _, t := range db.SyncedTables {
		if t.Scope != scope {
			continue
		}
		if h.metas[t.Name], err = meta(ctx, tx, t.Name); err != nil {
			return nil, err
		}
	}
	h.rows = indexRows(h.state)
	if h.pending, err = pendingKeys(h.state.Pending); err != nil {
		return nil, err
	}
	return h, nil
}

// Differs returns the first difference between h and other, as CompareReplay does, or nil.
func (h *Holding) Differs(other *Holding) (*Difference, error) {
	return compareStates(h.state, other.state)
}

// Lacks returns the first thing other holds and h does not, or nil. Adding the rows and
// the waiting changes of other to h, with their clocks, would change something then, or a
// field has the same clock in both and another value. What h holds beyond that is no reason.
// Times a device filled in itself do not count (dropLocalValues), nor does what a final
// erasure in h absorbs.
func (h *Holding) Lacks(other *Holding) (*Difference, error) {
	for i := range other.state.Rows {
		if diff := h.lacksRow(&other.state.Rows[i]); diff != nil {
			return diff, nil
		}
	}
	for i := range other.state.Pending {
		own, err := pendingKeys(other.state.Pending[i : i+1])
		if err != nil {
			return nil, err
		}
		if key := slices.Collect(maps.Keys(own)); h.pending[key[0]] {
			continue
		}
		// Its row may have arrived: then the change must be in it, or a later one.
		if diff := h.lacksRow(other.state.Pending[i].row()); diff != nil {
			diff.Column = PendingChange
			return diff, nil
		}
	}
	return nil, nil
}

// row returns the change as cells with their clocks. An erasure sets deleted_at with its
// own clock, as in a snapshot row (PurgeMark).
func (ch *Change) row() *Row {
	r := &Row{T: ch.T, PK: ch.PK, Cells: map[string]Cell{}, Purge: ch.Purge}
	for c, v := range ch.Set {
		r.Cells[c] = Cell{V: v, Clock: ch.clockOf(c)}
	}
	if IsPurgeAll(ch.Purge) {
		r.Cells["deleted_at"] = Cell{V: ch.Set["deleted_at"], Clock: ch.Clock}
	}
	return r
}

// lacksRow compares the row r of another state with that of h by the rules of Apply.
func (h *Holding) lacksRow(r *Row) *Difference {
	m := h.metas[r.T]
	diff := &Difference{Table: r.T, PK: op.EncodePK(r.PK)}
	own := h.rows[rowKey{slices.IndexFunc(db.SyncedTables, func(t db.Table) bool { return t.Name == r.T }), diff.PK}]
	if own == nil {
		return diff
	}
	absorbed := map[string]bool{}
	ownStar, starred := own.PurgeMark()
	if star, erased := r.PurgeMark(); erased && (!starred || ownStar.Less(star)) {
		diff.Column = PurgeAll
		return diff
	} else if starred {
		// Of two erasures the newer one sets deleted_at; the same one sets the same.
		absorbed["deleted_at"] = !erased || star != ownStar
		for _, c := range m.purgeable() {
			absorbed[c] = true
		}
	}
	for _, c := range slices.Sorted(maps.Keys(r.Cells)) {
		theirs, ours := r.Cells[c], own.Cells[c]
		if absorbed[c] || (theirs.Clock == (Clock{}) && m.columns[c].localDefault()) {
			continue
		}
		if ours.Clock.Less(theirs.Clock) || (ours.Clock == theirs.Clock && !reflect.DeepEqual(ours.V, theirs.V)) {
			diff.Column = c
			return diff
		}
	}
	return nil
}
