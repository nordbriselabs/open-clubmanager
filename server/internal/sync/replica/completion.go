package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
)

// Completion applies changes once more to the state of a snapshot that claims to hold
// them (ADR 0015, section 1). To a complete one they change nothing, in whatever order.
// It works in a scratch database in memory, without the check for referenced rows, as
// CompareReplay does. The caller closes it.
type Completion struct {
	ctx   context.Context
	scope db.Scope
	snap  *Snapshot
	conn  *sql.DB
	tx    *sql.Tx
	a     *Applier
	// waiting are the changes that wait for their row, as sync_pending holds them.
	waiting map[string]bool
	changed bool
}

// NewCompletion loads the snapshot snap of scope.
func NewCompletion(ctx context.Context, scope db.Scope, snap *Snapshot) (*Completion, error) {
	if snap == nil {
		return nil, errors.New("replica: no snapshot to complete")
	}
	conn, err := openScratch(ctx)
	if err != nil {
		return nil, err
	}
	c := &Completion{ctx: ctx, scope: scope, snap: snap, conn: conn, waiting: map[string]bool{}}
	if err := c.load(); err != nil {
		return nil, errors.Join(fmt.Errorf("replica: load snapshot to complete: %w", err), c.Close())
	}
	return c, nil
}

func (c *Completion) load() (err error) {
	if c.tx, err = c.conn.BeginTx(c.ctx, nil); err != nil {
		return err
	}
	c.a = NewApplier(c.ctx, c.tx)
	c.a.ignoreRefs = true
	if err := c.a.Load(c.scope, c.snap); err != nil {
		return err
	}
	if _, err := c.a.RetryPending([]db.Scope{c.scope}); err != nil {
		return err
	}
	rows, err := c.tx.QueryContext(c.ctx, `SELECT op FROM sync_pending WHERE scope = ?`, c.scope)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		c.waiting[raw] = true
	}
	return rows.Err()
}

// Add applies changes and reports whether any of them wrote something or has to wait
// for a row without waiting already: whether the state lacked it.
func (c *Completion) Add(changes []Change) (bool, error) {
	changed := false
	for _, ch := range changes {
		res, err := c.a.Apply(ch)
		if err != nil {
			return false, err
		}
		if res.Pending == "" {
			changed = changed || len(res.Written) > 0
			continue
		}
		raw, err := json.Marshal(ch)
		if err != nil {
			return false, errors.New("replica: encode pending change")
		}
		if c.waiting[string(raw)] {
			continue
		}
		c.waiting[string(raw)] = true
		changed = true
		if err := AddPending(c.ctx, c.tx, c.scope, ch, res.Pending); err != nil {
			return false, err
		}
	}
	c.changed = c.changed || changed
	return changed, nil
}

// State returns the state with the changes added so far, and whether it differs from
// that of the snapshot by the comparison of CompareReplay. If Add never found a change,
// it is that of the snapshot, and nothing is compared.
func (c *Completion) State() (*Snapshot, bool, error) {
	if !c.changed {
		return c.snap, false, nil
	}
	if _, err := c.a.RetryPending([]db.Scope{c.scope}); err != nil {
		return nil, false, err
	}
	st, err := ReadState(c.ctx, c.tx, c.scope)
	if err != nil {
		return nil, false, err
	}
	// The result keeps the values filled in locally: a row cannot be loaded without them.
	compared := &Snapshot{Rows: slices.Clone(st.Rows), Pending: st.Pending}
	if err := dropLocalValues(c.ctx, c.tx, compared); err != nil {
		return nil, false, err
	}
	before, err := buildScratch(c.ctx, c.scope, c.snap, nil)
	if err != nil {
		return nil, false, err
	}
	diff, err := compareStates(compared, before)
	if err != nil {
		return nil, false, err
	}
	if diff == nil {
		return c.snap, false, nil
	}
	return st, true, nil
}

// Yields reports whether the state with the changes added so far is exactly that of the
// snapshot want, as CompareReplay compares them.
func (c *Completion) Yields(want *Snapshot) (bool, error) {
	if _, err := c.a.RetryPending([]db.Scope{c.scope}); err != nil {
		return false, err
	}
	st, err := ReadState(c.ctx, c.tx, c.scope)
	if err != nil {
		return false, err
	}
	if err := dropLocalValues(c.ctx, c.tx, st); err != nil {
		return false, err
	}
	other, err := buildScratch(c.ctx, c.scope, want, nil)
	if err != nil {
		return false, err
	}
	diff, err := compareStates(other, st)
	return diff == nil && err == nil, err
}

// Close closes the scratch database, which may hold decrypted data.
func (c *Completion) Close() error {
	if c.tx != nil {
		c.tx.Rollback()
	}
	return c.conn.Close()
}
