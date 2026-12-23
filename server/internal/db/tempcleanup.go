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
	"strconv"
	"strings"
)

// A crash or power loss while an automatic backup is written can leave its
// temporary copy (backup name plus tempBackupSuffix) behind. Such a copy may
// be complete and holds all member and bank data in clear text, so Open
// deals with it on every start (removeLeftoverTempBackups), before it writes
// a backup and whether or not migrations are pending: it is deleted if the
// database still holds everything it holds, and otherwise kept, as the
// finished backup where possible.

// preMigrationSuffix matches what follows the database name in the file name
// of an automatic pre-migration backup (preMigrationBackupPath), without the
// extension. The groups are the schema version, the time stamp without
// milliseconds, the milliseconds and the counter. Names from before the
// millisecond time stamp ("-20261215-101500") match too.
var preMigrationSuffix = regexp.MustCompile(`^[.]pre-migration-v([0-9]+)-([0-9]{8}-[0-9]{6})(?:[.]([0-9]{3}))?(?:-([0-9]+))?$`)

// legacyBackupSuffix matches what follows the database name in the file name
// of the copy of a legacy database (legacyBackupPath), without the extension.
var legacyBackupSuffix = regexp.MustCompile(`^[.]pre-uuid-[0-9]{8}-[0-9]{6}$`)

// sideFileSuffixes are the journal files SQLite may keep next to a database.
var sideFileSuffixes = []string{"-wal", "-shm", "-journal"}

// Tests replace these to reach the error paths.
var (
	// removeFile deletes one leftover file.
	removeFile = os.Remove
	// databaseVersion reads the schema version of the database file.
	databaseVersion = readDatabaseVersion
)

// automaticBackupVersion reports whether name is exactly the file name of an
// automatic backup of the database at path: a pre-migration backup (with or
// without milliseconds, with or without counter) or the copy of a legacy
// database. It returns the schema version the backup holds: the one in its
// name, or 0 for the copy of a legacy database, which has no schema version.
func automaticBackupVersion(path, name string) (int64, bool) {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)
	rest, ok := strings.CutPrefix(name, stem)
	if !ok {
		return 0, false
	}
	middle, ok := strings.CutSuffix(rest, ext)
	if !ok {
		return 0, false
	}
	if legacyBackupSuffix.MatchString(middle) {
		return 0, true
	}
	m := preMigrationSuffix.FindStringSubmatch(middle)
	if m == nil {
		return 0, false
	}
	version, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil {
		return 0, false
	}
	return version, true
}

// leftover is a temporary copy of an automatic backup, or one of its journal
// files, found in the folder of the database.
type leftover struct {
	name    string // file name
	tmp     string // file name of the temporary copy itself
	backup  string // file name of the finished backup
	version int64  // schema version the backup holds
	side    bool   // a -wal, -shm or -journal file
}

// parseLeftover reports whether name is a temporary copy of an automatic
// backup of the database at path, or one of its journal files.
func parseLeftover(path, name string) (leftover, bool) {
	l := leftover{name: name}
	main := name
	for _, suffix := range sideFileSuffixes {
		if trimmed, cut := strings.CutSuffix(name, suffix); cut {
			main, l.side = trimmed, true
			break
		}
	}
	backup, ok := strings.CutSuffix(main, tempBackupSuffix)
	if !ok {
		return leftover{}, false
	}
	version, ok := automaticBackupVersion(path, backup)
	if !ok {
		return leftover{}, false
	}
	l.tmp, l.backup, l.version = main, backup, version
	return l, true
}

// removeLeftoverTempBackups deals with the temporary copies of automatic
// backups of the database at path that a crash or power loss left in its
// folder. Only regular files whose name is exactly an automatic backup name
// of this database plus tempBackupSuffix (and maybe a journal suffix) are
// looked at; symbolic links, directories and all other files are never
// touched. A temporary copy is
//
//   - deleted if it is a second name (hard link) of its finished backup,
//     which moveNoReplace could not remove: the backup stays intact;
//   - deleted if the schema version of the database equals the one in the
//     name: no migration ran since, so the database itself still holds
//     everything the copy holds;
//   - otherwise kept, because it may be the only copy of its data: after a
//     migration, writeBackup gives the copy its name and only then migrates,
//     but where the directory cannot be flushed (Windows, some network
//     drives) a power loss can lose the name and leave the .tmp; a database
//     older than the copy (a restored older backup, a replaced or empty
//     file) does not hold what the copy holds either. Such a copy becomes
//     the finished backup (preserveLeftover); if that is not possible, or
//     the schema version of the database cannot be read, it stays as it is.
//
// Journal files go with their copy: they are deleted unless the copy is still
// there afterwards, so also if it is missing.
//
// Open calls this without a lock. Within the server, Open for the same path
// can run concurrently: handlers.openDatabase (setup, switching the
// database) calls it without a.dbMu, a restore calls it under a.dbMu. One
// Open can then delete the .tmp another is still writing; that backup then
// fails and its Open migrates nothing. A copy whose version differs from the
// database's is kept as the backup, and with several Opens at once (one of
// them switching to an older database) that can be a copy another Open is
// still writing. This loses no data: preserveLeftover keeps it only if it
// passes the check, and the other Open then finds the backup name taken
// (fs.ErrExist) and writes its backup under the next counter. Failures are logged
// with the file name only (the directory usually holds the user's name) and
// never stop Open.
func removeLeftoverTempBackups(ctx context.Context, path string) {
	removeLeftoverTempBackupsNamed(ctx, path, path)
}

// removeLeftoverTempBackupsNamed is removeLeftoverTempBackups for the database
// at path, but looks for copies next to namedAfter and with its name: a link to
// the database, where earlier versions wrote them.
func removeLeftoverTempBackupsNamed(ctx context.Context, namedAfter, path string) {
	dir := filepath.Dir(namedAfter)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("db: could not look for leftover temporary backups: %v", withoutPath(err))
		}
		// os.ReadDir returns the entries it read before the error.
	}
	var leftovers []leftover
	for _, e := range entries {
		// The link may lead to a file with such a name.
		if l, ok := parseLeftover(namedAfter, e.Name()); ok && e.Type().IsRegular() && !SameFile(filepath.Join(dir, l.tmp), path) {
			leftovers = append(leftovers, l)
		}
	}
	if len(leftovers) == 0 {
		return
	}

	// The schema version is read once, and only if a copy needs it.
	var (
		read       bool
		version    int64
		versionErr error
	)
	dbVersion := func() (int64, error) {
		if !read {
			read = true
			version, versionErr = databaseVersion(ctx, path)
		}
		return version, versionErr
	}
	for _, l := range leftovers {
		if !l.side {
			handleLeftover(ctx, dir, l, dbVersion)
		}
	}
	for _, l := range leftovers {
		if !l.side {
			continue
		}
		if exists(filepath.Join(dir, l.tmp)) {
			continue // kept together with its copy
		}
		remove(dir, l.name, "journal file of a leftover temporary backup")
	}
}

// handleLeftover deletes or keeps one temporary copy, see
// removeLeftoverTempBackups.
func handleLeftover(ctx context.Context, dir string, l leftover, dbVersion func() (int64, error)) {
	tmp := filepath.Join(dir, l.name)
	dest := filepath.Join(dir, l.backup)
	if same, _ := sameFile(tmp, dest); same {
		remove(dir, l.name, "leftover temporary backup (second name of the finished backup "+l.backup+")")
		return
	}
	version, err := dbVersion()
	if err != nil {
		log.Printf("db: kept leftover temporary backup %s, the schema version of the database could not be read: %v",
			l.name, withoutPath(err))
		return
	}
	if version == l.version {
		remove(dir, l.name, "leftover temporary backup")
		return
	}
	// Migrated since, or the database at path is older than the copy (a
	// restore of an older backup, a replaced or empty file): either way the
	// copy may hold data the database does not.
	why := "the database was migrated since"
	if version < l.version {
		why = "the database is older than the copy"
	}
	if err := preserveLeftover(ctx, tmp, dest, l.version); err != nil {
		log.Printf("db: kept leftover temporary backup %s, %s and it may be the only copy of its data: %v",
			l.name, why, withoutPath(err))
		return
	}
	log.Printf("db: kept leftover temporary backup %s as backup %s, %s", l.name, l.backup, why)
}

// preserveLeftover gives the temporary copy tmp, which should hold schema
// version want, its backup name dest the way writeBackup does: checked,
// flushed, without replacing a file, then the directory flushed. On an error
// before the move, tmp stays as it is. A copy with a -journal file is not
// opened, since opening it could roll the journal back into it.
func preserveLeftover(ctx context.Context, tmp, dest string, want int64) error {
	if exists(dest) {
		return fmt.Errorf("another file has the backup name: %w", fs.ErrExist)
	}
	if exists(tmp + "-journal") {
		return errors.New("it has a -journal file and is left untouched")
	}
	if err := verifyBackup(ctx, tmp, want); err != nil {
		return fmt.Errorf("check: %w", err)
	}
	if err := syncBackupFile(tmp); err != nil {
		return fmt.Errorf("flush: %w", err)
	}
	if err := moveNoReplace(tmp, dest); err != nil {
		return fmt.Errorf("rename: %w", err)
	}
	if err := syncBackupDir(filepath.Dir(dest)); err != nil {
		// The backup has its name; the next start keeps it either way.
		log.Printf("db: flush of the backup directory failed after keeping %s: %v",
			filepath.Base(dest), withoutPath(err))
	}
	return nil
}

// remove deletes the file name in dir and logs it as what.
func remove(dir, name, what string) {
	if err := removeFile(filepath.Join(dir, name)); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("db: could not delete %s %s: %v", what, name, withoutPath(err))
		}
		return
	}
	log.Printf("db: deleted %s %s", what, name)
}

// readDatabaseVersion reads the schema version of the database at path the
// way checkNotTooNew reads it first: read-only, without changing the file. A
// missing file is an error: a copy next to it is then kept.
func readDatabaseVersion(ctx context.Context, path string) (int64, error) {
	if _, err := os.Stat(path); err != nil {
		return 0, err
	}
	immutable := !exists(path+"-wal") && !exists(path+"-journal")
	conn, err := sql.Open("sqlite", readOnlyDSN(path, immutable))
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	conn.SetMaxOpenConns(1)
	return appliedVersion(ctx, conn)
}

// sameFile reports whether a and b are names of the same file. A missing b is
// not an error.
func sameFile(a, b string) (bool, error) {
	ai, err := os.Lstat(a)
	if err != nil {
		return false, err
	}
	bi, err := os.Lstat(b)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(ai, bi), nil
}
