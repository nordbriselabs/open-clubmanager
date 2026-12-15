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

// keepPreMigrationBackups is how many automatic pre-migration backups of a
// database are kept; older ones are deleted after a new one was written.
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
// provider has migrations to apply. A new database (schema version 0) holds
// nothing to save and gets no backup. Any error means no migration may run.
func backupBeforeMigration(ctx context.Context, db *sql.DB, provider *goose.Provider, path string) error {
	pending, err := provider.HasPending(ctx)
	if err != nil {
		return fmt.Errorf("check pending migrations: %w", err)
	}
	if !pending {
		return nil
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("read schema version: %w", err)
	}
	if version == 0 {
		return nil
	}

	backup := preMigrationBackupPath(path, version)
	if err := writeBackup(ctx, db, backup); err != nil {
		return fmt.Errorf("backup before migration to %s failed, no migration was attempted: %w", backup, err)
	}
	if err := verifyBackup(ctx, backup, version); err != nil {
		removeBackup(backup)
		return fmt.Errorf("backup before migration to %s failed its check, no migration was attempted: %w", backup, err)
	}
	log.Printf("db: schema version %d has pending migrations, backup written to %s", version, backup)
	rotatePreMigrationBackups(path, backup)
	return nil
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

// rotatePreMigrationBackups deletes all but the newest keepPreMigrationBackups
// automatic pre-migration backups of the database at path. Only files whose
// name matches the pattern of preMigrationBackupPath for this database are
// considered, so backups of other origin are never touched; keep, the backup
// just written, is never deleted. Failures are logged: the new backup exists,
// so they are no reason to stop the migration.
func rotatePreMigrationBackups(path, keep string) {
	dir := filepath.Dir(path)
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(filepath.Base(path), ext)

	entries, err := os.ReadDir(dir)
	if err != nil {
		log.Printf("db: list old pre-migration backups in %s: %v", dir, err)
		return
	}
	type backup struct{ name, stamp string }
	var others []backup
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || name == filepath.Base(keep) {
			continue
		}
		if !strings.HasPrefix(name, stem) || !strings.HasSuffix(name, ext) || len(name) < len(stem)+len(ext) {
			continue
		}
		m := preMigrationSuffix.FindStringSubmatch(name[len(stem) : len(name)-len(ext)])
		if m == nil {
			continue
		}
		others = append(others, backup{name: name, stamp: m[2]})
	}
	// Newest first: by time stamp, then by name (which holds the version).
	sort.Slice(others, func(i, j int) bool {
		if others[i].stamp != others[j].stamp {
			return others[i].stamp > others[j].stamp
		}
		return others[i].name > others[j].name
	})
	if len(others) <= keepPreMigrationBackups-1 {
		return
	}
	for _, b := range others[keepPreMigrationBackups-1:] {
		old := filepath.Join(dir, b.name)
		if err := os.Remove(old); err != nil {
			log.Printf("db: delete old pre-migration backup %s: %v", old, err)
			continue
		}
		log.Printf("db: deleted old pre-migration backup %s", old)
	}
}
