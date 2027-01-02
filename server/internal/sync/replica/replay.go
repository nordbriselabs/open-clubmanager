package replica

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// openScratch opens a scratch database; tests wrap it to check that every
// scratch database is closed.
var openScratch = db.OpenScratch

// Difference is where a snapshot and the replay of its history differ. It
// names table, primary key and column only, never a value (ADR 0004 section
// 8, condition 2). Column is empty when the row exists on one side only,
// PurgeAll when the purge marks of the row differ, and PendingChange when a
// change still waiting after normalization is on one side only.
type Difference struct {
	Table  string
	PK     string
	Column string
}

// PendingChange is the Column of a Difference in the changes that still wait
// for their row after normalization. No synced table has a column of that
// name.
const PendingChange = "pending"

func (d Difference) String() string {
	switch d.Column {
	case "":
		return fmt.Sprintf("%s %s: row", d.Table, d.PK)
	case PendingChange:
		return fmt.Sprintf("%s %s: pending change", d.Table, d.PK)
	}
	return fmt.Sprintf("%s %s: column %s", d.Table, d.PK, d.Column)
}

// CompareReplay compares snapshot c of scope with the replay of its history:
// base (the older snapshot S0) followed by changes (the ops of the segments
// after S0's frontiers up to c's frontiers, verified by the caller, with the
// clocks of their segments). It returns nil if both states are equal, and the
// first difference otherwise.
//
// The comparison is normalized (ADR 0004 section 8, condition 2; ADR 0005
// section 6): each side is built in a scratch database held in memory only,
// without the check for referenced rows, so no change waits for a row of
// another scope. Building c loads its rows and then applies its pending part
// by the normal field rules (§14.1, absorbing purges); the replay loads base
// and applies changes. Rows, values, purge marks and field clocks are
// compared, except for a value each device filled in itself
// (dropLocalValues), and so are the changes that still wait after
// normalization (those that cannot be applied even without the reference
// check, such as a purge or a partial update of a missing row): each side must
// hold the same set of them, or a snapshot could carry an invented change that
// a joining device would apply later. Both databases are closed before
// CompareReplay returns, also on errors. Nothing is logged, and errors never
// carry a value.
func CompareReplay(ctx context.Context, scope db.Scope, c, base *Snapshot, changes []Change) (*Difference, error) {
	got, err := buildScratch(ctx, scope, c, nil)
	if err != nil {
		return nil, fmt.Errorf("replica: build snapshot state: %w", err)
	}
	want, err := buildScratch(ctx, scope, base, changes)
	if err != nil {
		return nil, fmt.Errorf("replica: build replay state: %w", err)
	}
	return compareStates(got, want)
}

// buildScratch loads snap into a new scratch database, applies changes and
// the pending changes until none can be applied any more, and returns the
// resulting state of scope. The database is closed before it returns.
func buildScratch(ctx context.Context, scope db.Scope, snap *Snapshot, changes []Change) (st *Snapshot, err error) {
	conn, err := openScratch(ctx)
	if err != nil {
		return nil, err
	}
	defer func() {
		if cerr := conn.Close(); cerr != nil && err == nil {
			st, err = nil, cerr
		}
	}()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	return stateOf(ctx, tx, scope, snap, changes)
}

// stateOf returns the state buildScratch describes. tx is one of an empty scratch database.
func stateOf(ctx context.Context, tx *sql.Tx, scope db.Scope, snap *Snapshot, changes []Change) (*Snapshot, error) {
	if snap == nil {
		return nil, errors.New("no snapshot")
	}
	a := NewApplier(ctx, tx)
	a.ignoreRefs = true
	if err := a.Load(scope, snap); err != nil {
		return nil, err
	}
	for _, ch := range changes {
		res, err := a.Apply(ch)
		if err != nil {
			return nil, err
		}
		if res.Pending != "" {
			if err := AddPending(ctx, tx, scope, ch, res.Pending); err != nil {
				return nil, err
			}
		}
	}
	if _, err := a.RetryPending([]db.Scope{scope}); err != nil {
		return nil, err
	}
	st, err := ReadState(ctx, tx, scope)
	if err != nil {
		return nil, err
	}
	return st, dropLocalValues(ctx, tx, st)
}

// dropLocalValues removes from st the values that depend on the device: those
// without a field clock in a column whose default is not constant. No change
// wrote them, so each device filled in its own, such as the time of the insert
// in created_at. The cell stays, with its zero clock: a clock or a row on one
// side only is still a difference. It replaces the map of such a row and does not change it.
func dropLocalValues(ctx context.Context, tx *sql.Tx, st *Snapshot) error {
	for i := range st.Rows {
		r := &st.Rows[i]
		m, err := meta(ctx, tx, r.T)
		if err != nil {
			return err
		}
		var drop []string
		for c, cell := range r.Cells {
			if cell.Clock == (Clock{}) && m.columns[c].localDefault() {
				drop = append(drop, c)
			}
		}
		if len(drop) == 0 {
			continue
		}
		r.Cells = maps.Clone(r.Cells)
		for _, c := range drop {
			r.Cells[c] = Cell{}
		}
	}
	return nil
}

type rowKey struct {
	table int // position in db.SyncedTables
	pk    string
}

func indexRows(s *Snapshot) map[rowKey]*Row {
	order := map[string]int{}
	for i, t := range db.SyncedTables {
		order[t.Name] = i
	}
	out := make(map[rowKey]*Row, len(s.Rows))
	for i := range s.Rows {
		r := &s.Rows[i]
		out[rowKey{order[r.T], op.EncodePK(r.PK)}] = r
	}
	return out
}

// compareStates returns the first difference between two states read with
// ReadState: rows in table, primary key and column order first, then the
// waiting changes; nil if they are equal.
func compareStates(got, want *Snapshot) (*Difference, error) {
	if diff := compareRows(got, want); diff != nil {
		return diff, nil
	}
	return comparePending(got.Pending, want.Pending)
}

// pendingKey is a waiting change in canonical form: its JSON encoding, with
// map keys sorted by encoding/json.
type pendingKey struct {
	table int // position in db.SyncedTables
	name  string
	pk    string
	enc   string
}

func pendingKeys(chs []Change) (map[pendingKey]bool, error) {
	order := map[string]int{}
	for i, t := range db.SyncedTables {
		order[t.Name] = i
	}
	out := make(map[pendingKey]bool, len(chs))
	for i := range chs {
		enc, err := json.Marshal(chs[i])
		if err != nil {
			return nil, errors.New("replica: encode pending change")
		}
		out[pendingKey{order[chs[i].T], chs[i].T, op.EncodePK(chs[i].PK), string(enc)}] = true
	}
	return out, nil
}

// comparePending returns the first waiting change, in table, primary key
// and encoding order, that is on one side only. Identical copies count once:
// applying a change twice has the effect of applying it once.
func comparePending(got, want []Change) (*Difference, error) {
	g, err := pendingKeys(got)
	if err != nil {
		return nil, err
	}
	w, err := pendingKeys(want)
	if err != nil {
		return nil, err
	}
	var only []pendingKey
	for k := range g {
		if !w[k] {
			only = append(only, k)
		}
	}
	for k := range w {
		if !g[k] {
			only = append(only, k)
		}
	}
	if len(only) == 0 {
		return nil, nil
	}
	k := slices.MinFunc(only, func(a, b pendingKey) int {
		return cmp.Or(cmp.Compare(a.table, b.table), cmp.Compare(a.name, b.name), cmp.Compare(a.pk, b.pk), cmp.Compare(a.enc, b.enc))
	})
	return &Difference{Table: k.name, PK: k.pk, Column: PendingChange}, nil
}

// compareRows returns the first difference between the rows of two states,
// in table, primary key and column order; nil if they are equal.
func compareRows(got, want *Snapshot) *Difference {
	g, w := indexRows(got), indexRows(want)
	keys := slices.Collect(maps.Keys(g))
	for k := range w {
		if _, ok := g[k]; !ok {
			keys = append(keys, k)
		}
	}
	slices.SortFunc(keys, func(a, b rowKey) int {
		return cmp.Or(cmp.Compare(a.table, b.table), cmp.Compare(a.pk, b.pk))
	})
	for _, k := range keys {
		gr, gok := g[k]
		wr, wok := w[k]
		r := gr
		if !gok {
			r = wr
		}
		diff := &Difference{Table: r.T, PK: k.pk}
		if !gok || !wok {
			return diff
		}
		if !slices.Equal(gr.Purge, wr.Purge) {
			diff.Column = PurgeAll
			return diff
		}
		cols := slices.Collect(maps.Keys(gr.Cells))
		for c := range wr.Cells {
			if _, ok := gr.Cells[c]; !ok {
				cols = append(cols, c)
			}
		}
		slices.Sort(cols)
		for _, c := range cols {
			gc, gok := gr.Cells[c]
			wc, wok := wr.Cells[c]
			if !gok || !wok || gc.Clock != wc.Clock || !reflect.DeepEqual(gc.V, wc.V) {
				diff.Column = c
				return diff
			}
		}
	}
	return nil
}
