package replica

import (
	"cmp"
	"context"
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
// 8, condition 2). Column is empty when the row exists on one side only, and
// PurgeAll when the purge marks of the row differ.
type Difference struct {
	Table  string
	PK     string
	Column string
}

func (d Difference) String() string {
	if d.Column == "" {
		return fmt.Sprintf("%s %s: row", d.Table, d.PK)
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
// compared; the pending part is not compared on its own. Both databases are
// closed before CompareReplay returns, also on errors. Nothing is logged,
// and errors never carry a value.
func CompareReplay(ctx context.Context, scope db.Scope, c, base *Snapshot, changes []Change) (*Difference, error) {
	got, err := buildScratch(ctx, scope, c, nil)
	if err != nil {
		return nil, fmt.Errorf("replica: build snapshot state: %w", err)
	}
	want, err := buildScratch(ctx, scope, base, changes)
	if err != nil {
		return nil, fmt.Errorf("replica: build replay state: %w", err)
	}
	return compareStates(got, want), nil
}

// buildScratch loads snap into a new scratch database, applies changes and
// the pending changes until none can be applied any more, and returns the
// resulting state of scope. The database is closed before it returns.
func buildScratch(ctx context.Context, scope db.Scope, snap *Snapshot, changes []Change) (st *Snapshot, err error) {
	if snap == nil {
		return nil, errors.New("no snapshot")
	}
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
	return ReadState(ctx, tx, scope)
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
// ReadState, in table, primary key and column order; nil if they are equal.
func compareStates(got, want *Snapshot) *Difference {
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
