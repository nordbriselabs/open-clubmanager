package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// PurgeSchema is the sync schema version that introduces purge ops and
// purge marks in snapshots (docs/sync-protocol.md §15.3, §16; ADR 0004).
const PurgeSchema = 9

// PurgeAll is the only purge form admitted by PurgeSchema: every column of
// the row except keys, foreign keys and the timestamps.
const PurgeAll = "*"

// purgeAllowlists holds, per sync schema version that changed it, the
// tables a purge may target and the scope each must be in (ADR 0004,
// sections 2.1 and 3). The list is a fixed constant per schema version: it
// is written out here, never derived from db.SyncedTables or from the
// tables of a scope, so a table added to a scope later is not covered until
// a new schema version lists it. A version without an entry uses the list
// of the nearest older version; versions before PurgeSchema admit no purge.
// Finance and SEPA tables, finance_transaction_bank and donors are never on
// it (§ 147 AO).
var purgeAllowlists = map[int]map[string]db.Scope{
	PurgeSchema: {
		"members":               db.ScopeMembersCore,
		"member_roles":          db.ScopeMembersCore,
		"member_groups":         db.ScopeMembersCore,
		"member_sections":       db.ScopeMembersCore,
		"member_honors":         db.ScopeMembersCore,
		"member_membership":     db.ScopeMembersCore,
		"member_qualifications": db.ScopeMembersCore,
		"household_members":     db.ScopeMembersCore,
		"event_attendance":      db.ScopeMembersCore,
		"member_contacts":       db.ScopeMembersContact,
		"member_guardians":      db.ScopeMembersContact,
		"member_bank_details":   db.ScopeMembersBank,
		"member_sepa_mandates":  db.ScopeMembersBank,
		"inventory_loans":       db.ScopeInventory,
	},
}

// PurgeAllowlist returns the tables a purge may target in segments and
// snapshots of the given schema version, with the scope of each. The result
// must not be modified.
func PurgeAllowlist(schema int) map[string]db.Scope {
	best := 0
	for v := range purgeAllowlists {
		if v <= schema && v > best {
			best = v
		}
	}
	return purgeAllowlists[best]
}

// ErrInvalidPurge is returned for a purge op or a purge mark that breaks the
// receiver rules of §15.3 (ADR 0004, section 2.1). It wraps ErrInvalidOp.
var ErrInvalidPurge = fmt.Errorf("%w: purge", ErrInvalidOp)

// IsPurgeAll reports whether purge is ["*"].
func IsPurgeAll(purge []string) bool {
	return len(purge) == 1 && purge[0] == PurgeAll
}

// checkPurge applies the allowlist and form rules of a schema version to the
// purge of a row in scope (§13.2 check 11). The checks that depend on the
// op (set) or the ACL are made by the callers.
func checkPurge(schema int, scope db.Scope, table string, purge []string) error {
	if s, ok := PurgeAllowlist(schema)[table]; !ok || s != scope {
		return fmt.Errorf("%w: table %s in scope %s is not on the allowlist of schema %d", ErrInvalidPurge, table, scope, schema)
	}
	if !IsPurgeAll(purge) {
		return fmt.Errorf("%w: %s: only [\"*\"] is admitted in schema %d", ErrInvalidPurge, table, schema)
	}
	return nil
}

// validatePurgeOp checks the purge of an op: allowlist and form, and a
// ["*"] op carries set.deleted_at (a tombstone) and nothing else.
func validatePurgeOp(schema int, scope db.Scope, o *op.Op) error {
	if err := checkPurge(schema, scope, o.T, o.Purge); err != nil {
		return err
	}
	if v, ok := o.Set["deleted_at"].(string); len(o.Set) != 1 || !ok || v == "" {
		return fmt.Errorf("%w: %s: a [\"*\"] purge sets deleted_at and nothing else", ErrInvalidPurge, o.T)
	}
	return nil
}

// purgeable lists the columns a ["*"] purge erases in the local schema:
// every column except primary key and foreign key columns, created_at,
// updated_at and deleted_at (§15.3 rule 1). Columns added by later
// migrations are included automatically.
func (m *tableMeta) purgeable() []string {
	keep := map[string]bool{"created_at": true, "updated_at": true, "deleted_at": true}
	for _, fk := range m.fks {
		keep[fk.from] = true
	}
	var out []string
	for name, c := range m.columns {
		if !c.pk && !keep[name] {
			out = append(out, name)
		}
	}
	slices.Sort(out)
	return out
}

// PurgeableColumns returns the columns a ["*"] purge erases in table.
func PurgeableColumns(ctx context.Context, tx Queryer, table string) ([]string, error) {
	m, err := meta(ctx, tx, table)
	if err != nil {
		return nil, err
	}
	return m.purgeable(), nil
}

// erased returns the erased value of a column (§15.3 rule 3): NULL if the
// column is nullable, otherwise its constant SQL default, otherwise ” for
// text and 0 for numbers. It depends only on the schema, so every device of
// the same schema version writes the same value.
func (c column) erased() any {
	if !c.notNull {
		return nil
	}
	if c.dflt.Valid {
		if v, ok := constantDefault(c.dflt.String); ok {
			return v
		}
	}
	t := strings.ToUpper(c.typ)
	switch {
	case strings.Contains(t, "INT"):
		return int64(0)
	case strings.Contains(t, "CHAR"), strings.Contains(t, "CLOB"), strings.Contains(t, "TEXT"),
		strings.Contains(t, "BLOB"), t == "":
		return ""
	default: // REAL, NUMERIC and the like
		return int64(0)
	}
}

// constantDefault parses a column default as pragma_table_info reports it.
// Expressions (such as strftime(...)) are not constant.
func constantDefault(s string) (any, bool) {
	s = strings.TrimSpace(s)
	if len(s) >= 2 && s[0] == '\'' && s[len(s)-1] == '\'' {
		return strings.ReplaceAll(s[1:len(s)-1], "''", "'"), true
	}
	if i, err := strconv.ParseInt(s, 10, 64); err == nil {
		return i, true
	}
	if f, err := strconv.ParseFloat(s, 64); err == nil {
		return f, true
	}
	switch strings.ToUpper(s) {
	case "TRUE":
		return int64(1), true
	case "FALSE":
		return int64(0), true
	}
	return nil, false
}

// purgeMarks returns the purge marks of a row: purged columns, and "*" for
// a row purged with ["*"].
func purgeMarks(ctx context.Context, tx *sql.Tx, table, pkText string) (map[string]bool, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT col FROM sync_field_clock WHERE tbl = ? AND pk = ? AND purged = 1`, table, pkText)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var col string
		if err := rows.Scan(&col); err != nil {
			return nil, err
		}
		out[col] = true
	}
	return out, rows.Err()
}

// ScrubOp replaces the values of purged columns in o with their erased
// values, so that a local copy of an op (sync_history) never stores a value
// a purge erased (§15.3 rule 5). Other columns are left as they are.
func ScrubOp(ctx context.Context, tx *sql.Tx, o *op.Op) error {
	if _, ok := db.SyncedTable(o.T); !ok {
		return nil
	}
	marks, err := purgeMarks(ctx, tx, o.T, op.EncodePK(o.PK))
	if err != nil || len(marks) == 0 {
		return err
	}
	m, err := meta(ctx, tx, o.T)
	if err != nil {
		return err
	}
	scrubSet(m, marks, o.Set)
	return nil
}

// scrubSet replaces the values of the purged columns in set.
func scrubSet(m *tableMeta, marks map[string]bool, set map[string]any) bool {
	changed := false
	purged := map[string]bool{}
	for c := range marks {
		purged[c] = true
	}
	if marks[PurgeAll] {
		for _, c := range m.purgeable() {
			purged[c] = true
		}
	}
	for c := range set {
		if !purged[c] {
			continue
		}
		e := m.columns[c].erased()
		if set[c] != e {
			set[c] = e
			changed = true
		}
	}
	return changed
}

// scrubTraces removes the values of a purged row from the local tables that
// copy synced values: sync_history, sync_outbox and sync_pending (§15.3
// rule 5). It runs in the transaction that applies the purge.
func (a *Applier) scrubTraces(m *tableMeta, pkText string) error {
	marks, err := purgeMarks(a.ctx, a.tx, m.Name, pkText)
	if err != nil {
		return err
	}
	type entry struct {
		id  int64
		raw string
	}
	read := func(query string, args ...any) ([]entry, error) {
		rows, err := a.tx.QueryContext(a.ctx, query, args...)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		var out []entry
		for rows.Next() {
			var e entry
			if err := rows.Scan(&e.id, &e.raw); err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	}
	// Ops in sync_history and sync_outbox.
	for _, q := range []struct {
		sel, upd string
		args     []any
	}{
		{`SELECT id, op FROM sync_history WHERE tbl = ? AND pk = ?`, `UPDATE sync_history SET op = ? WHERE id = ?`, []any{m.Name, pkText}},
		{`SELECT seq, op FROM sync_outbox`, `UPDATE sync_outbox SET op = ? WHERE seq = ?`, nil},
	} {
		entries, err := read(q.sel, q.args...)
		if err != nil {
			return err
		}
		for _, e := range entries {
			o, err := decodeOp(e.raw)
			if err != nil {
				return err
			}
			if o.T != m.Name || op.EncodePK(o.PK) != pkText || !scrubSet(m, marks, o.Set) {
				continue
			}
			data, err := json.Marshal(o)
			if err != nil {
				return err
			}
			if _, err := a.tx.ExecContext(a.ctx, q.upd, string(data), e.id); err != nil {
				return err
			}
		}
	}
	// Changes in sync_pending.
	entries, err := read(`SELECT id, op FROM sync_pending`)
	if err != nil {
		return err
	}
	for _, e := range entries {
		var ch Change
		if err := decodeChange(e.raw, &ch); err != nil {
			return err
		}
		if ch.T != m.Name || op.EncodePK(ch.PK) != pkText || !scrubSet(m, marks, ch.Set) {
			continue
		}
		data, err := json.Marshal(ch)
		if err != nil {
			return err
		}
		if _, err := a.tx.ExecContext(a.ctx, `UPDATE sync_pending SET op = ? WHERE id = ?`, string(data), e.id); err != nil {
			return err
		}
	}
	return nil
}

// decodeOp parses a stored op with integral numbers as int64.
func decodeOp(raw string) (op.Op, error) {
	var o op.Op
	if err := json.Unmarshal([]byte(raw), &o); err != nil {
		return o, err
	}
	var r struct {
		PK  json.RawMessage `json:"pk"`
		Set json.RawMessage `json:"set"`
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		return o, err
	}
	pk, err := op.DecodePK(string(r.PK))
	if err != nil {
		return o, err
	}
	set := map[string]any{}
	if len(r.Set) > 0 && string(r.Set) != "null" {
		if set, err = op.DecodePK(string(r.Set)); err != nil {
			return o, err
		}
	}
	o.PK, o.Set = pk, set
	return o, nil
}
