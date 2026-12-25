-- Settling this device's own streams after a lost branch of the access list
-- (docs/sync-protocol.md §8.3, ADR 0010 section 2, issue #514). Local state
-- only, never synced.
--
-- sync_streams.own_checked = 1 now says more than that the segments of an own
-- stream were checked: the changes of those that are void are back in
-- sync_outbox and gone from sync_history, and the ones that count have the
-- clock epoch every other device gives them. No stream was settled like this
-- before, so every own stream is checked once more.
--
-- sync_streams.settled_seq tells for an own stream up to which segment that
-- happened in this database: a void segment up to there without changes in
-- sync_history was dealt with, and nothing of it is missing. It says something
-- about the data of this database, not about files, so a restore does not take
-- it over from the replaced one. It is never lowered.

-- +goose Up

ALTER TABLE sync_streams ADD COLUMN settled_seq INTEGER NOT NULL DEFAULT 0 CHECK (settled_seq >= 0);
UPDATE sync_streams SET own_checked = 0 WHERE own_checked = 1;

-- +goose Down

ALTER TABLE sync_streams DROP COLUMN settled_seq;
