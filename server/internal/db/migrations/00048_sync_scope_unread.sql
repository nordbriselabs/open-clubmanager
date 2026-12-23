-- What a device knows about the positions it takes a cutoff from when it
-- removes another device (docs/sync-protocol.md §17.4, "Warning when the
-- position is not known"). Local state only, never synced.
--
-- sync_scopes.unread is set with the snapshot a scope starts from, on joining
-- and when it is rebuilt, and when the device may no longer read the scope. It
-- is cleared when a sync has gone through all streams of the scope after that.
-- If the sync stops in between, the streams may stand behind what the folder
-- holds although nothing shows it: a cutoff taken from them could discard
-- changes, so the app asks before it removes a device. Scopes from before this
-- migration count as read: whether a sync was interrupted earlier is not known.
--
-- sync_streams.signed_fault is 1 for a quarantined stream if a segment validly
-- signed by its own device stopped it. Otherwise the file may just have
-- arrived in part, and the stream may go on: then the app asks as well. A
-- quarantine from before this migration counts as one of these.

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN unread INTEGER NOT NULL DEFAULT 0 CHECK (unread IN (0, 1));

ALTER TABLE sync_streams ADD COLUMN signed_fault INTEGER NOT NULL DEFAULT 0 CHECK (signed_fault IN (0, 1));

-- +goose Down

ALTER TABLE sync_streams DROP COLUMN signed_fault;

ALTER TABLE sync_scopes DROP COLUMN unread;
