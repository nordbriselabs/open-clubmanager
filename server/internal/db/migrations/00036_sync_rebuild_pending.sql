-- Scopes whose rebuild after a revocation is still pending
-- (docs/sync-protocol.md §17.4; ADR 0005, section 6).
--
-- A row is written when a revocation invalidated segments this device had
-- applied and the rebuild could not be done (no snapshot meets the rules).
-- While it exists, the scope is incomplete: it is never reported as
-- converged, pull applies no segments of it incrementally, and every sync
-- tries the rebuild again. The row is removed in the transaction of the
-- rebuild that succeeds.
--
-- device_id is the revoked device whose stream invalidated the scope,
-- cause_scope the scope of that stream (the scope itself, or members.core,
-- whose rebuild rebuilds every scope), and cutoff_seq/cutoff_hash its cutoff
-- there (NULL when the ACL sets none for that scope). reason is the reason of
-- the last failed attempt (a ScopeStart reason of the sync engine) and
-- security_warning whether that attempt found a deviation honest devices and
-- folders never produce (a fork). Never synced; a restore keeps the rows of
-- the replaced database (high-water state, §8.4).

-- +goose Up

CREATE TABLE sync_rebuild_pending (
    scope            TEXT NOT NULL PRIMARY KEY,
    device_id        TEXT NOT NULL,
    cause_scope      TEXT NOT NULL,
    cutoff_seq       INTEGER,
    cutoff_hash      TEXT,
    reason           TEXT NOT NULL,
    security_warning INTEGER NOT NULL DEFAULT 0 CHECK (security_warning IN (0, 1)),
    since            TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at       TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- +goose Down

DROP TABLE sync_rebuild_pending;
