package db

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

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
// "<name>.pre-migration-v<schema>-<UTC time><ext>", for example
// "club.pre-migration-v00017-20261215-101500.db".
const preMigrationInfix = ".pre-migration-v"

// preMigrationSuffix matches what follows the database name in the file name
// of an automatic pre-migration backup, without the extension.
var preMigrationSuffix = regexp.MustCompile(`^[.]pre-migration-v([0-9]+)-([0-9]{8}-[0-9]{6})$`)

// verifyBackup checks a freshly written backup; tests replace it.
var verifyBackup = verifyBackupFile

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
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return "", fmt.Errorf("read schema version: %w", err)
	}
	if version == 0 {
		return "", nil
	}

	backup := preMigrationBackupPath(path, version)
	if err := writeBackup(ctx, db, backup); err != nil {
		return "", fmt.Errorf("backup before migration to %s failed, no migration was attempted: %w", backup, err)
	}
	if err := verifyBackup(ctx, backup, version); err != nil {
		removeBackup(backup)
		return "", fmt.Errorf("backup before migration to %s failed its check, no migration was attempted: %w", backup, err)
	}
	log.Printf("db: schema version %d has pending migrations, backup written to %s", version, backup)
	return backup, nil
}

func preMigrationBackupPath(path string, version int64) string {
	ext := filepath.Ext(path)
	return fmt.Sprintf("%s%s%05d-%s%s", strings.TrimSuffix(path, ext), preMigrationInfix, version,
		now().UTC().Format("20060102-150405"), ext)
}

// writeBackup copies the database behind db to dest with VACUUM INTO. The copy
// holds all member and bank data, so it is created first, only readable by the
// owner: VACUUM INTO accepts an existing empty file and would otherwise create
// it with the default mode. O_EXCL keeps an existing file from being
// overwritten. On failure the copy is removed.
func writeBackup(ctx context.Context, db *sql.DB, dest string) error {
	f, err := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err := f.Close(); err != nil {
		removeBackup(dest)
		return err
	}
	if _, err := db.ExecContext(ctx, `VACUUM INTO ?`, dest); err != nil {
		removeBackup(dest)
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
	var version int64
	if err := conn.QueryRowContext(ctx,
		`SELECT COALESCE(MAX(version_id), 0) FROM goose_db_version WHERE is_applied`).Scan(&version); err != nil {
		return fmt.Errorf("%w: read schema version: %v", ErrCorrupt, err)
	}
	if version != want {
		return fmt.Errorf("%w: backup has schema version %d, want %d", ErrCorrupt, version, want)
	}
	return nil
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
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)

	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("db: list old pre-migration backups in %s: %v", dir, err)
		return
	}
	// match returns the schema version and time stamp of an automatic backup
	// of this database, or ok=false for any other file name.
	match := func(name string) (version, stamp string, ok bool) {
		if !strings.HasPrefix(name, stem) || !strings.HasSuffix(name, ext) || len(name) < len(stem)+len(ext) {
			return "", "", false
		}
		m := preMigrationSuffix.FindStringSubmatch(name[len(stem) : len(name)-len(ext)])
		if m == nil {
			return "", "", false
		}
		return m[1], m[2], true
	}

	type backup struct{ name, version, stamp string }
	var others []backup
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || name == filepath.Base(keep) {
			continue
		}
		if version, stamp, ok := match(name); ok {
			others = append(others, backup{name: name, version: version, stamp: stamp})
		}
	}
	// Newest first: by time stamp, then by name (which holds the version).
	sort.Slice(others, func(i, j int) bool {
		if others[i].stamp != others[j].stamp {
			return others[i].stamp > others[j].stamp
		}
		return others[i].name > others[j].name
	})

	kept := map[string]bool{}
	if version, _, ok := match(filepath.Base(keep)); ok {
		kept[version] = true
	}
	for _, b := range others {
		if !kept[b.version] && len(kept) < keepPreMigrationBackups {
			kept[b.version] = true
			continue
		}
		old := filepath.Join(dir, b.name)
		if err := os.Remove(old); err != nil {
			log.Printf("db: delete old pre-migration backup %s: %v", old, err)
			continue
		}
		removeSideFiles(old)
		log.Printf("db: deleted old pre-migration backup %s", old)
	}
}
