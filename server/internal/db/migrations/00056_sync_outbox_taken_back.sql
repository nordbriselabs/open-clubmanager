-- Changes in sync_outbox that were taken back from a void segment of this
-- device (docs/sync-protocol.md §8.3, ADR 0010 section 2, issue #514). Local
-- state only, never synced.
--
-- sync_outbox.taken_back:
--   0  made here and not sent, as far as this database knows
--   1  sent before; a void own segment still holds all of it
--   2  like 1, but a final erasure took columns of it. If the erasure stops
--      counting, a rebuild completes the change from that segment.
--   3  like 2, with no column left. The entry holds table, key and clock only.
--      It is no change to send, and nothing counts it as one.
--
-- sync_outbox.taken_from: the seq of that segment, for 1 to 3. The change may be
-- in a later one too, but without the columns the erasure took.
--
-- Whether a waiting change was taken back before this migration is not known.
-- Streams with void segments and waiting changes are therefore settled once
-- more, which marks these.

-- +goose Up

ALTER TABLE sync_outbox ADD COLUMN taken_back INTEGER NOT NULL DEFAULT 0 CHECK (taken_back IN (0, 1, 2, 3));
ALTER TABLE sync_outbox ADD COLUMN taken_from INTEGER;
UPDATE sync_streams SET own_checked = 0
WHERE own_checked = 1
  AND EXISTS (SELECT 1 FROM sync_void_runs v WHERE v.device_id = sync_streams.device_id AND v.scope = sync_streams.scope)
  AND EXISTS (SELECT 1 FROM sync_outbox o WHERE o.scope = sync_streams.scope);

-- +goose Down

DELETE FROM sync_outbox WHERE taken_back = 3;
ALTER TABLE sync_outbox DROP COLUMN taken_from;
ALTER TABLE sync_outbox DROP COLUMN taken_back;
