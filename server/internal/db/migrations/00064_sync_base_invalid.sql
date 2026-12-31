-- Invalid segments found below the snapshot a scope started from
-- (docs/sync-protocol.md §15.1, ADR 0010 section 4, issue #925). Local state only,
-- never synced.
--
-- A snapshot that covers an invalid segment is no base for the replay that proves
-- another one. The device may find such a segment long after it started from the
-- snapshot, and anybody with access to the folder can delete the file again. So the
-- find is kept here: base_hash is the complete-file hash of the snapshot, device_id and
-- seq name the segment. It holds for that snapshot only, also after the scope started
-- from another one, and is judged again whenever all files of the stream can be read.
--
-- These are not void segments (sync_void_runs): a stream passes over those, but ends
-- before an invalid one.

-- +goose Up

CREATE TABLE sync_base_invalid (
    scope     TEXT NOT NULL,
    base_hash TEXT NOT NULL,
    device_id TEXT NOT NULL,
    seq       INTEGER NOT NULL CHECK (seq > 0),
    PRIMARY KEY (scope, base_hash, device_id, seq)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_base_invalid;
