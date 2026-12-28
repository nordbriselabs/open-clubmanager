-- Own segments read back before their stream was settled (docs/sync-protocol.md §8.3,
-- "Own purges the history lacks", issue #789). Local state only, never synced.
--
-- After a restore this device reads an own segment that counts and holds a final erasure
-- back before it settles the stream. The segment may also hold the rest of a change
-- whose other values the person had erased. A note of such an erasure from before
-- migration 61 does not tell which change that was. What tells it is that the restored
-- history lacks the segment with the rest, and that must not be forgotten if settling
-- comes only later.
--
-- sync_history.read_early is 1 for the entries of such a segment until the stream is
-- settled. It says something about the entries of this database: a restore does not take
-- it over from the replaced one, and a backup brings its own along with its entries.

-- +goose Up

ALTER TABLE sync_history ADD COLUMN read_early INTEGER NOT NULL DEFAULT 0 CHECK (read_early IN (0, 1));

-- +goose Down

ALTER TABLE sync_history DROP COLUMN read_early;
