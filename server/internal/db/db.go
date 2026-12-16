// Package db opens the local SQLite database and keeps its schema up to date
// with the embedded goose migrations in migrations/.
package db

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // pure-Go driver, registers "sqlite"
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

// now is the clock for backup file names; tests replace it.
var now = time.Now

// busyTimeout is how long a connection waits for a lock before failing with
// SQLITE_BUSY.
const busyTimeout = 5 * time.Second

// CleanPath turns a configured database path (which may carry a "file:" or
// "file://" prefix) into a plain file-system path.
func CleanPath(p string) string {
	p = strings.TrimPrefix(p, "file:")
	p = strings.TrimPrefix(p, "//")
	return filepath.Clean(p)
}

// Open opens (creating if necessary) the SQLite database at path with WAL
// journaling, enforced foreign keys and a busy timeout, and applies all pending
// migrations. A database still using the pre-UUID schema is backed up next to
// the original file and its data imported into the new schema. A database at a
// schema version newer than this build knows is refused with ErrSchemaTooNew.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	path = CleanPath(path)
	if path == "" || path == "." {
		return nil, errors.New("database path is empty")
	}
	// A database a newer app version has migrated is never migrated or
	// written by this one. The check runs before the connection below, whose
	// pragmas (journal_mode) would already change the file.
	if err := checkNotTooNew(ctx, path); err != nil {
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}

	q := url.Values{}
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()))
	q.Add("_pragma", "synchronous(NORMAL)")
	// No migration or query relies on functions with side effects in the
	// schema; a restored backup must not be able to call them from a trigger
	// or view.
	q.Add("_pragma", "trusted_schema(0)")
	// Take the write lock at BEGIN so concurrent writers wait on busy_timeout
	// instead of failing when upgrading a read transaction.
	q.Set("_txlock", "immediate")

	// A plain path (no "file:" URI) keeps Windows paths and characters such as
	// '#' working; the driver strips the query part before opening.
	db, err := sql.Open("sqlite", path+"?"+q.Encode())
	if err != nil {
		return nil, fmt.Errorf("open sqlite: %w", err)
	}
	// A single connection serialises access within this process; WAL still lets
	// external readers (backups, tooling) proceed.
	db.SetMaxOpenConns(1)

	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	// Last line of defence if the read-only check could not read the file:
	// never migrate a database from a newer app version.
	if err := checkSchemaVersion(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := migrate(ctx, db, path); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// checkNotTooNew returns ErrSchemaTooNew if the database at path was migrated
// by a newer app version. It reads the file over a read-only connection
// (SQLITE_OPEN_READONLY) without the journal_mode pragma, so the file is not
// converted to WAL, and an existing -wal is neither checkpointed nor deleted
// when the connection closes. Any other problem (no file yet, not readable
// this way) is left to the regular open, which reports it as before and
// checks the version once more.
func checkNotTooNew(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	// Without a -wal or -journal the main file holds every committed change,
	// and immutable=1 reads it without creating any side file (mode=ro would
	// create a -wal and -shm for a WAL database and leave them behind).
	// Otherwise SQLite has to read the -wal through a -shm, which it creates
	// if missing; that is only an index rebuilt from the -wal.
	immutable := !exists(path+"-wal") && !exists(path+"-journal")
	err := readSchemaVersionReadOnly(ctx, path, immutable)
	if errors.Is(err, ErrSchemaTooNew) {
		return err
	}
	if err != nil {
		log.Printf("db: read-only version check of %s failed, checking after open: %v", path, err)
	}
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readSchemaVersionReadOnly(ctx context.Context, path string, immutable bool) error {
	q := url.Values{}
	q.Set("mode", "ro")
	if immutable {
		q.Set("immutable", "1")
	}
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "trusted_schema(0)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()))
	conn, err := sql.Open("sqlite", readOnlyURI(path)+"?"+q.Encode())
	if err != nil {
		return err
	}
	conn.SetMaxOpenConns(1)
	err = checkSchemaVersion(ctx, conn)
	if cerr := conn.Close(); cerr != nil && err == nil {
		err = cerr
	}
	return err
}

// readOnlyURI turns a file-system path into an SQLite "file:" URI, which is
// needed for mode=ro. Characters SQLite would read as part of the URI syntax
// are percent-encoded. A path starting with "/" (Unix, or a Windows UNC path
// after ToSlash) gets an empty authority so that it is not taken for a host.
func readOnlyURI(path string) string {
	p := filepath.ToSlash(path)
	var b strings.Builder
	for i := 0; i < len(p); i++ {
		switch c := p[i]; c {
		case '%', '?', '#':
			fmt.Fprintf(&b, "%%%02X", c)
		default:
			b.WriteByte(c)
		}
	}
	if strings.HasPrefix(p, "/") {
		return "file://" + b.String()
	}
	return "file:" + b.String()
}

func migrate(ctx context.Context, db *sql.DB, path string) error {
	legacy, err := hasLegacySchema(ctx, db)
	if err != nil {
		return err
	}
	if legacy {
		if err := backupLegacy(ctx, db, path); err != nil {
			return err
		}
	}

	migrations, err := fs.Sub(embedMigrations, "migrations")
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		return fmt.Errorf("init migrations: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	for _, r := range results {
		log.Printf("db: applied migration %s (%s)", r.Source.Path, r.Duration)
	}

	if legacy {
		if err := importLegacy(ctx, db); err != nil {
			return fmt.Errorf("import legacy data: %w", err)
		}
		log.Printf("db: legacy data imported")
	}
	return nil
}

// backupLegacy writes a copy of the pre-UUID database at path next to it
// before it is migrated. The copy holds all member and bank data, so it is
// created first, only readable by the owner: VACUUM INTO accepts an existing
// empty file and would otherwise create it with the default mode. O_EXCL keeps
// an existing file from being overwritten. On failure the copy is removed.
func backupLegacy(ctx context.Context, db *sql.DB, path string) error {
	backup := legacyBackupPath(path)
	f, err := os.OpenFile(backup, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("backup legacy database to %s: %w", backup, err)
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(backup)
		return fmt.Errorf("backup legacy database to %s: %w", backup, err)
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, backup); err != nil {
		for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
			_ = os.Remove(backup + suffix)
		}
		return fmt.Errorf("backup legacy database to %s: %w", backup, err)
	}
	log.Printf("db: legacy schema detected, backup written to %s", backup)
	return nil
}

func legacyBackupPath(path string) string {
	ext := filepath.Ext(path)
	return fmt.Sprintf("%s.pre-uuid-%s%s", strings.TrimSuffix(path, ext), now().UTC().Format("20060102-150405"), ext)
}
