package db

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"
	"strings"
)

// Reasons a file cannot be restored as the club database.
var (
	ErrNotSQLite    = errors.New("file is not an SQLite database")
	ErrCorrupt      = errors.New("database is damaged")
	ErrSchemaTooNew = errors.New("database was written by a newer app version")
	// ErrUnexpectedSchema: the database has triggers or views, which no
	// version of this app creates.
	ErrUnexpectedSchema = errors.New("database contains triggers or views this app does not create")
)

// sqliteHeader starts every SQLite 3 database file.
var sqliteHeader = []byte("SQLite format 3\x00")

// LatestVersion returns the highest schema version this build knows, taken
// from the embedded migration file names ("00018_name.sql").
func LatestVersion() (int64, error) {
	entries, err := embedMigrations.ReadDir("migrations")
	if err != nil {
		return 0, err
	}
	var latest int64
	for _, e := range entries {
		prefix, _, ok := strings.Cut(e.Name(), "_")
		if !ok || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		v, err := strconv.ParseInt(prefix, 10, 64)
		if err != nil {
			return 0, fmt.Errorf("migration %s: %w", e.Name(), err)
		}
		latest = max(latest, v)
	}
	return latest, nil
}

// CheckRestorable checks that the file at path is an intact SQLite database
// whose schema is not newer than this build knows. It does not change the
// database and removes the side files SQLite may create while reading it.
func CheckRestorable(ctx context.Context, path string) error {
	if err := checkHeader(path); err != nil {
		return err
	}
	defer removeSideFiles(path)

	conn, err := openForCheck(path)
	if err != nil {
		return fmt.Errorf("open backup: %w", err)
	}
	defer conn.Close()

	if err := checkIntegrity(ctx, conn); err != nil {
		return err
	}
	if err := checkNoTriggersOrViews(ctx, conn); err != nil {
		return err
	}
	return checkSchemaVersion(ctx, conn)
}

// openForCheck opens an untrusted database file read-only. trusted_schema(0)
// keeps triggers and views in the file from calling functions with side
// effects, and cell_size_check(1) makes SQLite verify b-tree cells as it reads
// them instead of trusting their sizes.
func openForCheck(path string) (*sql.DB, error) {
	q := url.Values{}
	q.Add("_pragma", "trusted_schema(0)")
	q.Add("_pragma", "cell_size_check(1)")
	q.Add("_pragma", "query_only(1)")
	conn, err := OpenExisting(path, q)
	if err != nil {
		return nil, err
	}
	conn.SetMaxOpenConns(1)
	return conn, nil
}

// checkNoTriggersOrViews rejects databases with triggers or views. None of the
// embedded migrations creates one, so a backup written by this app never has
// them; one that does was changed by hand and could run its own SQL on every
// write once it is the club database.
func checkNoTriggersOrViews(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx,
		`SELECT type, name FROM sqlite_master WHERE type IN ('trigger', 'view') ORDER BY type, name`)
	if err != nil {
		return fmt.Errorf("%w: read schema: %v", ErrCorrupt, err)
	}
	defer rows.Close()
	var found []string
	for rows.Next() {
		var typ, name string
		if err := rows.Scan(&typ, &name); err != nil {
			return fmt.Errorf("%w: read schema: %v", ErrCorrupt, err)
		}
		found = append(found, typ+" "+name)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: read schema: %v", ErrCorrupt, err)
	}
	if len(found) > 0 {
		return fmt.Errorf("%w: %s", ErrUnexpectedSchema, strings.Join(found, ", "))
	}
	return nil
}

// checkHeader returns ErrNotSQLite if the file at path does not start like an
// SQLite database. It must not be used for a file that can be the open database:
// that one must never be opened and closed directly, because on Unix this drops
// the locks SQLite holds on it (KeepOpenDatabase). holdsDatabase looks through
// SQLite instead.
func checkHeader(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	head := make([]byte, len(sqliteHeader))
	if _, err := io.ReadFull(f, head); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrNotSQLite
		}
		return err
	}
	if !bytes.Equal(head, sqliteHeader) {
		return ErrNotSQLite
	}
	return nil
}

// IsOtherContent reports whether the file at path was read and is no SQLite
// database. As with checkHeader, it must not be the open one.
func IsOtherContent(path string) bool { return errors.Is(checkHeader(path), ErrNotSQLite) }

func checkIntegrity(ctx context.Context, conn *sql.DB) error {
	rows, err := conn.QueryContext(ctx, `PRAGMA integrity_check`)
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return fmt.Errorf("%w: %v", ErrCorrupt, err)
		}
		if line != "ok" {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if len(problems) > 0 {
		return fmt.Errorf("%w: %s", ErrCorrupt, strings.Join(problems, "; "))
	}
	return nil
}

func checkSchemaVersion(ctx context.Context, conn *sql.DB) error {
	versioned, err := tableExists(ctx, conn, "goose_db_version")
	if err != nil {
		return fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if !versioned {
		// Databases from before the goose migrations; Open imports them.
		return nil
	}
	var version int64
	if err := conn.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&version); err != nil {
		return fmt.Errorf("%w: read schema version: %v", ErrCorrupt, err)
	}
	latest, err := LatestVersion()
	if err != nil {
		return err
	}
	if version > latest {
		return fmt.Errorf("%w: schema version %d, this version knows up to %d", ErrSchemaTooNew, version, latest)
	}
	return nil
}

// removeSideFiles removes the journal files SQLite keeps next to path.
func removeSideFiles(path string) {
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
}
