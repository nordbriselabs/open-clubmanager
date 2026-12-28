// Package store is the repository layer on top of the local SQLite database.
// It owns all SQL; handlers translate between its types and the API types.
//
// Rows of synced tables are never deleted: Delete methods set deleted_at
// (a tombstone the sync layer replicates) and every read filters on
// deleted_at IS NULL. Writes to synced tables go through a writer (see
// syncwrite.go), which bumps updated_at and records field clocks and outbox
// ops in the same transaction.
package store

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

var (
	// ErrNotFound is returned when the requested (live) row does not exist.
	ErrNotFound = errors.New("not found")
	// ErrConflict is returned when a write violates a uniqueness rule.
	ErrConflict = errors.New("conflict")
	// ErrInvalidReference is returned when a write references a row that does
	// not exist.
	ErrInvalidReference = errors.New("invalid reference")
	// ErrReadOnlyScope is returned when a write would change data of a scope
	// this device may not write.
	ErrReadOnlyScope = errors.New("read-only scope")
)

// Store provides typed access to the database.
type Store struct {
	db *sql.DB
	// clock is the device's HLC; its value is persisted in sync_device.
	clock *hlc.Clock
}

// New wraps an open database (see db.Open).
func New(conn *sql.DB) *Store {
	return &Store{db: conn, clock: hlc.New(hlc.Timestamp{})}
}

// inTx runs fn in a transaction, committing when it returns nil.
func (s *Store) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// mapErr translates SQLite constraint violations into the package errors.
func mapErr(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	var se *sqlite.Error
	if errors.As(err, &se) {
		switch se.Code() {
		case sqlite3.SQLITE_CONSTRAINT_UNIQUE, sqlite3.SQLITE_CONSTRAINT_PRIMARYKEY:
			return ErrConflict
		case sqlite3.SQLITE_CONSTRAINT_FOREIGNKEY:
			return ErrInvalidReference
		}
	}
	return err
}

// requireAffected returns ErrNotFound when res touched no rows.
func requireAffected(res sql.Result, err error) error {
	if err != nil {
		return mapErr(err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return ErrNotFound
	}
	return nil
}

func timeArg(t *time.Time) any {
	if t == nil {
		return nil
	}
	return db.FormatTime(*t)
}

func strArg(s *string) any {
	if s == nil {
		return nil
	}
	return *s
}

func centsArg(v *float64) any {
	if v == nil {
		return nil
	}
	return db.ToCents(*v)
}

// readTime parses a stored time. Another device can send any text for a date:
// one outside the years 0 to 9999, which no JSON date can hold, counts as
// unreadable, so that one row does not make a whole answer of the API fail.
func readTime(s string) (time.Time, bool) {
	t, ok := db.ParseTime(s)
	if !ok || !readableYear(t) {
		return time.Time{}, false
	}
	return t, true
}

// readableYear reports whether t, in UTC, is in a year readTime accepts.
func readableYear(t time.Time) bool {
	return t.Year() >= 0 && t.Year() <= 9999
}

func parseTime(s string) time.Time {
	t, _ := readTime(s)
	return t
}

func nullTime(ns sql.NullString) *time.Time {
	if !ns.Valid || ns.String == "" {
		return nil
	}
	t, ok := readTime(ns.String)
	if !ok {
		return nil
	}
	return &t
}

// unreadableDate reports whether an optional date is stored, but nullTime
// cannot read it.
func unreadableDate(ns sql.NullString) bool {
	return ns.Valid && nullTime(ns) == nil
}

func nullStr(ns sql.NullString) *string {
	if !ns.Valid {
		return nil
	}
	s := ns.String
	return &s
}

func nullAmount(n sql.NullInt64) *float64 {
	if !n.Valid {
		return nil
	}
	v := db.FromCents(n.Int64)
	return &v
}

// listBlock is how many ids of a list of any length go into one query (as
// slices.Chunk). SQLite accepts at most 32,766 parameters per query; a query
// may use the ids of a block twice and has some parameters of its own.
const listBlock = 5000

// placeholders returns "?, ?, ..." for n arguments. A list that grows with
// the data of the club is split into blocks of listBlock first.
func placeholders(n int) string {
	if n == 0 {
		return ""
	}
	return strings.Repeat("?, ", n-1) + "?"
}

func stringArgs(ids []string) []any {
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	return args
}

// setLinks makes the live links in a member_* link table from fixedCol=fixedID
// exactly the given otherIDs: missing links are tombstoned, new ones inserted
// and previously tombstoned ones revived.
func setLinks(w *writer, table, fixedCol, fixedID, otherCol string, otherIDs []string, now string) error {
	where := fixedCol + ` = ? AND deleted_at IS NULL`
	args := []any{fixedID}
	if len(otherIDs) > 0 {
		where += ` AND ` + otherCol + ` NOT IN (` + placeholders(len(otherIDs)) + `)`
		args = append(args, stringArgs(otherIDs)...)
	}
	if _, err := w.update(table, where, args, row{"deleted_at": now}); err != nil {
		return err
	}
	for _, id := range otherIDs {
		if err := w.upsert(table, row{fixedCol: fixedID, otherCol: id}, row{"deleted_at": nil}); err != nil {
			return err
		}
	}
	return nil
}
