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
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/pressly/goose/v3"
)

// Before pending migrations change an existing database, Open writes a copy of
// it next to the database file, checks the copy and only then migrates. If an
// update goes wrong, the club can go back to that copy.

// keepPreMigrationBackups is for how many schema versions an automatic
// pre-migration backup is kept; older ones are deleted after a successful
// update (see rotatePreMigrationBackups).
const keepPreMigrationBackups = 3

// preMigrationInfix marks the file names of automatic pre-migration backups:
// "<name>.pre-migration-v<schema>-<UTC time, milliseconds>[-<n>]<ext>", for
// example "club.pre-migration-v00017-20261215-101500.123.db". The counter n
// is added only if that name is already taken.
const preMigrationInfix = ".pre-migration-v"

// preMigrationSuffix matches what follows the database name in the file name
// of an automatic pre-migration backup, without the extension. Names from
// before the millisecond time stamp ("-20261215-101500") still match, so
// those backups are rotated too.
var preMigrationSuffix = regexp.MustCompile(`^[.]pre-migration-v([0-9]+)-([0-9]{8}-[0-9]{6})(?:[.]([0-9]{3}))?(?:-([0-9]+))?$`)

// maxBackupNameTries bounds the counter added to a taken backup name.
const maxBackupNameTries = 100

// tempBackupSuffix is appended to a backup's name while it is written and
// checked. A file with it never matches preMigrationSuffix, so an aborted copy
// is never taken for a backup, by rotation or by a user.
const tempBackupSuffix = ".tmp"

// Tests replace these to reach the error paths.
var (
	// verifyBackup checks a freshly written pre-migration backup.
	verifyBackup = verifyBackupFile
	// verifyLegacyBackup checks a freshly written copy of a legacy database.
	verifyLegacyBackup = verifyLegacyBackupFile
	// removeFile deletes old backups and leftover temporary copies.
	removeFile = os.Remove
	// linkFile gives a checked copy its backup name (see moveNoReplace).
	linkFile = os.Link
	// syncBackupDir flushes the directory after a backup got its name.
	syncBackupDir = syncDir
)

// backupBeforeMigration writes a checked backup of the database at path if
// provider has migrations to apply and returns its path. A new database
// (schema version 0) holds nothing to save and gets no backup; the path is
// then empty. Any error means no migration may run.
//
// It does not rotate old backups: the caller does that only after all
// migrations were applied (see rotatePreMigrationBackups).
func backupBeforeMigration(ctx context.Context, db *sql.DB, provider *goose.Provider, path string) (string, error) {
	pending, err := provider.HasPending(ctx)
	if err != nil {
		return "", fmt.Errorf("check pending migrations: %w", err)
	}
	if !pending {
		return "", nil
	}
	// Read the same way as verifyBackupFile reads the copy's version.
	version, err := appliedVersion(ctx, db)
	if err != nil {
		return "", fmt.Errorf("read schema version: %w", err)
	}
	if version == 0 {
		return "", nil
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
		log.Printf("db: schema version %d has pending migrations, backup written to %s", version, backup)
		removeLeftoverTempBackups(path)
		return backup, nil
	}
	return "", fmt.Errorf("backup before migration failed, no migration was attempted: %d names for schema version %d are taken: %w",
		maxBackupNameTries, version, fs.ErrExist)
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
	ext := filepath.Ext(path)
	counter := ""
	if n > 0 {
		counter = fmt.Sprintf("-%d", n)
	}
	return fmt.Sprintf("%s%s%05d-%s%s%s", strings.TrimSuffix(path, ext), preMigrationInfix, version,
		now().UTC().Format("20060102-150405.000"), counter, ext)
}

// writeBackup copies the database behind db to dest with VACUUM INTO. The copy
// holds all member and bank data, so it is created first, only readable by the
// owner: VACUUM INTO accepts an existing empty file and would otherwise create
// it with the default mode.
//
// The copy is written to dest+tempBackupSuffix, checked with verify (if not
// nil), flushed to disk and only then renamed to dest; the directory is
// flushed too where the platform allows it. So a crash or power loss never
// leaves a half-written file under dest, and once writeBackup returns, the
// backup is on disk before the migrations change the database. Neither dest
// nor the temporary name is overwritten: if one exists, the error wraps
// fs.ErrExist. On any failure the copy is removed. A temporary copy left by a
// crash is deleted by removeLeftoverTempBackups after the next backup.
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

// finishBackup fills, checks and flushes the temporary copy tmp and renames it
// to dest.
func finishBackup(ctx context.Context, db *sql.DB, tmp, dest string, verify func(string) error) error {
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, tmp); err != nil {
		return err
	}
	if verify != nil {
		if err := verify(tmp); err != nil {
			return err
		}
	}
	if err := syncFile(tmp); err != nil {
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
			// dest is complete; the leftover is deleted after the next
			// backup (removeLeftoverTempBackups).
			log.Printf("db: remove temporary backup %s: %v", tmp, err)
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

// syncDir flushes the directory dir, so a rename in it survives a power loss.
// Windows cannot flush directories, and some file systems (network drives)
// reject it; there it is skipped.
func syncDir(dir string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	// errors.ErrUnsupported covers ENOTSUP, EOPNOTSUPP and ENOSYS.
	if err := d.Sync(); err != nil && !errors.Is(err, errors.ErrUnsupported) && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}

// removeBackup removes a backup file and the journal files SQLite may have
// left next to it.
func removeBackup(path string) {
	for _, suffix := range []string{"", "-wal", "-shm", "-journal"} {
		_ = os.Remove(path + suffix)
	}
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

// verifyLegacyBackupFile checks that the copy of a legacy database at path is
// an intact SQLite database. A legacy database has no schema version.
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

// matchPreMigrationBackup reports whether name is the file name of an
// automatic pre-migration backup of the database at path. It returns the
// schema version and a key that sorts backups by age: the time stamp (names
// without milliseconds count as .000), then the counter.
func matchPreMigrationBackup(path, name string) (version, order string, ok bool) {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)
	if !strings.HasPrefix(name, stem) || !strings.HasSuffix(name, ext) || len(name) < len(stem)+len(ext) {
		return "", "", false
	}
	m := preMigrationSuffix.FindStringSubmatch(name[len(stem) : len(name)-len(ext)])
	if m == nil {
		return "", "", false
	}
	millis := m[3]
	if millis == "" {
		millis = "000"
	}
	counter := 0
	if m[4] != "" {
		var err error
		if counter, err = strconv.Atoi(m[4]); err != nil {
			return "", "", false
		}
	}
	return m[1], fmt.Sprintf("%s.%s-%09d", m[2], millis, counter), true
}

// legacyBackupSuffix matches what follows the database name in the file name
// of the copy of a legacy database (legacyBackupPath), without the extension.
var legacyBackupSuffix = regexp.MustCompile(`^[.]pre-uuid-[0-9]{8}-[0-9]{6}$`)

// isAutomaticBackupName reports whether name is the file name of an automatic
// backup of the database at path: a pre-migration backup or the copy of a
// legacy database.
func isAutomaticBackupName(path, name string) bool {
	if _, _, ok := matchPreMigrationBackup(path, name); ok {
		return true
	}
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)
	if !strings.HasPrefix(name, stem) || !strings.HasSuffix(name, ext) || len(name) < len(stem)+len(ext) {
		return false
	}
	return legacyBackupSuffix.MatchString(name[len(stem) : len(name)-len(ext)])
}

// removeLeftoverTempBackups deletes temporary copies (backup name plus
// tempBackupSuffix) that a crash or power loss left behind while an automatic
// backup of the database at path was written. Such a copy may be complete and
// holds all member and bank data in clear text. It runs after a backup was
// written, so no copy of this database is in progress. Only regular files
// whose name is exactly an automatic backup name of this database plus
// tempBackupSuffix are deleted, together with their SQLite side files;
// symbolic links, directories and other files are never touched. Failures are
// logged: the new backup exists, so they are no reason to fail.
func removeLeftoverTempBackups(path string) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("db: list leftover temporary backups in %s: %v", dir, err)
		return
	}
	for _, e := range entries {
		name, ok := strings.CutSuffix(e.Name(), tempBackupSuffix)
		if !ok || !e.Type().IsRegular() || !isAutomaticBackupName(path, name) {
			continue
		}
		leftover := filepath.Join(dir, e.Name())
		if err := removeFile(leftover); err != nil {
			log.Printf("db: delete leftover temporary backup %s: %v", leftover, err)
			continue
		}
		removeSideFiles(leftover)
		log.Printf("db: deleted leftover temporary backup %s", leftover)
	}
}

// rotatePreMigrationBackups deletes old automatic pre-migration backups of the
// database at path. It runs only after all migrations were applied: goose
// applies each migration in its own transaction, so a failed update can leave
// the database at an intermediate version, and every further start writes a
// backup of that state. Rotating then would push the copy from before the
// update out after a few failed starts.
//
// Of each schema version only the newest backup is kept, and only for the
// keepPreMigrationBackups most recent schema versions. The backups of failed
// starts all carry intermediate versions, so the copy from before the update
// keeps its own slot. Only files whose name matches the pattern of
// preMigrationBackupPath for this database are considered, so backups of other
// origin are never touched; keep, the backup just written, is never deleted.
// Deleted backups lose their SQLite side files too, as these may hold member
// data. Failures are logged: the database is migrated and the new backup
// exists, so they are no reason to fail.
func rotatePreMigrationBackups(path, keep string) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("db: list old pre-migration backups in %s: %v", dir, err)
		return
	}

	type backup struct{ name, version, order string }
	var others []backup
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || name == filepath.Base(keep) {
			continue
		}
		if version, order, ok := matchPreMigrationBackup(path, name); ok {
			others = append(others, backup{name: name, version: version, order: order})
		}
	}
	// Newest first: by time stamp and counter, then by name (which holds the
	// version).
	sort.Slice(others, func(i, j int) bool {
		if others[i].order != others[j].order {
			return others[i].order > others[j].order
		}
		return others[i].name > others[j].name
	})

	kept := map[string]bool{}
	if version, _, ok := matchPreMigrationBackup(path, filepath.Base(keep)); ok {
		kept[version] = true
	}
	for _, b := range others {
		if !kept[b.version] && len(kept) < keepPreMigrationBackups {
			kept[b.version] = true
			continue
		}
		old := filepath.Join(dir, b.name)
		if err := removeFile(old); err != nil {
			log.Printf("db: delete old pre-migration backup %s: %v", old, err)
			continue
		}
		removeSideFiles(old)
		log.Printf("db: deleted old pre-migration backup %s", old)
	}
}
