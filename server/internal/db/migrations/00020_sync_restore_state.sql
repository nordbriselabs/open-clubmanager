-- Sync state across database restores (docs/sync-protocol.md §8.4, §20).
--
-- Restoring a database backup replaces the whole database, the sync state
-- included. Before the restored database is switched in, the high-water marks
-- of the current one are carried over (accepted ACL chain, own stream
-- positions and pending uploads, used invites, scope keys, HLC). Where that
-- cannot be done safely, sync stays blocked for the restored club until a
-- database it can be checked against is restored. None of this is ever synced.

-- +goose Up

-- Why sync is blocked after a restore (e.g. 'other_club'); NULL: not blocked.
-- A blocked device neither reads from nor writes to the storage location.
ALTER TABLE sync_club ADD COLUMN restore_blocked TEXT;

-- High-water marks of a replaced database that could not be applied to the
-- restored one (JSON), so that a later restore can still be checked against
-- them. Only marks of a database that was in use on this device are stored,
-- never marks that came with a backup; invites only with id and used state.
-- Exactly one row once set.
CREATE TABLE sync_restore_marks (
    id          INTEGER NOT NULL PRIMARY KEY CHECK (id = 1),
    marks       TEXT NOT NULL,
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- +goose Down

DROP TABLE sync_restore_marks;
ALTER TABLE sync_club DROP COLUMN restore_blocked;
