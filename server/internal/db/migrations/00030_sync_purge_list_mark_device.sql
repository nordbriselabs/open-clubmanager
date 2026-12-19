-- Purge list: device id of the purge's clock (docs/sync-protocol.md §15.3;
-- ADR 0004, section 2.1, "Purge marks taken over from a snapshot").
--
-- An entry of source 'snapshot' names two devices: author is the device that
-- wrote the snapshot, purge_device the device id in the clock of the purge
-- mark (the device the snapshot claims wrote the purge). For source 'op' both
-- are the writer of the purge op; existing entries are filled from author.
-- Never synced.

-- +goose Up

ALTER TABLE sync_purge_list ADD COLUMN purge_device TEXT NOT NULL DEFAULT '';
UPDATE sync_purge_list SET purge_device = author WHERE source = 'op';

-- +goose Down

ALTER TABLE sync_purge_list DROP COLUMN purge_device;
