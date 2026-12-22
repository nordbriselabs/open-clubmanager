-- What a device knows about snapshots that cover void segments
-- (docs/sync-protocol.md §15.1, ADR 0010 section 4). Local state only, never
-- synced.
--
-- sync_own_snapshots holds the snapshots this device wrote from state it
-- derived itself, by path and complete-file hash: it uses them without a
-- replay. It is emptied when the device leaves a branch of the access list
-- and on a restore. A snapshot written before this migration is not in it and
-- needs the replay as before.
--
-- sync_scopes.accepted says how this device came to use the snapshot the
-- scope started from:
--   'accepted'  it passed every check, and no void segment it covers was known
--   'proven'    a replay yielded exactly its state
--   'own'       it is one of sync_own_snapshots
--   'unproven'  only the approving device vouches for it (on joining)
-- NULL is not known: a base from before this migration, from before the
-- device last left a branch, or from before a restore.
--
-- assumed, in both tables, holds as JSON (device id to seq) up to which
-- positions the state rests on a snapshot this device neither derived nor
-- proved itself. A void segment that becomes known there later may have
-- effects in it. For a base accepted without a proof these are all positions
-- it covers. NULL is not known.

-- +goose Up

CREATE TABLE sync_own_snapshots (
    path    TEXT NOT NULL PRIMARY KEY,
    scope   TEXT NOT NULL,
    hash    TEXT NOT NULL,
    assumed TEXT
) WITHOUT ROWID;

ALTER TABLE sync_scopes ADD COLUMN accepted TEXT CHECK (accepted IN ('accepted', 'proven', 'own', 'unproven'));

ALTER TABLE sync_scopes ADD COLUMN assumed TEXT;

-- +goose Down

ALTER TABLE sync_scopes DROP COLUMN assumed;

ALTER TABLE sync_scopes DROP COLUMN accepted;

DROP TABLE sync_own_snapshots;
