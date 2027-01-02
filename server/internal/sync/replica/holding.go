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

// Clashes returns the first field that has the same clock in h and other and another value, or
// nil. No change explains that, whatever one of them lacks. A waiting change counts like the
// row it waits for. What a final erasure on either side absorbs does not count, nor does a
// field without a clock that a device filled in itself (dropLocalValues).
func (h *Holding) Clashes(other *Holding) *Difference {
	ours := map[rowKey][]*Row{}
	for _, r := range h.parts() {
		k := keyOf(r)
		ours[k] = append(ours[k], r)
	}
	for _, r := range other.parts() {
		k, m := keyOf(r), h.metas[r.T]
		for _, own := range ours[k] {
			absorbed := map[string]bool{}
			_, erased := r.PurgeMark()
			if _, starred := own.PurgeMark(); starred || erased {
				for _, c := range m.purgeable() {
					absorbed[c] = true
				}
			}
			for _, c := range slices.Sorted(maps.Keys(r.Cells)) {
				a, both := own.Cells[c]
				b := r.Cells[c]
				if !both || absorbed[c] || a.Clock != b.Clock || (a.Clock == (Clock{}) && m.columns[c].localDefault()) {
					continue
				}
				if !reflect.DeepEqual(a.V, b.V) {
					return &Difference{Table: r.T, PK: k.pk, Column: c}
				}
			}
		}
	}
	return nil
}

// parts returns the rows of h, and its waiting changes as rows.
func (h *Holding) parts() []*Row {
	out := make([]*Row, 0, len(h.state.Rows)+len(h.state.Pending))
	for i := range h.state.Rows {
		out = append(out, &h.state.Rows[i])
	}
	for i := range h.state.Pending {
		out = append(out, h.state.Pending[i].row())
	}
	return out
}

func keyOf(r *Row) rowKey {
	return rowKey{slices.IndexFunc(db.SyncedTables, func(t db.Table) bool { return t.Name == r.T }), op.EncodePK(r.PK)}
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
	k := keyOf(r)
	diff := &Difference{Table: r.T, PK: k.pk}
	own := h.rows[k]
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
