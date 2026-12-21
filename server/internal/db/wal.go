package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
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
func CheckpointWAL(ctx context.Context, conn *sql.DB) error {
	var busy, logFrames, checkpointed int
	if err := conn.QueryRowContext(ctx, `PRAGMA wal_checkpoint(TRUNCATE)`).Scan(&busy, &logFrames, &checkpointed); err != nil {
		return fmt.Errorf("wal checkpoint: %w", err)
	}
	if busy != 0 {
		return fmt.Errorf("%w: %d of %d frames copied", ErrCheckpointIncomplete, checkpointed, logFrames)
	}
	return nil
}
