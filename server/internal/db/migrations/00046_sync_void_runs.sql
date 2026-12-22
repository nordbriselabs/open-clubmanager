-- Segments without authority (docs/sync-protocol.md §13.2, ADR 0010). Local
-- state only, never synced.
--
-- A void segment is validly signed and chained, but does not count: its
-- device had no right to write the scope, or named another epoch or key than
-- the access list does. It is passed over and never applied. Each row is one
-- run of void segments without a segment that counts between them:
-- first_seq to last_seq, prev_hash the hash of the segment before the run
-- ('' at the start of the stream), last_hash that of its last segment.
--
-- sync_streams.seq stays at the last segment that counts for streams of other
-- devices. For this device's own streams it is the last segment written; if a
-- run ends there, the position that counts is first_seq - 1 with prev_hash.
--
-- causes lists the distinct reasons with the ACL version and epoch named, as
-- JSON, never contents. chain_broken is 1 if the device signed a segment
-- after the run that names another predecessor. warning is 0 only if the run
-- is explained by a version of the access list the root key decided against,
-- or its device is revoked.

-- +goose Up

CREATE TABLE sync_void_runs (
    device_id    TEXT NOT NULL,
    scope        TEXT NOT NULL,
    first_seq    INTEGER NOT NULL CHECK (first_seq > 0),
    last_seq     INTEGER NOT NULL CHECK (last_seq >= first_seq),
    prev_hash    TEXT NOT NULL DEFAULT '',
    last_hash    TEXT NOT NULL,
    causes       TEXT NOT NULL,
    chain_broken INTEGER NOT NULL DEFAULT 0 CHECK (chain_broken IN (0, 1)),
    warning      INTEGER NOT NULL DEFAULT 1 CHECK (warning IN (0, 1)),
    PRIMARY KEY (device_id, scope, first_seq)
) WITHOUT ROWID;

-- Earlier versions quarantined a stream at such a segment. Every quarantine
-- is checked once more: the failures stay counted, so a segment that is still
-- invalid stops the stream again at the first attempt. A quarantine for a fork
-- that the stream's own device proved with its signature stays.
UPDATE sync_streams SET status = 'waiting' WHERE status = 'quarantined'
    AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors f WHERE f.device_id = sync_streams.device_id AND f.scope = sync_streams.scope
        AND (f.fork_seen_at IS NOT NULL OR f.base_fork_seq IS NOT NULL));

-- +goose Down

DROP TABLE sync_void_runs;
