package db

import (
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// A crash or power loss while an automatic backup is written can leave its
// temporary copy (backup name plus tempBackupSuffix) behind. Such a copy may
// be complete and holds all member and bank data in clear text, so Open
// deletes it on every start (removeLeftoverTempBackups), before it writes a
// backup and whether or not migrations are pending.

// preMigrationSuffix matches what follows the database name in the file name
// of an automatic pre-migration backup (preMigrationBackupPath), without the
// extension. Names from before the millisecond time stamp
// ("-20261215-101500") match too.
var preMigrationSuffix = regexp.MustCompile(`^[.]pre-migration-v[0-9]+-[0-9]{8}-[0-9]{6}(?:[.][0-9]{3})?(?:-[0-9]+)?$`)

// legacyBackupSuffix matches what follows the database name in the file name
// of the copy of a legacy database (legacyBackupPath), without the extension.
var legacyBackupSuffix = regexp.MustCompile(`^[.]pre-uuid-[0-9]{8}-[0-9]{6}$`)

// sideFileSuffixes are the journal files SQLite may keep next to a database.
var sideFileSuffixes = []string{"-wal", "-shm", "-journal"}

// removeFile deletes one leftover file; tests replace it to make it fail.
var removeFile = os.Remove

// isAutomaticBackupName reports whether name is exactly the file name of an
// automatic backup of the database at path: a pre-migration backup (with or
// without milliseconds, with or without counter) or the copy of a legacy
// database.
func isAutomaticBackupName(path, name string) bool {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)
	rest, ok := strings.CutPrefix(name, stem)
	if !ok {
		return false
	}
	middle, ok := strings.CutSuffix(rest, ext)
	if !ok {
		return false
	}
	return preMigrationSuffix.MatchString(middle) || legacyBackupSuffix.MatchString(middle)
}

// leftoverBackup reports whether name is a temporary copy of an automatic
// backup of the database at path, or one of its journal files. It returns
// the name of the finished backup and whether name is a journal file.
func leftoverBackup(path, name string) (backup string, side bool, ok bool) {
	main := name
	for _, suffix := range sideFileSuffixes {
		if trimmed, cut := strings.CutSuffix(name, suffix); cut {
			main, side = trimmed, true
			break
		}
	}
	backup, ok = strings.CutSuffix(main, tempBackupSuffix)
	if !ok || !isAutomaticBackupName(path, backup) {
		return "", false, false
	}
	return backup, side, true
}

// removeLeftoverTempBackups deletes the temporary copies of automatic backups
// of the database at path that a crash or power loss left in its folder, with
// their -wal, -shm and -journal files; journal files go even if their .tmp
// main file is missing. Only regular files whose name is exactly an automatic
// backup name of this database plus tempBackupSuffix (and maybe a journal
// suffix) are deleted; symbolic links, directories and all other files are
// never touched. Files are only unlinked, never written, so a .tmp that is a
// second name of a finished backup (moveNoReplace could not remove it) leaves
// that backup intact.
//
// Only one process uses the database, and Open runs this before it writes a
// backup, so no copy is in progress. Failures are logged with the file name
// only (the directory usually holds the user's name) and never stop Open.
func removeLeftoverTempBackups(path string) {
	dir := filepath.Dir(path)
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			log.Printf("db: could not look for leftover temporary backups: %v", withoutPath(err))
		}
		// os.ReadDir returns the entries it read before the error.
	}
	for _, e := range entries {
		name := e.Name()
		backup, side, ok := leftoverBackup(path, name)
		if !ok || !e.Type().IsRegular() {
			continue
		}
		leftover := filepath.Join(dir, name)
		what := "leftover temporary backup"
		if side {
			what = "journal file of a leftover temporary backup"
		} else if same, _ := sameFile(leftover, filepath.Join(dir, backup)); same {
			what = "leftover temporary backup (second name of the finished backup " + backup + ")"
		}
		if err := removeFile(leftover); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				log.Printf("db: could not delete %s %s: %v", what, name, withoutPath(err))
			}
			continue
		}
		log.Printf("db: deleted %s %s", what, name)
	}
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
