-- A snapshot this device owes after it read own changes back
-- (docs/sync-protocol.md §8.4, "Reading own segments back", issue #523). Local
-- state only, never synced.
--
-- After a restore the positions of the device's own streams are those of the
-- replaced database, while the restored data lacks the changes of the segments
-- in between. App versions before the read-back could then write a snapshot
-- that names these positions without the changes. Reading them back changes the
-- state, not the positions, so nothing else would tell the device to write
-- another one.
--
-- sync_streams.snapshot_owed is set on a stream of this device in the
-- transaction that applies a segment read back, and cleared in the one that
-- queues the next snapshot of the scope this device writes; while that file
-- waits in sync_uploads, it stands for the debt. A restore keeps it from both
-- databases. Streams from before this migration owe nothing: whether
-- one of them was read back is not known, and no released version did that.

-- +goose Up

ALTER TABLE sync_streams ADD COLUMN snapshot_owed INTEGER NOT NULL DEFAULT 0 CHECK (snapshot_owed IN (0, 1));

-- +goose Down

ALTER TABLE sync_streams DROP COLUMN snapshot_owed;
