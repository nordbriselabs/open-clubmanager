-- The floors of the pinned enrollment checkpoint and whether they are
-- reached (docs/sync-protocol.md §13.1, §8.4; ADR 0005, sections 6 and 8).
--
-- One row per scope of the pinned checkpoint and stream of another device
-- whose floor, as every check uses it (lowered to the cutoff of a device
-- revoked after the checkpoint), lies beyond sequence 0: a floor at 0 is
-- always reached and has no row. seq and hash are that floor, hash in the
-- "sha256:<b64>" form of the stream positions ("" when the cutoff's hash is
-- unreadable, which is never reached). base_seq is the frontier of the
-- scope's base for the stream when it lies beyond the floor (rule 2: the
-- floor is reached once the segment at seq is gone from the folder or has
-- the floor's hash), NULL otherwise. reached_at is set when the floor is
-- reached and NULL until then; while a scope has a row without it, the scope
-- is incomplete and never reported as converged. The rows follow the pinned
-- checkpoint on every sync; a floor that changes is not reached again until
-- it is checked anew. Never synced; a restore keeps every floor the replaced
-- database had not reached (high-water state, §8.4).

-- +goose Up

CREATE TABLE sync_checkpoint_floors (
    scope      TEXT NOT NULL,
    device_id  TEXT NOT NULL,
    seq        INTEGER NOT NULL CHECK (seq > 0),
    hash       TEXT NOT NULL,
    base_seq   INTEGER,
    reached_at TEXT,
    PRIMARY KEY (scope, device_id)
);

-- +goose Down

DROP TABLE sync_checkpoint_floors;
