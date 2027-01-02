package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Cell is one field of a snapshot row: its value and its field clock.
type Cell struct {
	V any `json:"v"`
	Clock
}

// Row is the full state of one row in a snapshot, tombstones included.
//
// From PurgeSchema on, Purge holds the purges applied to the row (only
// ["*"] so far, §15.1, §15.3). The cells of a purged row hold erased values
// only; the clock of its ["*"] mark is the clock of its deleted_at cell,
// which a ["*"] purge sets and freezes.
type Row struct {
	T     string          `json:"t"`
	PK    map[string]any  `json:"pk"`
	Cells map[string]Cell `json:"cells"`
	Purge []string        `json:"purge,omitempty"`
}

// PurgeMark is the clock of a row's ["*"] purge as a snapshot asserts it.
func (r *Row) PurgeMark() (Clock, bool) {
	if !IsPurgeAll(r.Purge) {
		return Clock{}, false
	}
	c, ok := r.Cells["deleted_at"]
	return c.Clock, ok
}

// Snapshot is the plaintext of a snapshot file (§15.1): the full state of
// one scope with field clocks, plus the changes waiting for missing rows
// (they belong to the covered stream prefixes but are not in the tables).
// The spec fixes only what a snapshot contains; this layout is ours.
type Snapshot struct {
	Rows    []Row    `json:"rows"`
	Pending []Change `json:"pending"`
}

// HasPurges reports whether the snapshot holds a purge: a row with a purge
// mark or a pending change with purge.
func (s *Snapshot) HasPurges() bool {
	for i := range s.Rows {
		if s.Rows[i].Purge != nil {
			return true
		}
	}
	for i := range s.Pending {
		if s.Pending[i].Purge != nil {
			return true
		}
	}
	return false
}

// ReadState returns the state of a scope. Columns that have a field clock
// carry it; non-NULL columns without one (data from before sync, which
// club creation normally backfills) carry the zero clock, which is older
// than every write. updated_at is never included: every device derives it.
func ReadState(ctx context.Context, tx *sql.Tx, scope db.Scope) (*Snapshot, error) {
	snap := &Snapshot{Rows: []Row{}, Pending: []Change{}}
	for _, t := range db.SyncedTables {
		if t.Scope != scope {
			continue
		}
		batch, err := readRows(ctx, tx, t, "")
		if err != nil {
			return nil, err
		}
		snap.Rows = append(snap.Rows, batch...)
	}
	rows, err := tx.QueryContext(ctx, `SELECT op FROM sync_pending WHERE scope = ? ORDER BY id`, scope)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var data string
		if err := rows.Scan(&data); err != nil {
			return nil, err
		}
		var ch Change
		if err := decodeChange(data, &ch); err != nil {
			return nil, err
		}
		snap.Pending = append(snap.Pending, ch)
	}
	return snap, rows.Err()
}

// readRows returns the rows of t that meet the condition where (all with ""),
// with the clocks ReadState documents.
func readRows(ctx context.Context, tx *sql.Tx, t db.Table, where string) ([]Row, error) {
	if where != "" {
		where = ` WHERE ` + where
	}
	rows, err := tx.QueryContext(ctx, `SELECT * FROM `+t.Name+where+` ORDER BY `+commaJoin(t.PK))
	if err != nil {
		return nil, err
	}
	cols, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	var batch []Row
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return nil, err
		}
		r := Row{T: t.Name, PK: map[string]any{}, Cells: map[string]Cell{}}
		for i, c := range cols {
			v := op.Normalize(vals[i])
			if slices.Contains(t.PK, c) {
				r.PK[c] = v
			}
			if c != "updated_at" {
				r.Cells[c] = Cell{V: v}
			}
		}
		batch = append(batch, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range batch {
		clocks, marks, err := fieldClocks(ctx, tx, t.Name, op.EncodePK(batch[i].PK))
		if err != nil {
			return nil, err
		}
		if marks[PurgeAll] {
			batch[i].Purge = []string{PurgeAll}
		}
		for c, cell := range batch[i].Cells {
			if clk, ok := clocks[c]; ok {
				cell.Clock = clk
				batch[i].Cells[c] = cell
			} else if cell.V == nil {
				delete(batch[i].Cells, c)
			}
		}
	}
	return batch, nil
}

// change returns the change that writes the row with its per-field clocks.
func (r *Row) change() Change {
	ch := Change{T: r.T, PK: r.PK, Set: map[string]any{}, Clocks: map[string]Clock{}}
	for c, cell := range r.Cells {
		ch.Set[c] = cell.V
		ch.Clocks[c] = cell.Clock
		if ch.Clock.Less(cell.Clock) {
			ch.Clock = cell.Clock
		}
	}
	// A purged row is applied as its purge (absorbing, §15.3): the cells of
	// its purgeable columns are replaced with erased values.
	if clk, ok := r.PurgeMark(); ok {
		ch.Purge, ch.Clock = r.Purge, clk
	}
	return ch
}

// waitingChange returns the change that keeps the row in sync_pending until the
// row it refers to arrives. A waiting change needs valid clocks, because it is
// part of this device's next snapshot (DecodeSnapshot). A column without a clock
// was never written by a change. Left out are key columns, columns whose default
// is not constant (such as the time of the insert) and those that hold their
// constant default: the insert fills them in again. Any other value is kept with
// its zero clock rather than lost; while it waits, the device writes no periodic
// snapshot (Snapshot.CheckClocks). The row itself is not changed.
func (r *Row) waitingChange(m *tableMeta) Change {
	w := *r
	w.Cells = make(map[string]Cell, len(r.Cells))
	for c, cell := range r.Cells {
		if cell.Clock == (Clock{}) {
			col := m.columns[c]
			d, _ := constantDefault(col.dflt.String)
			if col.pk || col.localDefault() || (col.hasDefault && op.Normalize(cell.V) == d) {
				continue
			}
		}
		w.Cells[c] = cell
	}
	return w.change()
}

// DetachOrphans moves every row that refers to a missing row out of its
// table into sync_pending, with its field clocks, as if it had arrived
// before the row it needs (§13.3 step 5). A rebuild runs it before it
// commits: the scopes it rebuilt may have lost rows that rows of other
// scopes refer to, also of scopes this device may no longer read. Without it
// the foreign keys would refuse the rebuild for good.
func DetachOrphans(ctx context.Context, tx *sql.Tx) error {
	// Moving a row can leave another one without the row it needs.
	for moved := true; moved; {
		moved = false
		for _, t := range db.SyncedTables {
			m, err := meta(ctx, tx, t.Name)
			if err != nil {
				return err
			}
			var missing []string
			for _, fk := range m.fks {
				missing = append(missing, fmt.Sprintf(`(%[1]s.%[2]s IS NOT NULL AND NOT EXISTS (SELECT 1 FROM %[3]s p WHERE p.%[4]s = %[1]s.%[2]s))`,
					t.Name, fk.from, fk.table, fk.to))
			}
			if len(missing) == 0 {
				continue
			}
			orphans, err := readRows(ctx, tx, t, strings.Join(missing, ` OR `))
			if err != nil {
				return err
			}
			for i := range orphans {
				if err := detach(ctx, tx, m, &orphans[i]); err != nil {
					return fmt.Errorf("replica: detach %s %s: %w", t.Name, op.EncodePK(orphans[i].PK), err)
				}
				moved = true
			}
		}
	}
	return nil
}

func detach(ctx context.Context, tx *sql.Tx, m *tableMeta, r *Row) error {
	if err := AddPending(ctx, tx, m.Scope, r.waitingChange(m), "the row it refers to was removed by a rebuild"); err != nil {
		return err
	}
	where, args := pkWhere(m.Table, r.PK)
	if _, err := tx.ExecContext(ctx, `DELETE FROM `+m.Name+` WHERE `+where, args...); err != nil {
		return err
	}
	pkText := op.EncodePK(r.PK)
	if _, err := tx.ExecContext(ctx, `DELETE FROM sync_field_clock WHERE tbl = ? AND pk = ?`, m.Name, pkText); err != nil {
		return err
	}
	return store.DetectUniqueConflicts(ctx, tx, m.Name, []string{pkText})
}

func commaJoin(cols []string) string {
	out := ""
	for i, c := range cols {
		if i > 0 {
			out += ", "
		}
		out += c
	}
	return out
}

// Encode returns the snapshot plaintext.
func (s *Snapshot) Encode() ([]byte, error) { return json.Marshal(s) }

// DecodeSnapshot parses a snapshot plaintext strictly and checks it against
// the local schema: every row and pending change belongs to scope, has the
// table's primary key, names only known columns and holds only values the
// tables of the snapshot's schema version and of this app can hold
// (CheckValues). Purge marks and purge
// changes must meet the rules of §15.3 for the snapshot's schema version
// (allowlist and admitted form; ErrInvalidPurge), and a purged row carries
// its tombstone with the clock of the purge.
//
// Every error due to the content wraps ErrInvalidOp. Any other one is of the
// database or ctx and says nothing about the snapshot: the caller ends the sync
// with it, which a file in the folder must not be able to cause.
func DecodeSnapshot(ctx context.Context, tx Queryer, schema int, scope db.Scope, plain []byte) (*Snapshot, error) {
	var s Snapshot
	if err := wire.DecodeStrict(plain, &s); err != nil {
		return nil, fmt.Errorf("%w: snapshot: %v", ErrInvalidOp, err)
	}
	for i := range s.Rows {
		r := &s.Rows[i]
		if err := op.NormalizeMap(r.PK); err != nil {
			return nil, fmt.Errorf("%w: snapshot %s pk: %v", ErrInvalidOp, r.T, err)
		}
		set := map[string]any{}
		for c, cell := range r.Cells {
			if err := r.checkClock(c, cell); err != nil {
				return nil, err
			}
			v, err := op.NormalizeChecked(cell.V)
			if err != nil {
				return nil, fmt.Errorf("%w: snapshot %s.%s: %v", ErrInvalidOp, r.T, c, err)
			}
			cell.V = v
			r.Cells[c] = cell
			set[c] = cell.V
		}
		o := op.Op{T: r.T, PK: r.PK, HLC: "000000000000-0000", Set: set}
		if err := CheckValues(schema, o.T, o.Set); err != nil {
			return nil, err
		}
		if err := Validate(ctx, tx, schema, scope, &o); err != nil {
			return nil, err
		}
		if r.Purge != nil {
			if err := checkPurge(schema, scope, r.T, r.Purge); err != nil {
				return nil, err
			}
			clk, ok := r.PurgeMark()
			if v, isText := r.Cells["deleted_at"].V.(string); !ok || !isText || v == "" || checkClock(clk, false) != nil {
				return nil, fmt.Errorf("%w: snapshot %s: purged row without tombstone and clock", ErrInvalidPurge, r.T)
			}
		}
	}
	for i := range s.Pending {
		ch := &s.Pending[i]
		if err := op.NormalizeMap(ch.PK); err != nil {
			return nil, fmt.Errorf("%w: snapshot pending %s pk: %v", ErrInvalidOp, ch.T, err)
		}
		if err := op.NormalizeMap(ch.Set); err != nil {
			return nil, fmt.Errorf("%w: snapshot pending %s set: %v", ErrInvalidOp, ch.T, err)
		}
		o := op.Op{T: ch.T, PK: ch.PK, HLC: ch.Clock.HLC, Set: ch.Set, Purge: ch.Purge}
		if err := CheckValues(schema, o.T, o.Set); err != nil {
			return nil, err
		}
		if err := Validate(ctx, tx, schema, scope, &o); err != nil {
			return nil, err
		}
		if err := ch.checkClocks(); err != nil {
			return nil, err
		}
	}
	return &s, nil
}

// CheckClocks reports whether DecodeSnapshot accepts every field clock of s. A
// state read from the database fails it while a change waits that has a value
// without a clock: other devices refuse a snapshot with it.
func (s *Snapshot) CheckClocks() error {
	for i := range s.Rows {
		r := &s.Rows[i]
		for c, cell := range r.Cells {
			if err := r.checkClock(c, cell); err != nil {
				return err
			}
		}
	}
	for i := range s.Pending {
		if err := s.Pending[i].checkClocks(); err != nil {
			return err
		}
	}
	return nil
}

// checkClock validates the clock of one cell of a snapshot row.
func (r *Row) checkClock(col string, cell Cell) error {
	if err := checkClock(cell.Clock, true); err != nil {
		return fmt.Errorf("%w: snapshot %s.%s: %v", ErrInvalidOp, r.T, col, err)
	}
	return nil
}

// checkClocks validates the clocks of a waiting change of a snapshot.
func (ch *Change) checkClocks() error {
	for _, clk := range append(slices.Collect(maps.Values(ch.Clocks)), ch.Clock) {
		if err := checkClock(clk, false); err != nil {
			return fmt.Errorf("%w: snapshot pending %s: %v", ErrInvalidOp, ch.T, err)
		}
	}
	return nil
}

// checkClock validates a clock read from a snapshot. The zero clock stands
// for data from before sync and is allowed for rows only.
func checkClock(c Clock, zeroOK bool) error {
	if zeroOK && c == (Clock{}) {
		return nil
	}
	if c.Epoch < 1 || !layout.ValidDeviceID(c.Device) {
		return errors.New("bad field clock")
	}
	_, err := hlc.Parse(c.HLC)
	return err
}

// Load applies a snapshot through the applier: rows with their per-field
// clocks, and the pending changes it carries. Rows whose references are
// still missing go to sync_pending (Row.waitingChange).
func (a *Applier) Load(scope db.Scope, s *Snapshot) error {
	for _, r := range s.Rows {
		res, err := a.Apply(r.change())
		if err != nil {
			return err
		}
		if res.Pending != "" {
			m, err := meta(a.ctx, a.tx, r.T)
			if err != nil {
				return err
			}
			if err := AddPending(a.ctx, a.tx, scope, r.waitingChange(m), res.Pending); err != nil {
				return err
			}
		}
	}
	for _, ch := range s.Pending {
		if err := AddPending(a.ctx, a.tx, scope, ch, "from snapshot"); err != nil {
			return err
		}
	}
	return nil
}

// QueueUpload stores a file this device created, to be uploaded by Upload.
// It runs in the transaction that persists the state the file stands for
// (§11.3: persist before uploading, retry with the identical file).
func QueueUpload(ctx context.Context, tx *sql.Tx, path string, data []byte) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_uploads (path, data) VALUES (?, ?)`, path, data)
	return err
}

// ErrBlocked is returned by Upload when a file this device must create
// already exists with different content: the path is taken, and the stream
// cannot continue (§17.4 "persistent invalid file").
var ErrBlocked = errors.New("replica: upload path is taken by a different file")

// Upload creates the queued files, in path order (so ascending seq per
// stream), and forgets each one once it exists with the exact bytes. It
// returns the number of files uploaded.
func Upload(ctx context.Context, conn *sql.DB, tr transport.Transport) (int, error) {
	rows, err := conn.QueryContext(ctx, `SELECT path, data FROM sync_uploads ORDER BY path`)
	if err != nil {
		return 0, err
	}
	type file struct {
		path string
		data []byte
	}
	var files []file
	for rows.Next() {
		var f file
		if err := rows.Scan(&f.path, &f.data); err != nil {
			rows.Close()
			return 0, err
		}
		files = append(files, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	n := 0
	var blocked error
	stopped := map[string]bool{} // directories (streams) behind a blocked file
	for _, f := range files {
		dir := path.Dir(f.path)
		if stopped[dir] {
			continue
		}
		err := tr.Create(ctx, f.path, f.data)
		if errors.Is(err, transport.ErrExists) {
			// A previous attempt may have succeeded before the crash.
			got, gerr := tr.GetLimited(ctx, f.path, int64(len(f.data)))
			if errors.Is(gerr, transport.ErrTooLarge) {
				got, gerr = nil, nil // another file
			}
			if gerr != nil {
				return n, gerr
			}
			if !slices.Equal(got, f.data) {
				blocked = errors.Join(blocked, fmt.Errorf("%w: %s", ErrBlocked, f.path))
				stopped[dir] = true
				continue
			}
			err = nil
		}
		if err != nil {
			return n, err
		}
		if _, err := conn.ExecContext(ctx, `DELETE FROM sync_uploads WHERE path = ?`, f.path); err != nil {
			return n, err
		}
		n++
	}
	return n, blocked
}
