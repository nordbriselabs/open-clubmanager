package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

var (
	// ErrMemberNotLeft is returned when a member to erase has neither an exit
	// date on or before today nor a tombstone (ADR 0004 section 1, point 1).
	ErrMemberNotLeft = errors.New("member has not left the club")
	// ErrErasureConfirmation is returned when the confirmation of an erasure
	// is missing or does not match the member's last name.
	ErrErasureConfirmation = errors.New("erasure not confirmed")
	// ErrAlreadyErased is returned when the member row was already erased.
	ErrAlreadyErased = errors.New("member already erased")
)

// ScopesNotWritableError is returned when an erasure would write to scopes
// this device may not write. Nothing is written. It matches
// ErrReadOnlyScope.
type ScopesNotWritableError struct {
	Scopes []db.Scope
}

func (e *ScopesNotWritableError) Error() string {
	names := make([]string, len(e.Scopes))
	for i, s := range e.Scopes {
		names[i] = string(s)
	}
	return "no write access to " + strings.Join(names, ", ")
}

func (e *ScopesNotWritableError) Is(target error) bool { return target == ErrReadOnlyScope }

// erasureTables lists the tables whose rows of a member an erasure purges
// with ["*"], with the columns that name the member (ADR 0004 section 3). It
// must match the purge allowlist of the sync schema version this app writes
// (replica.PurgeAllowlist); a test checks that.
var erasureTables = []struct {
	table string
	cols  []string
}{
	{"members", []string{"id"}},
	{"member_roles", []string{"member_id"}},
	{"member_groups", []string{"member_id"}},
	{"member_sections", []string{"member_id"}},
	{"member_honors", []string{"member_id"}},
	{"member_membership", []string{"member_id"}},
	{"member_qualifications", []string{"member_id"}},
	{"household_members", []string{"member_id"}},
	{"event_attendance", []string{"member_id"}},
	{"member_contacts", []string{"member_id"}},
	{"member_guardians", []string{"member_id", "guardian_member_id"}},
	{"member_bank_details", []string{"member_id"}},
	{"member_sepa_mandates", []string{"member_id"}},
	{"inventory_loans", []string{"member_id"}},
}

// ErasureTables returns the tables an erasure purges, with their scopes.
func ErasureTables() map[string]db.Scope {
	out := map[string]db.Scope{}
	for _, e := range erasureTables {
		out[e.table] = syncedTable(e.table).Scope
	}
	return out
}

// RowPurger applies a ["*"] purge op written on this device to its row in
// tx: it writes the erased values and the purge marks and removes the values
// from the local copies (replica.PurgeOwn). clockEpoch is the clock epoch of
// the row's scope; device is this device's id, "" before it has one.
type RowPurger func(ctx context.Context, tx *sql.Tx, o op.Op, clockEpoch int64, device string) error

// EraseInput is the confirmed request to erase a member.
type EraseInput struct {
	// ConfirmLastName must repeat the member's last name, or the member's id
	// if the last name is empty.
	ConfirmLastName string
	// Today is the current local date; an exit date on or before it counts
	// as left.
	Today time.Time
}

// ErasureResult says what an erasure wrote.
type ErasureResult struct {
	// Rows is the number of rows purged.
	Rows int
	// Scopes are the scopes that received purge ops, sorted.
	Scopes []db.Scope
}

// erasureRow is one row of the member to purge.
type erasureRow struct {
	t         db.Table
	pk        row
	deletedAt string
}

// HasLeftBy reports whether a stored exit date lies on or before the calendar
// day of day, so that the member may be erased (ADR 0004 section 1). A date
// the app cannot read (readTime) is shown as empty and counts as none: another
// device can send any text, and as text "01.01.2099" sorts before today.
func HasLeftBy(exitDate string, day time.Time) bool {
	// Every format readTime accepts starts with the day as YYYY-MM-DD.
	return readableDate(exitDate) && exitDate[:len(time.DateOnly)] <= day.Format(time.DateOnly)
}

// EraseMember erases the personal data of a member who has left the club
// (ADR 0004 sections 1 to 3), in one transaction: it tombstones the member
// and its dependants as DeleteMember does (if not done yet), then purges
// every row of the member in the tables of section 3 with ["*"] through
// purge and records one purge op per row in the outbox. Finance and SEPA
// records, users, app roles and the ACL are not touched.
//
// Before anything is kept, every scope the erasure writes must be writable
// (writable); otherwise it fails with *ScopesNotWritableError and nothing is
// written. Any error rolls the whole erasure back.
func (s *Store) EraseMember(ctx context.Context, id string, in EraseInput, writable func(db.Scope) bool, purge RowPurger) (ErasureResult, error) {
	var res ErasureResult
	err := s.inWriteTx(ctx, func(w *writer) error {
		var lastName string
		var exit, deleted sql.NullString
		err := w.QueryRowContext(ctx, `SELECT last_name, exit_date, deleted_at FROM members WHERE id = ?`, id).
			Scan(&lastName, &exit, &deleted)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		marks, err := PurgeMarks(ctx, w.Tx, "members", op.EncodePK(row{"id": id}))
		if err != nil {
			return err
		}
		if marks["*"] {
			return ErrAlreadyErased
		}
		if deleted.String == "" && !HasLeftBy(exit.String, in.Today) {
			return ErrMemberNotLeft
		}
		// A member without a last name (a legacy import may leave it empty)
		// is confirmed with its id instead.
		want := strings.TrimSpace(lastName)
		if want == "" {
			want = id
		}
		if confirm := strings.TrimSpace(in.ConfirmLastName); confirm == "" || confirm != want {
			return ErrErasureConfirmation
		}

		if _, err := tombstoneMember(w, id); err != nil {
			return err
		}
		rows, err := erasureRowsOf(w, id)
		if err != nil {
			return err
		}
		for _, r := range rows {
			w.scopes[r.t.Scope] = true
		}
		var denied []db.Scope
		for sc := range w.scopes {
			if !writable(sc) {
				denied = append(denied, sc)
			}
		}
		if len(denied) > 0 {
			slices.Sort(denied)
			return &ScopesNotWritableError{Scopes: denied}
		}

		var device string
		if err := w.QueryRowContext(ctx, `SELECT COALESCE(device_id, '') FROM sync_device WHERE id = 1`).Scan(&device); err != nil {
			return err
		}
		// purge applies each op like a received purge, which also clears
		// the local copies of the row: op copies, audit_log.data and the
		// uniqueness conflicts (replica.PurgeOwn, ADR 0004 section 2.2).
		scopes := map[db.Scope]bool{}
		for _, r := range rows {
			if err := w.recordPurge(r, device, purge); err != nil {
				return err
			}
			scopes[r.t.Scope] = true
		}
		res.Rows = len(rows)
		for sc := range scopes {
			res.Scopes = append(res.Scopes, sc)
		}
		slices.Sort(res.Scopes)
		return nil
	})
	if err != nil {
		return ErasureResult{}, err
	}
	s.checkpointAfterErasure(ctx, id)
	return res, nil
}

// checkpointAfterErasure copies the WAL into the database file and truncates
// it, so the old values of an erasure do not stay in the WAL file (ADR 0004
// section 2.2; the connection zeroes deleted content, see db.Open). The
// erasure is committed already, so a failure is only logged, by the member's
// id: it is retried after the next erasure or sync that applies changes, and
// on the next start (db.Open). A reader that blocks a full checkpoint (a
// running backup) only delays it.
func (s *Store) checkpointAfterErasure(ctx context.Context, id string) {
	if err := db.CheckpointWALAfterCommit(ctx, s.db); err != nil {
		log.Printf("store: erasure of member %s: %v; retried after the next erasure, the next sync that applies changes, or on the next start", id, err)
	}
}

// erasureRowsOf tombstones the rows of the member in the erasure tables that
// are still live (for example rows another device created after the member
// was deleted) and returns every row of the member in these tables that is
// not purged yet, with its tombstone.
func erasureRowsOf(w *writer, id string) ([]erasureRow, error) {
	tombstone := row{"deleted_at": db.Now()}
	seen := map[string]bool{}
	var out []erasureRow
	for _, e := range erasureTables {
		t := syncedTable(e.table)
		for _, col := range e.cols {
			if e.table != "members" {
				if _, err := w.update(e.table, col+` = ? AND deleted_at IS NULL`, []any{id}, tombstone); err != nil {
					return nil, err
				}
			}
			rows, err := w.QueryContext(w.ctx,
				`SELECT `+strings.Join(t.PK, ", ")+`, deleted_at FROM `+e.table+` WHERE `+col+` = ?`, id)
			if err != nil {
				return nil, err
			}
			var found []erasureRow
			for rows.Next() {
				vals := make([]any, len(t.PK))
				ptrs := make([]any, len(t.PK)+1)
				for i := range vals {
					ptrs[i] = &vals[i]
				}
				var deletedAt sql.NullString
				ptrs[len(t.PK)] = &deletedAt
				if err := rows.Scan(ptrs...); err != nil {
					rows.Close()
					return nil, err
				}
				r := erasureRow{t: t, pk: row{}, deletedAt: deletedAt.String}
				for i, c := range t.PK {
					r.pk[c] = op.Normalize(vals[i])
				}
				found = append(found, r)
			}
			rows.Close()
			if err := rows.Err(); err != nil {
				return nil, err
			}
			for _, r := range found {
				pkText := op.EncodePK(r.pk)
				if seen[e.table+" "+pkText] {
					continue
				}
				seen[e.table+" "+pkText] = true
				marks, err := PurgeMarks(w.ctx, w.Tx, e.table, pkText)
				if err != nil {
					return nil, err
				}
				if marks["*"] {
					continue
				}
				if r.deletedAt == "" {
					return nil, fmt.Errorf("store: erase %s %s: row has no tombstone", e.table, pkText)
				}
				out = append(out, r)
			}
		}
	}
	return out, nil
}

// recordPurge writes the ["*"] purge op of one row: purge applies it to the
// row and the local copies, and the op goes to the outbox like every local
// write (docs/sync-protocol.md §15.3), together with the access list it was
// confirmed under: it is not sent once this device was no admin since (§8.3).
func (w *writer) recordPurge(r erasureRow, device string, purge RowPurger) error {
	ts := w.clock.Now()
	w.ticked = true
	w.touched[r.t.Name] = true
	w.scopes[r.t.Scope] = true
	epoch, err := w.clockEpoch(r.t.Scope)
	if err != nil {
		return err
	}
	o := op.Op{T: r.t.Name, PK: r.pk, HLC: ts.String(), Set: row{"deleted_at": r.deletedAt}, Purge: []string{"*"}}
	if err := purge(w.ctx, w.Tx, o, epoch, device); err != nil {
		return fmt.Errorf("store: erase %s %s: %w", r.t.Name, op.EncodePK(r.pk), err)
	}
	data, err := json.Marshal(o)
	if err != nil {
		return err
	}
	_, err = w.ExecContext(w.ctx,
		`INSERT INTO sync_outbox (scope, hlc, op, clock_epoch, purge_acl, purge_left) VALUES (?, ?, ?, ?, (SELECT acl_hash FROM sync_club WHERE id = 1), `+db.LeftVersions+`)`,
		string(r.t.Scope), ts.String(), string(data), epoch)
	return err
}
