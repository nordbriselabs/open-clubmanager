-- A fork between the pinned snapshot and the stream after it
-- (docs/sync-protocol.md §13.1, §8.4; ADR 0005, sections 7 and 8).
--
-- base_fork_seq is set when the segment right after the pinned snapshot's
-- frontier of a stream, signed by the stream's device, names another hash in
-- prev than the snapshot's header, while the floor of that stream lies beyond
-- the header (the pinning admin was further on another branch).
-- base_fork_author is the pinned snapshot's author, whom the security warning
-- names. While base_fork_seq is set, the floor is never reached, by any rule,
-- and every sync warns again, also once the file is gone. A floor lowered to
-- a revocation's cutoff below base_fork_seq drops the finding. Never synced;
-- a restore carries it over with its floor (high-water state, §8.4).

-- +goose Up

ALTER TABLE sync_checkpoint_floors ADD COLUMN base_fork_author TEXT;
ALTER TABLE sync_checkpoint_floors ADD COLUMN base_fork_seq INTEGER
    CHECK (base_fork_seq IS NULL OR (base_fork_seq > 0 AND base_fork_author IS NOT NULL AND reached_at IS NULL));

-- +goose Down

ALTER TABLE sync_checkpoint_floors DROP COLUMN base_fork_seq;
ALTER TABLE sync_checkpoint_floors DROP COLUMN base_fork_author;
