-- The scopes whose state is too large for a snapshot (docs/sync-protocol.md §11.2, §15.1,
-- issue #533). Local state only, never synced.
--
-- To find that out, a device has to read and compress the whole state. So it notes when it
-- tried (oversize_at, UTC), how many segments of the scope it had accepted then
-- (oversize_segments) and how many rows were erased for good (oversize_purges). It tries
-- again once that changed enough or some days passed, and not on every sync.
--
-- NULL in oversize_at: not known to be too large. It never stands for a snapshot that was
-- written. A rebuild deletes the row of the scope, and the next sync tries again. The
-- update leaves it empty, so a scope that is due is tried once.

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN oversize_at TEXT;

ALTER TABLE sync_scopes ADD COLUMN oversize_segments INTEGER NOT NULL DEFAULT 0 CHECK (oversize_segments >= 0);

ALTER TABLE sync_scopes ADD COLUMN oversize_purges INTEGER NOT NULL DEFAULT 0 CHECK (oversize_purges >= 0);

-- +goose Down

ALTER TABLE sync_scopes DROP COLUMN oversize_purges;

ALTER TABLE sync_scopes DROP COLUMN oversize_segments;

ALTER TABLE sync_scopes DROP COLUMN oversize_at;
