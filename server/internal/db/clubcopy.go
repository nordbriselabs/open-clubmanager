package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ClubCopyKind marks the file names of the copies of the database written before
// a club changes it: "<name><kind><UTC time, milliseconds><ext>", for example
// "club-vor-beitritt-20261215-101500.123.db". They are not encrypted, so they
// are deleted after 30 days (handlers.RemoveExpiredCopies).
//
// A copy without a deadline has a time without milliseconds and always the
// extension ".db". Earlier versions named all of these copies like that, in local
// time. The first start with a right clock at which no recovery is open gives it a
// name with a deadline.
type ClubCopyKind string

const (
	// JoinCopy is written before local data is replaced by that of a club.
	JoinCopy ClubCopyKind = "-vor-beitritt-"
	// CreateCopy is written before an unfinished club is undone.
	CreateCopy ClubCopyKind = "-vor-neuanlegen-"

	// UndatedCopyStampLayout and UndatedCopyExt make up the name of a copy
	// without a deadline.
	UndatedCopyStampLayout = "20060102-150405"
	UndatedCopyExt         = ".db"
)

// EarliestRightClock is a time before this code was released. A clock that shows an
// earlier one is slow. Copies with a right time stamp then look as if they were
// from the future, and one that gets the time now would be deleted on the next start
// with a right clock.
var EarliestRightClock = time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

// NewClubCopy writes a copy of the database behind conn next to the file that is
// open, only readable by the owner, and returns its path. If a name is taken, it
// takes the next time stamp. If the clock is slow, the copy has no deadline yet.
// The caller calls FlushClubCopy before it relies on the copy, and RemoveClubCopy
// if it does not need it. On an error nothing is left behind.
func NewClubCopy(ctx context.Context, conn *sql.DB, kind ClubCopyKind, deadline bool, now time.Time) (string, error) {
	// Not the configured path: a link there may lead to another file by now, and
	// the copy must not leave an encrypted drive.
	file, err := MainFile(ctx, conn)
	if err != nil {
		return "", err
	}
	if file == "" {
		return "", errors.New("the open database is not a file")
	}
	layout, step, ext := CopyStampLayout, time.Millisecond, filepath.Ext(file)
	if !deadline || now.Before(EarliestRightClock) {
		layout, step, ext = UndatedCopyStampLayout, time.Second, UndatedCopyExt
	}
	stem := strings.TrimSuffix(file, filepath.Ext(file)) + string(kind)
	for i := range maxBackupNameTries {
		path := stem + now.UTC().Add(time.Duration(i)*step).Format(layout) + ext
		err := writeClubCopy(ctx, conn, path)
		if err == nil {
			return path, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", err
		}
	}
	return "", fmt.Errorf("no free name for the copy: %w", fs.ErrExist)
}

func writeClubCopy(ctx context.Context, conn *sql.DB, path string) error {
	// A journal left there would be taken for one of the copy.
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if err := ensureMissing(path + suffix); err != nil {
			return err
		}
	}
	// VACUUM INTO accepts an existing empty file and would otherwise create it
	// with the default mode.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if err = f.Close(); err == nil {
		_, err = conn.ExecContext(ctx, `VACUUM INTO ?`, path)
	}
	if err != nil {
		RemoveClubCopy(path)
	}
	return err
}

// FlushClubCopy puts the copy and its name on disk.
func FlushClubCopy(path string) error {
	if err := syncBackupFile(path); err != nil {
		return err
	}
	return syncBackupDir(filepath.Dir(path))
}

// RemoveClubCopy deletes the copy with its journal files.
func RemoveClubCopy(path string) { removeBackup(path) }
