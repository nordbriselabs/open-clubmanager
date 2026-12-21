-- The completion note of a joining device (docs/sync-protocol.md §6, §20;
-- ADR 0005, sections 3, 5 and 8). Local state only, never synced. All
-- columns are NULL for a device that has not pinned a checkpoint and for rows
-- written before this migration; a device that pinned before it builds its
-- note on the next sync.

-- +goose Up

-- The exact bytes of the signed note ("OCD1"), built once and stored in the
-- same statement that pins the checkpoint. Every write uses these bytes.
ALTER TABLE sync_club ADD COLUMN checkpoint_done BLOB;

-- When the note was recorded as written: exactly its bytes were read back
-- from checkpoints/<device_id>/<checkpoint_id>.done, or after a crash the
-- fixed checkpoint file was already gone. Until then every sync tries again.
ALTER TABLE sync_club ADD COLUMN checkpoint_done_at TEXT;

-- When the fixed checkpoint file was deleted, only after the note was
-- recorded. Until then every sync tries again.
ALTER TABLE sync_club ADD COLUMN checkpoint_deleted_at TEXT;

-- +goose Down

ALTER TABLE sync_club DROP COLUMN checkpoint_deleted_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_done_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_done;
