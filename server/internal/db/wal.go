package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
