package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// row maps column names to values.
type row = map[string]any

// writer performs writes to synced tables inside one transaction. Next to the
// data change it records, in the same transaction, a field clock per written
// column (sync_field_clock) and the op for the sync layer (sync_outbox), as
// required by docs/sync-protocol.md §20. Every write to a synced table must go
// through insert, update or upsert; local tables may be written via the
// embedded transaction.
type writer struct {
	*sql.Tx
	ctx     context.Context
	clock   *hlc.Clock
	ticked  bool
	touched map[string]bool   // synced tables written in this transaction
	scopes  map[db.Scope]bool // scopes written in this transaction
}

// inWriteTx runs fn in a transaction with a writer, committing when it
// returns nil.
func (s *Store) inWriteTx(ctx context.Context, fn func(w *writer) error) error {
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var stored string
		if err := tx.QueryRowContext(ctx, `SELECT hlc FROM sync_device WHERE id = 1`).Scan(&stored); err != nil {
			return fmt.Errorf("read local hlc: %w", err)
		}
		last, err := hlc.Parse(stored)
		if err != nil {
			return err
		}
		s.clock.Restore(last)

		w := &writer{Tx: tx, ctx: ctx, clock: s.clock, touched: map[string]bool{}, scopes: map[db.Scope]bool{}}
		if err := fn(w); err != nil {
			return err
		}
		if w.ticked {
			if _, err := tx.ExecContext(ctx, `UPDATE sync_device SET hlc = ? WHERE id = 1`, s.clock.Last().String()); err != nil {
				return err
			}
		}
		return w.refreshConflicts()
	})
}

func syncedTable(name string) db.Table {
	t, ok := db.SyncedTable(name)
	if !ok {
		panic("store: " + name + " is not a synced table")
	}
	return t
}

func sortedKeys(m row) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func pkWhere(t db.Table) string {
	parts := make([]string, len(t.PK))
	for i, c := range t.PK {
		parts[i] = c + ` = ?`
	}
	return strings.Join(parts, ` AND `)
}

func pkArgs(t db.Table, pk row) []any {
	args := make([]any, len(t.PK))
	for i, c := range t.PK {
		args[i] = pk[c]
	}
	return args
}

// PurgeMarks returns the purge marks of a row (docs/sync-protocol.md §15.3,
// §20 sync_field_clock): its purged columns, and "*" for a row purged with
// ["*"]. The sync layer (replica) reads the marks through it as well.
func PurgeMarks(ctx context.Context, tx *sql.Tx, table, pkText string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT col FROM sync_field_clock WHERE tbl = ? AND pk = ? AND purged = 1`, table, pkText)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	marks := map[string]bool{}
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, err
		}
		marks[col] = true
	}
	return marks, rows.Err()
}

// refuseErased refuses a local write that would set a value a purge erased
// (docs/sync-protocol.md §15.3): a purged column, or on a row purged with
// ["*"] any column except the primary key, foreign keys and created_at
// (deleted_at included, the row cannot be restored). Every other device
// ignores such a write, so it would only bring the value back here.
func (w *writer) refuseErased(t db.Table, pkText string, set row) error {
	marks, err := PurgeMarks(w.ctx, w.Tx, t.Name, pkText)
	if err != nil || len(marks) == 0 {
		return err
	}
	keep := map[string]bool{"created_at": true}
	for _, c := range t.PK {
		keep[c] = true
	}
	if marks["*"] {
		fks, err := w.QueryContext(w.ctx, `SELECT "from" FROM pragma_foreign_key_list(?)`, t.Name)
		if err != nil {
			return err
		}
		for fks.Next() {
			var c string
			if err := fks.Scan(&c); err != nil {
				fks.Close()
				return err
			}
			keep[c] = true
		}
		fks.Close()
		if err := fks.Err(); err != nil {
			return err
		}
	}
	for col := range set {
		if marks[col] || (marks["*"] && !keep[col]) {
			return fmt.Errorf("%w: %s %s was erased", ErrNotFound, t.Name, pkText)
		}
	}
	return nil
}

var (
	memberRefsMu sync.Mutex
	memberRefs   = map[string][]string{}
)

// memberRefCols returns the columns of a synced table that reference
// members.id. The schema is fixed for the life of the process (migrations
// run at db.Open), so the result is cached. The cache is shared by every
// Store of the process on purpose: every database this binary opens is
// migrated to the same schema version, or refused (db.ErrSchemaTooNew).
func (w *writer) memberRefCols(table string) ([]string, error) {
	memberRefsMu.Lock()
	defer memberRefsMu.Unlock()
	if cols, ok := memberRefs[table]; ok {
		return cols, nil
	}
	rows, err := w.QueryContext(w.ctx, `SELECT "from" FROM pragma_foreign_key_list(?) WHERE "table" = 'members'`, table)
	if err != nil {
		return nil, err
	}
	cols := []string{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			rows.Close()
			return nil, err
		}
		cols = append(cols, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	memberRefs[table] = cols
	return cols, nil
}

// refuseErasedMember refuses a local write that would make a row reference a
// member whose row was erased with ["*"] (ADR 0004 section 2.2): an insert
// that names the member in a key or foreign key column, an update that sets
// such a column to it, or an update that revives a tombstoned row (deleted_at
// set to NULL) that names it in a column the update leaves unchanged.
// Otherwise columns the write leaves unchanged are not in set, so live rows
// that already reference the member stay editable.
func (w *writer) refuseErasedMember(t db.Table, pk, set row) error {
	cols, err := w.memberRefCols(t.Name)
	if err != nil {
		return err
	}
	dv, hasDeleted := set["deleted_at"]
	revives := hasDeleted && dv == nil
	for _, c := range cols {
		v, ok := set[c]
		switch {
		case ok:
		case !revives:
			continue
		default:
			if v, ok = pk[c]; !ok {
				if err := w.QueryRowContext(w.ctx,
					`SELECT `+c+` FROM `+t.Name+` WHERE `+pkWhere(t), pkArgs(t, pk)...).Scan(&v); err != nil && err != sql.ErrNoRows {
					return err
				}
			}
		}
		id, ok := op.Normalize(v).(string)
		if !ok || id == "" {
			continue
		}
		marks, err := PurgeMarks(w.ctx, w.Tx, "members", op.EncodePK(row{"id": id}))
		if err != nil {
			return err
		}
		if marks["*"] {
			return fmt.Errorf("%w: member %s was erased", ErrInvalidReference, id)
		}
	}
	return nil
}

// clockEpoch returns the current clock epoch of a scope (1 before the first
// change of epochs, §12).
func (w *writer) clockEpoch(s db.Scope) (int64, error) {
	var epoch int64
	err := w.QueryRowContext(w.ctx,
		`SELECT COALESCE((SELECT clock_epoch FROM sync_clock_epochs WHERE scope = ?), 1)`, s).Scan(&epoch)
	return epoch, err
}

// record writes the field clocks and the outbox entry of one op and returns
// the updated_at value for the row.
func (w *writer) record(t db.Table, pk row, set row) (string, error) {
	ts := w.clock.Now()
	w.ticked = true
	w.touched[t.Name] = true
	w.scopes[t.Scope] = true

	pkText := op.EncodePK(pk)
	if err := w.refuseErased(t, pkText, set); err != nil {
		return "", err
	}
	if err := w.refuseErasedMember(t, pk, set); err != nil {
		return "", err
	}
	epoch, err := w.clockEpoch(t.Scope)
	if err != nil {
		return "", err
	}
	for col := range set {
		if _, err := w.ExecContext(w.ctx,
			`INSERT INTO sync_field_clock (tbl, pk, col, hlc, device_id, clock_epoch)
			 VALUES (?, ?, ?, ?, (SELECT device_id FROM sync_device WHERE id = 1), ?)
			 ON CONFLICT (tbl, pk, col) DO UPDATE SET hlc = excluded.hlc, device_id = excluded.device_id,
			   clock_epoch = excluded.clock_epoch`,
			t.Name, pkText, col, ts.String(), epoch); err != nil {
			return "", err
		}
	}
	data, err := json.Marshal(op.Op{T: t.Name, PK: pk, HLC: ts.String(), Set: set})
	if err != nil {
		return "", err
	}
	if _, err := w.ExecContext(w.ctx,
		`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch) VALUES (?, ?, ?, ?)`, string(t.Scope), ts.String(), string(data), epoch); err != nil {
		return "", err
	}
	return db.FormatTime(ts.Time()), nil
}

// insert adds a row. values must contain the primary key columns. The op
// carries every non-NULL column (§10 "Insert").
func (w *writer) insert(table string, values row) error {
	t := syncedTable(table)
	pk, set := row{}, row{}
	for k, v := range values {
		v = op.Normalize(v)
		if slices.Contains(t.PK, k) {
			pk[k] = v
		}
		if v != nil {
			set[k] = v
		}
	}
	updatedAt, err := w.record(t, pk, set)
	if err != nil {
		return err
	}
	cols := sortedKeys(values)
	args := make([]any, 0, len(cols)+1)
	for _, c := range cols {
		args = append(args, values[c])
	}
	if !t.AppendOnly {
		cols = append(cols, "updated_at")
		args = append(args, updatedAt)
	}
	_, err = w.ExecContext(w.ctx,
		`INSERT INTO `+table+` (`+strings.Join(cols, ", ")+`) VALUES (`+placeholders(len(cols))+`)`, args...)
	return mapErr(err)
}

// update sets columns on every row matching where and returns the number of
// matching rows. Only columns whose value actually changes are written, and
// each changed row produces one op; rows without changes keep their
// updated_at.
func (w *writer) update(table, where string, whereArgs []any, set row) (int, error) {
	t := syncedTable(table)
	matches, err := w.diff(t, where, whereArgs, set)
	if err != nil {
		return 0, err
	}
	for _, m := range matches {
		if len(m.changed) == 0 {
			continue
		}
		updatedAt, err := w.record(t, m.pk, m.changed)
		if err != nil {
			return 0, err
		}
		changedCols := sortedKeys(m.changed)
		assign := make([]string, 0, len(changedCols)+1)
		args := make([]any, 0, len(changedCols)+1+len(t.PK))
		for _, c := range changedCols {
			assign = append(assign, c+` = ?`)
			args = append(args, m.changed[c])
		}
		assign = append(assign, `updated_at = ?`)
		args = append(args, updatedAt)
		args = append(args, pkArgs(t, m.pk)...)
		if _, err := w.ExecContext(w.ctx,
			`UPDATE `+table+` SET `+strings.Join(assign, ", ")+` WHERE `+pkWhere(t), args...); err != nil {
			return 0, mapErr(err)
		}
	}
	return len(matches), nil
}

// wouldChange reports how many rows match where and whether update with set
// would change any of them, without writing anything.
func (w *writer) wouldChange(table, where string, whereArgs []any, set row) (int, bool, error) {
	matches, err := w.diff(syncedTable(table), where, whereArgs, set)
	if err != nil {
		return 0, false, err
	}
	for _, m := range matches {
		if len(m.changed) > 0 {
			return len(matches), true, nil
		}
	}
	return len(matches), false, nil
}

// rowDiff is a row selected by diff with the columns of set whose value
// differs.
type rowDiff struct {
	pk      row
	changed row
}

// diff selects the rows of t matching where and compares them with set.
func (w *writer) diff(t db.Table, where string, whereArgs []any, set row) ([]rowDiff, error) {
	cols := sortedKeys(set)
	selectCols := append(slices.Clone(t.PK), cols...)
	rows, err := w.QueryContext(w.ctx,
		`SELECT `+strings.Join(selectCols, ", ")+` FROM `+t.Name+` WHERE `+where, whereArgs...)
	if err != nil {
		return nil, err
	}
	var matches []rowDiff
	for rows.Next() {
		vals := make([]any, len(selectCols))
		ptrs := make([]any, len(selectCols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			rows.Close()
			return nil, err
		}
		m := rowDiff{pk: row{}, changed: row{}}
		for i, c := range t.PK {
			m.pk[c] = op.Normalize(vals[i])
		}
		for i, c := range cols {
			if nv := op.Normalize(set[c]); op.Normalize(vals[len(t.PK)+i]) != nv {
				m.changed[c] = nv
			}
		}
		matches = append(matches, m)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return matches, nil
}

// upsert updates the row with the given primary key, live or tombstoned, or
// inserts it with pk and set when it does not exist.
func (w *writer) upsert(table string, pk, set row) error {
	t := syncedTable(table)
	n, err := w.update(table, pkWhere(t), pkArgs(t, pk), set)
	if err != nil || n > 0 {
		return err
	}
	values := row{}
	for k, v := range pk {
		values[k] = v
	}
	for k, v := range set {
		values[k] = v
	}
	return w.insert(table, values)
}

// requireUnique returns ErrConflict when a live row other than the one whose
// selfCol equals selfID already holds value in column col (the local pre-save
// check of §14.2). NULL values are never duplicates.
func (w *writer) requireUnique(table, col string, value any, selfCol, selfID string) error {
	if value == nil {
		return nil
	}
	var one int
	err := w.QueryRowContext(w.ctx,
		`SELECT 1 FROM `+table+` WHERE `+col+` = ? AND deleted_at IS NULL AND `+selfCol+` != ? LIMIT 1`,
		value, selfID).Scan(&one)
	switch {
	case err == sql.ErrNoRows:
		return nil
	case err != nil:
		return err
	}
	return ErrConflict
}

// holds reports whether the live row whose selfCol equals selfID already has
// value in column col. Updates use it to skip requireUnique for unchanged
// values, so a row that is part of an open uniqueness conflict stays editable.
func (w *writer) holds(table, col string, value any, selfCol, selfID string) (bool, error) {
	var one int
	err := w.QueryRowContext(w.ctx,
		`SELECT 1 FROM `+table+` WHERE `+selfCol+` = ? AND `+col+` IS ? AND deleted_at IS NULL`,
		selfID, value).Scan(&one)
	switch {
	case err == sql.ErrNoRows:
		return false, nil
	case err != nil:
		return false, err
	}
	return true, nil
}

// refreshConflicts re-evaluates open uniqueness conflicts of the tables
// written in this transaction, so that a local fix (e.g. a new member
// number) clears its flag. Local writes cannot create new duplicates because
// of requireUnique, so tables without open conflicts are skipped.
func (w *writer) refreshConflicts() error {
	for table := range w.touched {
		var pks []string
		rows, err := w.QueryContext(w.ctx,
			`SELECT pk FROM sync_conflicts WHERE tbl = ? UNION SELECT kept_pk FROM sync_conflicts WHERE tbl = ?`, table, table)
		if err != nil {
			return err
		}
		for rows.Next() {
			var pk string
			if err := rows.Scan(&pk); err != nil {
				rows.Close()
				return err
			}
			pks = append(pks, pk)
		}
		rows.Close()
		if err := rows.Err(); err != nil {
			return err
		}
		if len(pks) > 0 {
			if err := DetectUniqueConflicts(w.ctx, w.Tx, table, pks); err != nil {
				return err
			}
		}
	}
	return nil
}

// affected turns an update result into ErrNotFound when no row matched.
func affected(n int, err error) error {
	if err == nil && n == 0 {
		return ErrNotFound
	}
	return err
}
