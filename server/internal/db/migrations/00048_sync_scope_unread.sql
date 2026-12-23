-- Whether this device has read a scope at least once since it loaded the
-- starting state (docs/sync-protocol.md §17.4, "Warning before a loss").
-- Local state only, never synced.
--
-- unread is set with the snapshot a scope starts from, on joining and when it
-- is rebuilt, and cleared when a sync has gone through all streams of the scope
-- after that. If the sync stops in between, the streams may stand behind what
-- the folder holds although nothing shows it: a cutoff taken from them could
-- discard changes, so the app asks before it removes a device.
--
-- Scopes from before this migration count as read: whether a sync was
-- interrupted earlier is not known.

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN unread INTEGER NOT NULL DEFAULT 0 CHECK (unread IN (0, 1));

-- +goose Down

ALTER TABLE sync_scopes DROP COLUMN unread;
