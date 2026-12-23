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
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/pressly/goose/v3"
	_ "modernc.org/sqlite" // pure-Go driver, registers "sqlite"
)

//go:embed migrations/*.sql
var embedMigrations embed.FS

// migrationSource returns the migrations Open applies; tests replace it.
var migrationSource = func() (fs.FS, error) { return fs.Sub(embedMigrations, "migrations") }

// now is the clock for backup file names; tests replace it.
var now = time.Now

// migrateMu serialises the pre-migration backup, the migrations and the
// rotation of old backups across concurrent Opens in this process (see
// migrate).
var migrateMu sync.Mutex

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
// migrations. It first deals with temporary copies of automatic backups that
// a crash left next to the database (removeLeftoverTempBackups). Before
// pending migrations change an existing database, a checked
// backup is written next to it (see backupBeforeMigration); if that fails,
// nothing is migrated. A database still using the pre-UUID schema is backed up next to
// the original file and its data imported into the new schema. A database at a
// schema version newer than this build knows is refused with ErrSchemaTooNew.
// After the migrations succeeded, old pre-migration backups are rotated
// (rotatePreMigrationBackups).
//
// If path is a symbolic link, all of this happens at its target (Locate), and
// changes in a journal next to the link are taken over first
// (TakeOverLinkJournal). A link that cannot be followed is an ErrLink.
func Open(ctx context.Context, path string) (*sql.DB, error) {
	return open(ctx, path, nil)
}

// RestoredBackup is the copy OpenRestored wrote of a restored database before
// migrating it, if any.
type RestoredBackup struct {
	path    string    // empty if none was written
	version int64     // schema version it holds; 0 for the pre-UUID schema
	at      time.Time // when it was written
}

// Path returns where the copy is, or "" if none was written.
func (b RestoredBackup) Path() string { return b.path }

// OpenRestored opens the database at path like Open, but writes the copy that
// Open makes before migrating to backup instead of under an automatic name,
// and rotates no old pre-migration backups. The copy is written and checked
// the same way, and nothing is migrated without it.
//
// A restore uses it: it migrates the restored database before that one takes
// the place of the current one. Until then the copy must not carry a backup
// name of the current database, or the next update would take it for the
// newest backup of its schema version and delete the current database's own
// one. Once the switch is final, Adopt gives it its automatic name. The copy
// is also returned when opening fails after it was written.
func OpenRestored(ctx context.Context, path, backup string) (*sql.DB, RestoredBackup, error) {
	target := &restoredTarget{dest: backup}
	db, err := open(ctx, path, target)
	return db, target.written, err
}

// restoredTarget says where open puts the copy of a restored database and
// records the copy it wrote.
type restoredTarget struct {
	dest    string
	written RestoredBackup
}

// Adopt makes the copy an automatic backup of the database at dbPath, which
// the restored database has become: it gets the name Open would have given it,
// without replacing a file, and old pre-migration backups are rotated as
// after an update, keeping this one. If that is not possible, the copy stays
// where it is and nothing is rotated; this is logged with file names only. It
// does nothing if no copy was written.
func (b RestoredBackup) Adopt(dbPath string) {
	if b.path == "" {
		return
	}
	dbPath = CleanPath(dbPath)
	migrateMu.Lock()
	defer migrateMu.Unlock()
	tries := maxBackupNameTries
	if b.version == 0 {
		tries = 1 // the name of a legacy copy has no counter
	}
	err := error(fs.ErrExist)
	for n := 0; n < tries && errors.Is(err, fs.ErrExist); n++ {
		dest := preMigrationBackupPathAt(dbPath, b.version, n, b.at)
		if b.version == 0 {
			dest = legacyBackupPathAt(dbPath, b.at)
		}
		if err = moveNoReplace(b.path, dest); err != nil {
			continue
		}
		if err := syncBackupDir(filepath.Dir(dest)); err != nil {
			log.Printf("db: flush of the backup directory failed after naming %s: %v", filepath.Base(dest), withoutPath(err))
		}
		log.Printf("db: backup of the restored database kept as %s", filepath.Base(dest))
		if b.version != 0 {
			rotatePreMigrationBackups(dbPath, dest)
		}
		return
	}
	log.Printf("db: backup %s of the restored database could not get an automatic name, old backups are not rotated: %v",
		filepath.Base(b.path), withoutPath(err))
}

// open is Open. With restored set it is OpenRestored: the copy made before
// migrating goes to restored.dest, and nothing is rotated.
func open(ctx context.Context, path string, restored *restoredTarget) (*sql.DB, error) {
	path = CleanPath(path)
	if path == "" || path == "." {
		return nil, errors.New("database path is empty")
	}
	loc, err := Locate(path)
	if err != nil {
		return nil, err
	}
	// Before anything reads the database, since its last changes may be there.
	if err := TakeOverLinkJournal(ctx, loc); err != nil {
		return nil, err
	}
	path = loc.Path
	// Temporary copies a crash left behind hold all data in clear text. They
	// go first, before anything can fail or a new backup is written, unless
	// one may be the only backup from before a migration.
	removeLeftoverTempBackups(ctx, path)
	if len(loc.Links) > 0 {
		removeLeftoverTempBackupsNamed(ctx, loc.Links[0], path)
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
	// Deleted and overwritten content is zeroed instead of left in free
	// pages and cells, so values an erasure removed do not stay in the file
	// (ADR 0004 section 2.2). The cost is some extra writing on deletes,
	// which the small databases of a club do not notice.
	q.Add("_pragma", "secure_delete(1)")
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
	// The authoritative second gate: never migrate a database from a newer
	// app version. It covers a file checkNotTooNew could not read at all,
	// and the race where another process (a newer app version, a sync tool
	// restoring a file) replaced or wrote the database between the checks
	// in checkNotTooNew and this open.
	if err := checkSchemaVersion(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("open sqlite %s: %w", path, err)
	}
	if err := migrate(ctx, db, loc, restored); err != nil {
		db.Close()
		return nil, err
	}
	// A WAL file left by a crash, or by a checkpoint after a purge that a
	// reader blocked, may still hold erased values (ADR 0004 section 2.2).
	// Truncate it on every start; a failure does not keep the app from
	// starting and is retried after the next purge or on the next start.
	if err := CheckpointWAL(ctx, db); err != nil {
		log.Printf("open sqlite: %v; retried after the next erasure or on the next start", err)
	}
	return db, nil
}

// checkNotTooNew returns ErrSchemaTooNew if the database at path was migrated
// by a newer app version. It reads the file over a read-only connection
// (SQLITE_OPEN_READONLY) without the journal_mode pragma, so the file is not
// converted to WAL, and an existing -wal is neither checkpointed nor deleted
// when the connection closes.
//
// If the file cannot be read that way (the typical case is a hot rollback
// journal left by a crash, which SQLite must roll back before anyone may read
// the file: SQLITE_READONLY_ROLLBACK), the version is read once more over a
// read-write connection that sets no pragma that writes: only SQLite's normal
// crash recovery runs, the journal mode is left as it is. Any other problem
// (no file yet, not readable at all) is left to the regular open, which
// reports it as before and checks the version once more.
func checkNotTooNew(ctx context.Context, path string) error {
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	// Without a -wal or -journal the main file holds every committed change,
	// and immutable=1 reads it without creating any side file (mode=ro would
	// create a -wal and -shm for a WAL database and leave them behind).
	// Otherwise SQLite has to read the -wal through a -shm, which it creates
	// if missing; that is only an index rebuilt from the -wal. This decision
	// can race with another process writing the file between exists() and
	// the open; the check in Open after its PingContext is the authoritative
	// second gate for that case.
	immutable := !exists(path+"-wal") && !exists(path+"-journal")
	err := readSchemaVersionReadOnly(ctx, path, immutable)
	if err == nil || errors.Is(err, ErrSchemaTooNew) {
		return err
	}
	log.Printf("db: read-only version check of %s failed, retrying with recovery: %v", filepath.Base(path), withoutPath(err))
	err = readSchemaVersionRecovering(ctx, path)
	if err == nil || errors.Is(err, ErrSchemaTooNew) {
		return err
	}
	log.Printf("db: version check of %s failed, checking after open: %v", filepath.Base(path), withoutPath(err))
	return nil
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func readSchemaVersionReadOnly(ctx context.Context, path string, immutable bool) error {
	return readSchemaVersionURI(ctx, readOnlyDSN(path, immutable))
}

// readOnlyDSN opens the database at path read-only (SQLITE_OPEN_READONLY),
// with immutable=1 if immutable, without any pragma that changes the file.
func readOnlyDSN(path string, immutable bool) string {
	q := url.Values{}
	q.Set("mode", "ro")
	if immutable {
		q.Set("immutable", "1")
	}
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "trusted_schema(0)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()))
	return fileURI(path) + "?" + q.Encode()
}

// readSchemaVersionRecovering reads the schema version over a read-write
// connection (mode=rw: never creates the file) without journal_mode,
// synchronous or any other pragma that changes the file. Opening it lets
// SQLite roll back a hot journal into the main file and delete it, which is
// its normal crash recovery and leaves the last committed state; queries
// stay read-only through query_only. A WAL database stays in WAL mode; as
// on every close of its last connection, SQLite may checkpoint its -wal
// into the main file, which keeps all committed data.
func readSchemaVersionRecovering(ctx context.Context, path string) error {
	q := url.Values{}
	q.Set("mode", "rw")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "trusted_schema(0)")
	q.Add("_pragma", fmt.Sprintf("busy_timeout(%d)", busyTimeout.Milliseconds()))
	return readSchemaVersionURI(ctx, fileURI(path)+"?"+q.Encode())
}

func readSchemaVersionURI(ctx context.Context, dsn string) error {
	conn, err := sql.Open("sqlite", dsn)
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

// fileURI turns a file-system path into an SQLite "file:" URI, which is
// needed for the mode parameter.
func fileURI(path string) string {
	return slashPathURI(filepath.ToSlash(path), runtime.GOOS == "windows")
}

// slashPathURI builds the URI for a path with forward slashes. Characters
// SQLite would read as part of the URI syntax are percent-encoded. A path
// starting with "/" (Unix, or a Windows UNC path after ToSlash) gets an empty
// authority so that it is not taken for a host. On Windows the
// extended-length prefix ("//?/" after ToSlash, "//?/UNC/" for a share) is
// dropped: SQLite hands the decoded path to its own Windows path handling,
// which builds the long-path form itself where it needs one, and keeping
// the prefix would percent-encode its '?'.
func slashPathURI(p string, windows bool) string {
	if windows {
		if rest, ok := strings.CutPrefix(p, "//?/UNC/"); ok {
			p = "//" + rest
		} else if rest, ok := strings.CutPrefix(p, "//?/"); ok {
			p = rest
		}
	}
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

// migrate applies the pending migrations to db after writing the copy made
// before them. Old pre-migration backups are rotated unless restored is set
// (see OpenRestored).
func migrate(ctx context.Context, db *sql.DB, loc Location, restored *restoredTarget) error {
	path := loc.Path
	legacy, err := hasLegacySchema(ctx, db)
	if err != nil {
		return err
	}
	if legacy {
		if restored != nil {
			err = backupRestored(ctx, db, restored, 0)
		} else {
			err = backupLegacy(ctx, db, path)
		}
		if err != nil {
			return err
		}
	}

	migrations, err := migrationSource()
	if err != nil {
		return err
	}
	provider, err := goose.NewProvider(goose.DialectSQLite3, db, migrations)
	if err != nil {
		return fmt.Errorf("init migrations: %w", err)
	}
	// Backup, migrations and rotation of one Open run under migrateMu, so
	// that the rotation of one Open never deletes the backup another Open has
	// just written and is about to migrate from.
	migrateMu.Lock()
	defer migrateMu.Unlock()
	// A legacy database was backed up above; it has no schema version yet.
	var backup string
	if !legacy {
		if restored != nil {
			err = backupRestoredBeforeMigration(ctx, db, provider, restored)
		} else {
			backup, err = backupBeforeMigration(ctx, db, provider, path)
		}
		if err != nil {
			return err
		}
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return fmt.Errorf("apply migrations: %w", err)
	}
	for _, r := range results {
		log.Printf("db: applied migration %s (%s)", r.Source.Path, r.Duration)
	}
	// Only after every migration succeeded: a failed update deletes nothing.
	if backup != "" {
		rotatePreMigrationBackups(path, backup)
		if len(loc.Links) > 0 {
			rotateBesideLink(loc.Links[0], path, backup)
		}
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
// before it is migrated, the same way as a pre-migration backup (writeBackup):
// owner-only, under a temporary name, checked with verifyLegacyBackup (SQLite
// header and PRAGMA integrity_check; a legacy database has no schema
// version), flushed, and given its name without replacing a file. If that
// name is taken, the error wraps fs.ErrExist. On any failure nothing is left
// behind and no migration may run.
func backupLegacy(ctx context.Context, db *sql.DB, path string) error {
	backup := legacyBackupPath(path)
	check := func(tmp string) error { return verifyLegacyBackup(ctx, tmp) }
	if err := writeBackup(ctx, db, backup, check); err != nil {
		return fmt.Errorf("backup legacy database to %s failed, no migration was attempted: %w", backup, err)
	}
	log.Printf("db: legacy schema detected, backup written to %s", filepath.Base(backup))
	return nil
}

// withoutPath drops the paths an *os.PathError or *os.LinkError (os.Link,
// os.Rename) carries, so that a log line does not name the user's
// directories, which usually hold their name.
func withoutPath(err error) error {
	var pathErr *os.PathError
	if errors.As(err, &pathErr) {
		return pathErr.Err
	}
	var linkErr *os.LinkError
	if errors.As(err, &linkErr) {
		return linkErr.Err
	}
	return err
}

// LegacyBackupInfix and LegacyBackupStampLayout make up the name of the copy
// backupLegacy writes: "<name>.pre-uuid-<UTC time><ext>", for example
// "club.pre-uuid-20261215-101500.db". The app deletes such a copy after 30
// days (handlers.RemoveExpiredCopies).
const (
	LegacyBackupInfix       = ".pre-uuid-"
	LegacyBackupStampLayout = "20060102-150405"
)

func legacyBackupPath(path string) string { return legacyBackupPathAt(path, now()) }

func legacyBackupPathAt(path string, at time.Time) string {
	ext := filepath.Ext(path)
	return strings.TrimSuffix(path, ext) + LegacyBackupInfix + at.UTC().Format(LegacyBackupStampLayout) + ext
}
