package db

import (
	"cmp"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Each update that changes the database leaves a full copy of it next to the
// database file (backupBeforeMigration). Such a copy holds all member and
// bank data in clear text, also of members deleted since, so the copies do
// not pile up: after a successful update, old ones are deleted
// (rotatePreMigrationBackups).

// keepPreMigrationVersions is for how many schema versions the newest
// automatic pre-migration backup is kept.
const keepPreMigrationVersions = 3

// preMigrationBackup is a finished automatic pre-migration backup of the
// database, found in its folder.
type preMigrationBackup struct {
	name    string // file name
	version int64  // schema version it holds
	stamp   string // UTC time stamp from the name, "yyyymmdd-hhmmss.mmm"
	counter int    // counter added to a taken name, 0 without
}

// parsePreMigrationBackup reports whether name is exactly the file name of an
// automatic pre-migration backup of the database at path
// (preMigrationBackupPath), with or without milliseconds (names without count
// as .000) and with or without counter. Temporary copies, the copy of a
// legacy database and all other files do not match.
func parsePreMigrationBackup(path, name string) (preMigrationBackup, bool) {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)
	rest, ok := strings.CutPrefix(name, stem)
	if !ok {
		return preMigrationBackup{}, false
	}
	middle, ok := strings.CutSuffix(rest, ext)
	if !ok {
		return preMigrationBackup{}, false
	}
	m := preMigrationSuffix.FindStringSubmatch(middle)
	if m == nil {
		return preMigrationBackup{}, false
	}
	b := preMigrationBackup{name: name, stamp: m[2] + ".000"}
	var err error
	if b.version, err = strconv.ParseInt(m[1], 10, 64); err != nil {
		return preMigrationBackup{}, false
	}
	if m[3] != "" {
		b.stamp = m[2] + "." + m[3]
	}
	if m[4] != "" {
		if b.counter, err = strconv.Atoi(m[4]); err != nil {
			return preMigrationBackup{}, false
		}
	}
	return b, true
}

// IsPreMigrationBackup reports whether name is exactly the file name of an
// automatic pre-migration backup of the database at path.
func IsPreMigrationBackup(path, name string) bool {
	_, ok := parsePreMigrationBackup(path, name)
	return ok
}

// rotatePreMigrationBackups deletes old automatic pre-migration backups of the
// database at path. keep is the backup Open wrote before the migrations it
// has just applied; Open calls this only after all of them succeeded. goose
// applies each migration in its own transaction, so a failed update can leave
// the database at an intermediate version, and every further start writes a
// backup of that state. Rotating after a failed start could push the copy
// from before the update out; after failed starts nothing is deleted.
//
// Of each schema version only the newest backup is kept, and only for
// keepPreMigrationVersions schema versions:
//
//   - the version of keep, with keep as its newest backup. keep is never
//     deleted, whatever time stamps other backups carry (the clock may have
//     been set back);
//   - then the versions below it, highest first: the backups of failed
//     starts carry intermediate versions, so the copy from before the update
//     keeps its own slot;
//   - then the versions above it, highest first: backups from before an
//     older backup was restored.
//
// The versions, not the time stamps, decide which versions are kept, so a
// clock set back does not change the choice. Within one version, the newest
// backup is the one with the latest time stamp, then the highest counter.
//
// Only regular files whose name is exactly a pre-migration backup name of
// this database are looked at: temporary copies (.tmp), the copy of a legacy
// database (.pre-uuid-), copies made before a restore (.pre-restore-),
// copies of the user, other databases, directories and symbolic links are
// never touched. A deleted backup loses its -wal, -shm and -journal files
// too, as they may hold member data; a backup that cannot be deleted keeps
// them. Failures are logged with the file name only (the directory usually
// holds the user's name) and the rest is still deleted: the database is
// migrated and keep exists, so they are no reason to fail Open.
//
// migrate (for Open) and RestoredBackup.Adopt (for a restore, once its
// switch is final) call this under migrateMu, which also
// covers the backup and the migrations of every other Open in this process: a
// backup another Open has just written and is about to migrate from is never
// deleted here. migrateMu does not cover removeLeftoverTempBackups, which
// Open runs before it (see tempcleanup.go).
func rotatePreMigrationBackups(path, keep string) {
	dir := filepath.Dir(path)
	kept, ok := parsePreMigrationBackup(path, filepath.Base(keep))
	if !ok {
		log.Printf("db: old pre-migration backups not rotated, %s is no pre-migration backup name", filepath.Base(keep))
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("db: could not look for old pre-migration backups: %v", withoutPath(err))
		// os.ReadDir returns the entries it read before the error.
	}

	var backups []preMigrationBackup
	for _, e := range entries {
		if e.Name() == kept.name || !e.Type().IsRegular() {
			continue
		}
		// If path is a link (rotateBesideLink), it may lead to a file with such
		// a name.
		if b, ok := parsePreMigrationBackup(path, e.Name()); ok && !SameFile(filepath.Join(dir, e.Name()), path) {
			backups = append(backups, b)
		}
	}
	slices.SortFunc(backups, func(a, b preMigrationBackup) int {
		return comparePreMigrationBackups(kept.version, a, b)
	})

	slots := map[int64]bool{kept.version: true}
	for _, b := range backups {
		if !slots[b.version] && len(slots) < keepPreMigrationVersions {
			slots[b.version] = true
			continue
		}
		deletePreMigrationBackup(dir, b.name)
	}
}

// comparePreMigrationBackups orders backups the way rotatePreMigrationBackups
// fills its slots, given the version of the backup just written: versions up
// to it before those above it, higher versions first, and within a version
// the newest backup first.
func comparePreMigrationBackups(current int64, a, b preMigrationBackup) int {
	aAbove, bAbove := a.version > current, b.version > current
	if aAbove != bAbove {
		if aAbove {
			return 1
		}
		return -1
	}
	return cmp.Or(
		cmp.Compare(b.version, a.version),
		cmp.Compare(b.stamp, a.stamp),
		cmp.Compare(b.counter, a.counter),
		cmp.Compare(b.name, a.name),
	)
}

// deletePreMigrationBackup deletes the backup name in dir and then its
// journal files. If the backup itself cannot be deleted, its journal files
// stay with it.
func deletePreMigrationBackup(dir, name string) {
	if err := removeFile(filepath.Join(dir, name)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		log.Printf("db: could not delete old pre-migration backup %s: %v", name, withoutPath(err))
		return
	}
	for _, suffix := range sideFileSuffixes {
		side := name + suffix
		if err := removeFile(filepath.Join(dir, side)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			log.Printf("db: could not delete journal file %s of an old pre-migration backup: %v", side, withoutPath(err))
		}
	}
	log.Printf("db: deleted old pre-migration backup %s", name)
}
