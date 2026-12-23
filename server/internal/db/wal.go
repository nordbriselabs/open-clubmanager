package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// ErrCheckpointIncomplete is returned by CheckpointWAL when a reader (for
// example a running backup) kept the checkpoint from copying every frame,
// so the WAL file was not truncated.
var ErrCheckpointIncomplete = errors.New("wal checkpoint incomplete")

// CheckpointWAL copies the WAL into the database file and truncates the WAL
// (PRAGMA wal_checkpoint(TRUNCATE)). After a purge it keeps the erased values
// from staying in the WAL file; the connection zeroes deleted content in the
// database file itself (secure_delete, ADR 0004 section 2.2).
//
// The error never contains values of the database. Callers that run it
// after a committed purge log it and go on: the next purge, the next sync
// that applies changes, or the next start (Open) checkpoints again.
func CheckpointWAL(ctx context.Context, conn RowQuerier) error {
	var busy, logFrames, checkpointed int
	if err := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("wal checkpoint: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("%w: %d of %d frames copied", ErrCheckpointIncomplete, checkpointed, logFrames)
	}
	return nil
}

// CloseFlushed writes everything committed over conn, the only connection to
// the database at path, into the database file, closes conn and flushes the
// file and its directory to disk. If it returns nil, the file alone holds the
// whole database, also after a power loss; with synchronous(NORMAL) a commit
// by itself does not promise that. conn is closed in any case.
func CloseFlushed(ctx context.Context, conn *sql.DB, path string) error {
	path = CleanPath(path)
	err := CheckpointWAL(ctx, conn)
	if cerr := conn.Close(); err == nil && cerr != nil {
		err = fmt.Errorf("close database: %w", cerr)
	}
	if err != nil {
		return err
	}
	for _, suffix := range []string{"-wal", "-journal"} {
		info, err := os.Stat(path + suffix)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if info.Size() > 0 {
			return fmt.Errorf("%w: %d bytes left in the %s file", ErrCheckpointIncomplete, info.Size(), suffix)
		}
	}
	if err := syncFile(path); err != nil {
		return fmt.Errorf("flush database: %w", err)
	}
	if err := SyncDir(filepath.Dir(path)); err != nil {
		return fmt.Errorf("flush database directory: %w", err)
	}
	return nil
}

// checkpointAfterCommitTimeout bounds CheckpointWALAfterCommit.
const checkpointAfterCommitTimeout = 30 * time.Second

// CheckpointWALAfterCommit runs CheckpointWAL after a committed purge. It
// ignores the cancellation of ctx: a sync that was cancelled after it
// applied a purge, or a request whose client went away, must still get the
// erased values out of the WAL. It is bounded by its own short timeout.
func CheckpointWALAfterCommit(ctx context.Context, conn *sql.DB) error {
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkpointAfterCommitTimeout)
	defer cancel()
	return CheckpointWAL(cctx, conn)
}
