package replica

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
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

// localDefault reports whether the column has a default that is not constant,
// such as the time of the insert: each device then fills in its own value.
func (c column) localDefault() bool {
	_, constant := constantDefault(c.dflt.String)
	return c.hasDefault && !constant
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

// ScrubOp replaces the values of purged columns in o with their erased
// values, so that a local copy of an op (sync_history) never stores a value
// a purge erased (§15.3 rule 5). Other columns are left as they are.
func ScrubOp(ctx context.Context, tx *sql.Tx, o *op.Op) error {
	if _, ok := db.SyncedTable(o.T); !ok {
		return nil
	}
	marks, err := store.PurgeMarks(ctx, tx, o.T, op.EncodePK(o.PK))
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

// The values of sync_outbox.taken_back. docs/data-model.md lists what changes
// them. taken_from names the void segment meant below.
const (
	// OutboxOwn: the change was made here and never sent as far as the entry
	// knows. What it loses to a purge is lost.
	OutboxOwn = 0
	// OutboxTakenBack: the change was sent in a segment that is void now, and
	// waits to be sent again. That segment still holds all of it.
	OutboxTakenBack = 1
	// OutboxReduced: such a change that lost columns to a purge. If the purge
	// stops counting, a rebuild completes it from the segment.
	OutboxReduced = 2
	// OutboxEmpty: such a change with no column left. Only the entry waits, there
	// is nothing to send.
	OutboxEmpty = 3
)

// DropPurged prepares o for sync_outbox: every change that gets there goes
// through it or scrubTraces. It applies dropPurged with the purge marks of the
// row, and with erased set as if the whole row were purged: its purge may still
// wait for the row. It reports whether it changed anything.
func DropPurged(ctx context.Context, tx *sql.Tx, o *op.Op, erased bool) (bool, error) {
	if _, ok := db.SyncedTable(o.T); !ok {
		return false, nil
	}
	marks, err := store.PurgeMarks(ctx, tx, o.T, op.EncodePK(o.PK))
	if err != nil {
		return false, err
	}
	if erased {
		marks[PurgeAll] = true
	}
	if len(marks) == 0 {
		return false, nil
	}
	m, err := meta(ctx, tx, o.T)
	if err != nil {
		return false, err
	}
	foreign, err := purgedByOther(ctx, tx, o.T, op.EncodePK(o.PK))
	if err != nil {
		return false, err
	}
	return dropPurged(m, marks, o, foreign), nil
}

// NoteErased notes in sync_erased_changes that this device's own final erasure of the
// row of o with the HLC erasure took columns from o before o was sent under the
// selected ACL. While that erasure is noted as never sent, o goes out only without
// them (DropErased).
func NoteErased(ctx context.Context, tx *sql.Tx, o op.Op, erasure string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sync_erased_changes (tbl, pk, purge_hlc, hlc) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		o.T, op.EncodePK(o.PK), erasure, o.HLC)
	return err
}

// DropErased leaves of o, a change of this device, what an own final erasure of its row
// left (dropPurged), although that erasure is not applied any more, and reports whether
// it changed anything. The set given is not modified.
func DropErased(ctx context.Context, q Queryer, o *op.Op) (bool, error) {
	if _, ok := db.SyncedTable(o.T); !ok {
		return false, nil
	}
	m, err := meta(ctx, q, o.T)
	if err != nil {
		return false, err
	}
	o.Set = maps.Clone(o.Set)
	return dropPurged(m, map[string]bool{PurgeAll: true}, o, false), nil
}

// purgedByOther reports whether the newest purge of a row, or one that waits for
// it, was made by another device.
func purgedByOther(ctx context.Context, tx *sql.Tx, table, pkText string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx,
		`WITH self AS (SELECT COALESCE((SELECT device_id FROM sync_device WHERE id = 1), '') AS id)
		 SELECT EXISTS (SELECT 1 FROM sync_field_clock, self
		     WHERE tbl = ?1 AND pk = ?2 AND col = ?3 AND purged = 1 AND COALESCE(device_id, '') NOT IN ('', self.id))
		   OR EXISTS (SELECT 1 FROM sync_pending, self
		     WHERE device_id != self.id AND CASE WHEN json_valid(op) THEN json_extract(op, '$.t') = ?1
		       AND json_extract(op, '$.pk') = ?2 AND json_extract(op, '$.purge') IS NOT NULL END)`,
		table, pkText, PurgeAll).Scan(&found)
	return found, err
}

// dropPurged removes the purged columns from the set of o, a change that waits to
// be sent, and reports whether it changed anything. With an erased value instead,
// the change would overwrite what the others have if the purge turns out not to
// count (§8.3). If it counts, every device erases these columns anyway.
//
// An op that inserts its row keeps the columns the row cannot exist without
// (Apply), with the erased value: otherwise it and every later change of the row
// would wait on every device for good. If another device made the purge (foreign) of
// a row that others can make too (sharedKey), there may be a value of theirs to
// overwrite. The op loses these columns too then, which marks it for
// CompleteInsert: whether the others get the row without it shows only when it is
// sent. That the author of the purge had the row does not tell, as it may have had
// it from this very op.
func dropPurged(m *tableMeta, marks map[string]bool, o *op.Op, foreign bool) bool {
	insert := m.inserts(o) && !(foreign && m.sharedKey())
	changed := false
	for c := range purgedColumns(m, marks) {
		v, ok := o.Set[c]
		if !ok {
			continue
		}
		col := m.columns[c]
		if !insert || !col.notNull || col.hasDefault {
			delete(o.Set, c)
			changed = true
		} else if e := col.erased(); v != e {
			o.Set[c] = e
			changed = true
		}
	}
	return changed
}

// CompleteInsert gives o, a change about to be sent, the columns back that its row
// cannot exist without and that dropPurged took, with the erased value, and reports
// whether it did. An insert lacks them for no other reason. It stays without them if
// the row is proven to be made by a change of another device: an op in sync_history
// that sets all these columns, or their field clocks, which may be all that is known
// of a row from a snapshot. revoked maps each revoked device to its last segment that
// counts; the clocks do not name the segment, so such a device's are no proof.
//
// Without a proof the erased value can still overwrite an older one: of a change
// that was not read in yet, or of a snapshot row whose clocks tell nothing any more
// (replaced by this op or by the purge, or of a revoked device). The caller has to
// apply the completed o here too, or this device would keep that older value.
func CompleteInsert(ctx context.Context, tx *sql.Tx, o *op.Op, revoked map[string]uint64) (bool, error) {
	if _, ok := db.SyncedTable(o.T); !ok || o.Purge != nil {
		return false, nil
	}
	m, err := meta(ctx, tx, o.T)
	if err != nil {
		return false, err
	}
	if !m.inserts(o) {
		return false, nil
	}
	var lacks []string
	for _, c := range m.purgeable() {
		if _, ok := o.Set[c]; !ok && m.columns[c].notNull && !m.columns[c].hasDefault {
			lacks = append(lacks, c)
		}
	}
	if len(lacks) == 0 {
		return false, nil
	}
	cols, err := json.Marshal(lacks)
	if err != nil {
		return false, err
	}
	upTo, err := json.Marshal(revoked)
	if err != nil {
		return false, err
	}
	var made bool
	err = tx.QueryRowContext(ctx,
		`WITH self AS (SELECT COALESCE((SELECT device_id FROM sync_device WHERE id = 1), '') AS id),
		      cols AS (SELECT value AS col FROM json_each(?3)),
		      revoked AS (SELECT key AS id, value AS seq FROM json_each(?4) WHERE key IS NOT NULL)
		 SELECT EXISTS (SELECT 1 FROM sync_history h, self
		     WHERE h.tbl = ?1 AND h.pk = ?2 AND h.device_id != self.id
		       AND NOT EXISTS (SELECT 1 FROM revoked r WHERE r.id = h.device_id AND h.seq > r.seq)
		       AND NOT EXISTS (SELECT 1 FROM cols WHERE json_extract(h.op, '$.set.' || cols.col) IS NULL))
		   OR NOT EXISTS (SELECT 1 FROM cols WHERE NOT EXISTS (SELECT 1 FROM sync_field_clock c, self
		     WHERE c.tbl = ?1 AND c.pk = ?2 AND c.col = cols.col AND c.purged = 0
		       AND COALESCE(c.device_id, '') NOT IN ('', self.id) AND c.device_id NOT IN (SELECT id FROM revoked)))`,
		o.T, op.EncodePK(o.PK), string(cols), string(upTo)).Scan(&made)
	if err != nil || made {
		return false, err
	}
	o.Set = maps.Clone(o.Set)
	for _, c := range lacks {
		o.Set[c] = m.columns[c].erased()
	}
	return true, nil
}

// inserts reports whether o was written as an insert: only those set the primary
// key columns (writer.insert in package store). created_at does not tell: some
// inserts leave it to its default, and some updates set it.
func (m *tableMeta) inserts(o *op.Op) bool {
	for _, c := range m.PK {
		if _, ok := o.Set[c]; !ok {
			return false
		}
	}
	return true
}

// sharedKey reports whether two devices can make the same row: its key names other
// rows, such as the member, and is no new id. No table refers to such a row.
func (m *tableMeta) sharedKey() bool {
	return slices.ContainsFunc(m.fks, func(fk foreignKey) bool { return m.columns[fk.from].pk })
}

// purgedColumns returns the columns the purge marks of a row cover.
func purgedColumns(m *tableMeta, marks map[string]bool) map[string]bool {
	purged := maps.Clone(marks)
	if marks[PurgeAll] {
		for _, c := range m.purgeable() {
			purged[c] = true
		}
	}
	return purged
}

// scrubSet replaces the values of the purged columns in set.
func scrubSet(m *tableMeta, marks map[string]bool, set map[string]any) bool {
	changed := false
	purged := purgedColumns(m, marks)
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
// copy synced values: sync_history, sync_outbox and sync_pending, then
// audit_log and sync_conflicts (scrubLocalCopies) (§15.3 rule 5). A change in
// sync_outbox loses the purged columns (dropPurged), and is removed if it has no
// other, unless a void segment holds it (OutboxTakenBack); elsewhere the erased
// values take their place. If the person erases the row now (PurgeOwn), the change is
// noted as well (NoteErased). It runs in
// the transaction that applies the purge, for received purges and for the
// erasure of a member (PurgeOwn) alike; any error fails the whole purge.
//
// Only entries of the purged row are read and decoded: sync_history is
// filtered by its tbl and pk columns, sync_outbox and sync_pending by the
// table in the stored JSON and then by the primary key. An entry of another
// row that cannot be decoded is skipped; it does not hold values of this
// row and must not block the purge. An entry of this row that cannot be
// decoded fails the transaction, because its values could not be erased.
func (a *Applier) scrubTraces(m *tableMeta, pkText string) error {
	marks, err := store.PurgeMarks(a.ctx, a.tx, m.Name, pkText)
	if err != nil {
		return err
	}
	type entry struct {
		id    int64
		raw   string
		taken int // sync_outbox.taken_back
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
			if err := rows.Scan(&e.id, &e.raw, &e.taken); err != nil {
				return nil, err
			}
			out = append(out, e)
		}
		return out, rows.Err()
	}
	// The table named in a stored op or change; NULL for malformed JSON
	// (CASE keeps json_extract from failing on it).
	const ofTable = ` WHERE CASE WHEN json_valid(op) THEN json_extract(op, '$.t') END = ?`
	// Ops in sync_history: the query selects only those of this row.
	entries, err := read(`SELECT id, op, 0 FROM sync_history WHERE tbl = ? AND pk = ?`, m.Name, pkText)
	if err != nil {
		return err
	}
	for _, e := range entries {
		o, err := decodeOp(e.raw)
		if err != nil {
			return fmt.Errorf("replica: erase %s %s in a stored op: %w", m.Name, pkText, err)
		}
		if !scrubSet(m, marks, o.Set) {
			continue
		}
		data, err := json.Marshal(o)
		if err != nil {
			return err
		}
		if _, err := a.tx.ExecContext(a.ctx, `UPDATE sync_history SET op = ? WHERE id = ?`, string(data), e.id); err != nil {
			return err
		}
	}
	// Changes in sync_outbox.
	if entries, err = read(`SELECT seq, op, taken_back FROM sync_outbox`+ofTable, m.Name); err != nil {
		return err
	}
	foreign, err := purgedByOther(a.ctx, a.tx, m.Name, pkText)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !storedRowIs(e.raw, m.Name, pkText) {
			continue
		}
		o, err := decodeOp(e.raw)
		if err != nil {
			return fmt.Errorf("replica: erase %s %s in an unsent op: %w", m.Name, pkText, err)
		}
		if !dropPurged(m, marks, &o, foreign) {
			continue
		}
		if a.erasure != "" {
			// A backup may still have all of it.
			if err := NoteErased(a.ctx, a.tx, o, a.erasure); err != nil {
				return err
			}
		}
		if len(o.Set) == 0 && e.taken == OutboxOwn {
			if _, err := a.tx.ExecContext(a.ctx, `DELETE FROM sync_outbox WHERE seq = ?`, e.id); err != nil {
				return err
			}
			continue
		}
		if err := UpdateOutbox(a.ctx, a.tx, e.id, o, TakenBackState(e.taken != OutboxOwn, true, &o)); err != nil {
			return err
		}
	}
	// Changes in sync_pending.
	entries, err = read(`SELECT id, op, 0 FROM sync_pending`+ofTable, m.Name)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if !storedRowIs(e.raw, m.Name, pkText) {
			continue
		}
		var ch Change
		if err := decodeChange(e.raw, &ch); err != nil {
			return fmt.Errorf("replica: erase %s %s in a pending change: %w", m.Name, pkText, err)
		}
		if !scrubSet(m, marks, ch.Set) {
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
	return scrubLocalCopies(a.ctx, a.tx, m.Name, pkText)
}

// TakenBackState returns sync_outbox.taken_back of the change o. taken: a void
// segment holds all of it. dropped: o lost columns to a purge (DropPurged).
func TakenBackState(taken, dropped bool, o *op.Op) int {
	switch {
	case !taken:
		return OutboxOwn
	case !dropped:
		return OutboxTakenBack
	case len(o.Set) == 0:
		return OutboxEmpty
	}
	return OutboxReduced
}

// UpdateOutbox replaces the change of the entry seq of sync_outbox. Unless state is
// OutboxOwn, the entry goes on naming its void segment (taken_from).
func UpdateOutbox(ctx context.Context, tx *sql.Tx, seq int64, o op.Op, state int) error {
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE sync_outbox SET op = ?1, taken_back = ?2, taken_from = CASE WHEN ?2 != 0 THEN taken_from END WHERE seq = ?3`, string(data), state, seq)
	return err
}

// ReducePending leaves only the columns of o in the copy of this change in
// sync_pending, or removes it if o has none. The purge of its row waits there too
// (DropPurged with erased set). device is the author, this device.
func ReducePending(ctx context.Context, tx *sql.Tx, scope db.Scope, device string, o op.Op) error {
	rows, err := tx.QueryContext(ctx, `SELECT id, op FROM sync_pending WHERE scope = ? AND device_id = ? AND hlc = ?`, scope, device, o.HLC)
	if err != nil {
		return err
	}
	found := map[int64]string{}
	for rows.Next() {
		var id int64
		var raw string
		if err := rows.Scan(&id, &raw); err != nil {
			rows.Close()
			return err
		}
		if storedRowIs(raw, o.T, op.EncodePK(o.PK)) {
			found[id] = raw
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return err
	}
	for id, raw := range found {
		var ch Change
		if err := decodeChange(raw, &ch); err != nil {
			return err
		}
		if ch.Purge != nil {
			continue
		}
		if len(o.Set) == 0 {
			if _, err := tx.ExecContext(ctx, `DELETE FROM sync_pending WHERE id = ?`, id); err != nil {
				return err
			}
			continue
		}
		ch.Set = o.Set
		data, err := json.Marshal(ch)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sync_pending SET op = ? WHERE id = ?`, string(data), id); err != nil {
			return err
		}
	}
	return nil
}

// auditEntitiesOf maps a table on the purge allowlist to the entity names
// under which the audit log names one of its rows by the row's id: the
// names the handlers write (store.Audit) and the Prisma names of imported
// entries (importLegacy in package db). It is a fixed list, like the
// allowlist; a table without an entry has no audit entries named by its
// row id.
var auditEntitiesOf = map[string][]string{
	"members":               {"Member", "MemberFeeModel", "SepaMandate", "MemberDataExport", "MemberErasure"},
	"member_honors":         {"MemberHonor"},
	"member_qualifications": {"MemberQualification"},
	"member_guardians":      {"MemberGuardian"},
	"inventory_loans":       {"InventoryLoan"},
}

// scrubLocalCopies removes the values of a purged row from the local tables
// that are not op copies (§15.3 rule 5, ADR 0004 section 2.2). It runs in
// the transaction of the purge, after the row was erased and tombstoned:
//
//   - audit_log: data is set to NULL for every entry that names the row:
//     entity is one of the table's names in auditEntitiesOf and entity_id
//     is the row's id. The id alone is not enough: a received purge comes
//     from another device, which could give a member the id of a finance
//     transaction, and entries of tables off the allowlist (finance, § 147
//     AO) must keep their data. A table without names, or a row without an
//     "id" key, leaves the audit log alone. Legacy entries whose id could
//     not be mapped ("legacy:<n>") name no row and keep their data. This is
//     the only update ever made to the append-only table.
//   - sync_conflicts: the uniqueness check of §14.2 runs again for the row.
//     The row is no longer live, so every entry that names it (as pk or
//     kept_pk) goes away, and the values it was flagged for or kept are
//     re-decided among the remaining live rows.
func scrubLocalCopies(ctx context.Context, tx *sql.Tx, table, pkText string) error {
	pk, err := op.DecodePK(pkText)
	if err != nil {
		return err
	}
	entities := auditEntitiesOf[table]
	if id, ok := pk["id"].(string); ok && len(pk) == 1 && id != "" && len(entities) > 0 {
		args := make([]any, 0, len(entities)+1)
		for _, e := range entities {
			args = append(args, e)
		}
		args = append(args, id)
		if _, err := tx.ExecContext(ctx,
			`UPDATE audit_log SET data = NULL WHERE data IS NOT NULL AND entity IN (?`+strings.Repeat(`, ?`, len(entities)-1)+`) AND entity_id = ?`,
			args...); err != nil {
			return fmt.Errorf("replica: erase %s %s in the audit log: %w", table, pkText, err)
		}
	}
	if err := store.DetectUniqueConflicts(ctx, tx, table, []string{pkText}); err != nil {
		return fmt.Errorf("replica: erase %s %s in the uniqueness conflicts: %w", table, pkText, err)
	}
	return nil
}

// PurgeOwn applies a ["*"] purge op written on this device (the erasure of
// a member, ADR 0004 section 1) to its row in tx, as a received purge is
// applied: erased values, purge marks and the removal of the values from
// sync_history, sync_outbox, sync_pending, audit_log and sync_conflicts
// (scrubTraces). The op must pass the checks of
// a received op of this app's schema version (allowlist and form), and its
// row must exist. device is this device's id, "" before it has one; the
// field clocks then carry no device id, like every clock the store writes
// in local mode. It is a store.RowPurger.
func PurgeOwn(ctx context.Context, tx *sql.Tx, o op.Op, clockEpoch int64, device string) error {
	t, ok := db.SyncedTable(o.T)
	if !ok {
		return fmt.Errorf("%w: %s is not a synced table", ErrInvalidPurge, o.T)
	}
	if o.Purge == nil {
		return fmt.Errorf("%w: %s: op without purge", ErrInvalidPurge, o.T)
	}
	if err := Validate(ctx, tx, segment.SchemaVersion, t.Scope, &o); err != nil {
		return err
	}
	if clockEpoch < 1 {
		return fmt.Errorf("replica: purge %s: clock epoch %d", o.T, clockEpoch)
	}
	a := NewApplier(ctx, tx)
	a.erasure = o.HLC
	res, err := a.Apply(FromOp(o, uint64(clockEpoch), device))
	if err != nil {
		return err
	}
	if res.Pending != "" {
		return fmt.Errorf("replica: purge %s %s: %s", o.T, op.EncodePK(o.PK), res.Pending)
	}
	if device == "" {
		if _, err := tx.ExecContext(ctx, `UPDATE sync_field_clock SET device_id = NULL WHERE tbl = ? AND pk = ? AND device_id = ''`,
			o.T, op.EncodePK(o.PK)); err != nil {
			return err
		}
	}
	return nil
}

// storedRowIs reports whether a stored op or change (JSON with "t" and
// "pk") belongs to the row table/pkText. Anything that cannot be read that
// far is not that row: its primary key would not encode to pkText.
func storedRowIs(raw, table, pkText string) bool {
	var r struct {
		T  string          `json:"t"`
		PK json.RawMessage `json:"pk"`
	}
	if err := json.Unmarshal([]byte(raw), &r); err != nil || r.T != table {
		return false
	}
	pk, err := op.DecodePK(string(r.PK))
	return err == nil && op.EncodePK(pk) == pkText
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
