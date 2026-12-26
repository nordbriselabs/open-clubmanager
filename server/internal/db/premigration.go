package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/pressly/goose/v3"
)

// Before pending migrations change an existing database, Open writes a copy of
// it next to the database file, checks the copy and only then migrates. If an
// update goes wrong, the club can go back to that copy. Finished copies are
// deleted only after a later update succeeded, and only beyond the newest copy
// of the last few schema versions (see rotation.go). Temporary copies a crash
// left behind are deleted only while the database was not migrated since (see
// tempcleanup.go).

// preMigrationInfix marks the file names of automatic pre-migration backups:
// "<name>.pre-migration-v<schema>-<UTC time, milliseconds>[-<n>]<ext>", for
// example "club.pre-migration-v00017-20261215-101500.123.db". The counter n
// is added only if that name is already taken.
const preMigrationInfix = ".pre-migration-v"

// PreMigrationInfix is preMigrationInfix for callers that only tell from the name
// of a backup which database it is from.
const PreMigrationInfix = preMigrationInfix

// maxBackupNameTries bounds the counter added to a taken backup name.
const maxBackupNameTries = 100

// tempBackupSuffix is appended to a backup's name while it is written and
// checked, so an aborted copy is never found under a backup name.
const tempBackupSuffix = ".tmp"

// TempBackupSuffix is tempBackupSuffix for callers that name a copy
// themselves (OpenRestored) and have to clean up after a crash.
const TempBackupSuffix = tempBackupSuffix

// Tests replace these to reach the error paths.
var (
	// verifyBackup checks a freshly written pre-migration backup.
	verifyBackup = verifyBackupFile
	// verifyLegacyBackup checks a freshly written copy of a legacy database.
	verifyLegacyBackup = verifyLegacyBackupFile
	// linkFile gives a checked copy its backup name (see moveNoReplace).
	linkFile = os.Link
	// syncBackupFile flushes the checked copy to disk.
	syncBackupFile = syncFile
	// syncBackupDir flushes the directory after a backup got its name.
	syncBackupDir = syncDir
)

// backupBeforeMigration writes a checked backup of the database at path if
// provider has migrations to apply and returns its path. A new database
// (schema version 0) holds nothing to save and gets no backup; the path is
// then empty. Any error means no migration may run.
func backupBeforeMigration(ctx context.Context, db *sql.DB, provider *goose.Provider, path string) (string, error) {
	version, err := versionToBackUp(ctx, db, provider)
	if err != nil || version == 0 {
		return "", err
	}

	check := func(tmp string) error { return verifyBackup(ctx, tmp, version) }
	for n := range maxBackupNameTries {
		backup := preMigrationBackupPath(path, version, n)
		err := writeBackup(ctx, db, backup, check)
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("backup before migration to %s failed, no migration was attempted: %w", backup, err)
		}
		log.Printf("db: schema version %d has pending migrations, backup written to %s", version, filepath.Base(backup))
		return backup, nil
	}
	return "", fmt.Errorf("backup before migration failed, no migration was attempted: %d names for schema version %d are taken: %w",
		maxBackupNameTries, version, fs.ErrExist)
}

// versionToBackUp returns the schema version of the database behind db if
// provider has migrations to apply to it, or 0 if there is nothing to save: no
// migration is pending, or the database is new.
func versionToBackUp(ctx context.Context, db *sql.DB, provider *goose.Provider) (int64, error) {
	pending, err := provider.HasPending(ctx)
	if err != nil {
		return 0, fmt.Errorf("check pending migrations, no migration was attempted: %w", err)
	}
	if !pending {
		return 0, nil
	}
	// Read the same way as verifyBackupFile reads the copy's version.
	version, err := appliedVersion(ctx, db)
	if err != nil {
		return 0, fmt.Errorf("read schema version, no migration was attempted: %w", err)
	}
	return version, nil
}

// backupRestoredBeforeMigration is backupBeforeMigration for a restored
// database (OpenRestored): the backup goes to target.dest.
func backupRestoredBeforeMigration(ctx context.Context, db *sql.DB, provider *goose.Provider, target *restoredTarget) error {
	version, err := versionToBackUp(ctx, db, provider)
	if err != nil || version == 0 {
		return err
	}
	return backupRestored(ctx, db, target, version)
}

// backupRestored writes the checked copy of a restored database at schema
// version (0: the pre-UUID schema) to target.dest and records it in target.
func backupRestored(ctx context.Context, db *sql.DB, target *restoredTarget, version int64) error {
	at := now()
	check := func(tmp string) error { return verifyBackup(ctx, tmp, version) }
	if version == 0 {
		check = func(tmp string) error { return verifyLegacyBackup(ctx, tmp) }
	}
	if err := writeBackup(ctx, db, target.dest, check); err != nil {
		return fmt.Errorf("backup of the restored database to %s failed, no migration was attempted: %w", target.dest, err)
	}
	target.written = RestoredBackup{path: target.dest, version: version, at: at}
	log.Printf("db: the restored database has pending migrations, backup written to %s", filepath.Base(target.dest))
	return nil
}

// appliedVersion returns the schema version of the database behind conn: the
// highest applied goose version, or 0 without a version table.
func appliedVersion(ctx context.Context, conn *sql.DB) (int64, error) {
	versioned, err := tableExists(ctx, conn, "goose_db_version")
	if err != nil || !versioned {
		return 0, err
	}
	var version int64
	err = conn.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&version)
	return version, err
}

// preMigrationBackupPath returns the backup name for the database at path at
// schema version; n > 0 adds a counter for when the name is taken.
func preMigrationBackupPath(path string, version int64, n int) string {
	return preMigrationBackupPathAt(path, version, n, now())
}

func preMigrationBackupPathAt(path string, version int64, n int, at time.Time) string {
	ext := filepath.Ext(path)
	counter := ""
	if n > 0 {
		counter = fmt.Sprintf("-%d", n)
	}
	return fmt.Sprintf("%s%s%05d-%s%s%s", strings.TrimSuffix(path, ext), preMigrationInfix, version,
		at.UTC().Format("20060102-150405.000"), counter, ext)
}

// writeBackup copies the database behind db to dest with VACUUM INTO. The copy
// holds all member and bank data, so it is created first, only readable by the
// owner: VACUUM INTO accepts an existing empty file and would otherwise create
// it with the default mode.
//
// The copy is written to dest+tempBackupSuffix, checked with verify (if not
// nil), flushed to disk and only then given the name dest; the directory is
// flushed too where the platform allows it. So a crash or power loss never
// leaves a half-written file under dest, and once writeBackup returns, the
// backup is on disk before the migrations change the database. Neither dest
// nor the temporary name is overwritten: if one exists, the error wraps
// fs.ErrExist. On any failure the copy and its SQLite side files are removed.
// A temporary copy left by a crash is dealt with on the next Open
// (removeLeftoverTempBackups): deleted if the database still has the schema
// version of the copy, kept as the backup otherwise.
func writeBackup(ctx context.Context, db *sql.DB, dest string, verify func(tmp string) error) error {
	if err := ensureMissing(dest); err != nil {
		return err
	}
	tmp := dest + tempBackupSuffix
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		removeBackup(tmp)
		return err
	}
	if err := finishBackup(ctx, db, tmp, dest, verify); err != nil {
		removeBackup(tmp)
		return err
	}
	if err := syncBackupDir(filepath.Dir(dest)); err != nil {
		// The name may not survive a power loss, so the backup is not
		// relied on; tmp is gone already unless removing it failed.
		removeBackup(dest)
		removeBackup(tmp)
		return fmt.Errorf("flush backup directory: %w", err)
	}
	return nil
}

// finishBackup fills, checks and flushes the temporary copy tmp and gives it
// the name dest.
func finishBackup(ctx context.Context, db *sql.DB, tmp, dest string, verify func(string) error) error {
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(tmp); err != nil {
			return err
		}
	}
	if err := syncBackupFile(tmp); err != nil {
		return fmt.Errorf("flush backup: %w", err)
	}
	return moveNoReplace(tmp, dest)
}

// moveNoReplace gives the file tmp the name dest without replacing a file
// that has it: a hard link fails if dest exists (the error wraps
// fs.ErrExist), and tmp is removed once dest points to the copy. File systems
// without hard links (FAT, some network drives) fall back to checking that
// dest is missing and os.Rename, which would replace a file created between
// the two steps; only one process uses the database, and backup names carry
// milliseconds and a counter.
func moveNoReplace(tmp, dest string) error {
	err := linkFile(tmp, dest)
	if err == nil {
		if err := os.Remove(tmp); err != nil {
			// dest is complete; the second name of the same file stays
			// until the next Open removes it (removeLeftoverTempBackups).
			log.Printf("db: remove temporary backup %s: %v", filepath.Base(tmp), withoutPath(err))
		}
		return nil
	}
	if errors.Is(err, fs.ErrExist) {
		return err
	}
	if err := ensureMissing(dest); err != nil {
		return err
	}
	return os.Rename(tmp, dest)
}

// ensureMissing returns an error wrapping fs.ErrExist if path exists.
func ensureMissing(path string) error {
	_, err := os.Lstat(path)
	switch {
	case err == nil:
		return &fs.PathError{Op: "create", Path: path, Err: fs.ErrExist}
	case errors.Is(err, fs.ErrNotExist):
		return nil
	default:
		return err
	}
}

// syncFile flushes the file at path to disk. It is opened for writing because
// Windows flushes only handles with write access.
func syncFile(path string) error {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// SyncDir flushes the directory dir, so that names added to it and removed
// from it stay so after a power loss. Where that is not possible (Windows, and
// file systems that reject it, see checkDirSync) it is skipped without error.
func SyncDir(dir string) error { return syncDir(dir) }

// syncDir flushes the directory dir, so a new name in it survives a power
// loss. Windows cannot flush directories, and some file systems reject it
// (see checkDirSync); there it is skipped.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return checkDirSync(d.Sync())
}

// checkDirSync returns the error of a directory flush, or nil if the file
// system only rejected the flush: errors.ErrUnsupported (ENOTSUP, EOPNOTSUPP,
// ENOSYS), EINVAL, and EPERM, EACCES or EBADF, which network drives and FUSE
// file systems return for fsync on a directory. The backup file itself was
// flushed before; only its name may then not survive a power loss. A skipped
// flush is logged with the kind of error, never the path. All other errors,
// such as EIO, are returned.
func checkDirSync(err error) error {
	if err == nil {
		return nil
	}
	for _, skip := range []error{errors.ErrUnsupported, syscall.EINVAL, syscall.EPERM, syscall.EACCES, syscall.EBADF} {
		if errors.Is(err, skip) {
			log.Printf("db: flush of the backup directory skipped, the file system rejects it (%v); the backup file itself is flushed", withoutPath(err))
			return nil
		}
	}
	return err
}

// removeBackup removes a backup file and the journal files SQLite may have
// left next to it.
func removeBackup(path string) {
	_ = os.Remove(path)
	removeSideFiles(path)
}

// verifyBackupFile opens the backup at path read-only and checks that it is an
// intact SQLite database at schema version want.
func verifyBackupFile(ctx context.Context, path string, want int64) error {
	return checkCopy(ctx, path, func(conn *sql.DB) error {
		version, err := appliedVersion(ctx, conn)
		if err != nil {
			return fmt.Errorf("%w: read schema version: %v", ErrCorrupt, err)
		}
		if version != want {
			return fmt.Errorf("%w: backup has schema version %d, want %d", ErrCorrupt, version, want)
		}
		return nil
	})
}

// verifyLegacyBackupFile opens the copy of a legacy database at path
// read-only and checks that it is an intact SQLite database. A legacy
// database has no schema version to compare.
func verifyLegacyBackupFile(ctx context.Context, path string) error {
	return checkCopy(ctx, path, nil)
}

// checkCopy opens the copy at path read-only, checks its header and
// PRAGMA integrity_check, then runs more (if not nil). Side files SQLite
// leaves next to the copy are removed.
func checkCopy(ctx context.Context, path string, more func(*sql.DB) error) error {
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
	if more != nil {
		return more(conn)
	}
	return nil
}
