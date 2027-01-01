-- The HLC from which on this device's own snapshots of a scope count
-- (docs/sync-protocol.md §8.4, "Corrected snapshot", issue #687). Local state
-- only, never synced.
--
-- After reading own changes back the device writes one corrected snapshot and
-- clears sync_streams.snapshot_owed (migration 52). The incomplete one from
-- before stays in the folder. If the corrected one vanishes, or is no longer
-- valid or checkable, the incomplete one would be the newest usable one again.
--
-- sync_streams.snapshot_floor is the HLC of the corrected snapshot of a stream of
-- this device. It is set in the transaction that queues that snapshot and clears
-- snapshot_owed, and never falls: a restore keeps the higher one of both
-- databases. Snapshots of this device with an earlier HLC are then passed over.
-- It is empty as long as none was owed, and then all of them count. Streams from
-- before this migration start empty: no released version wrote a corrected
-- snapshot without storing its HLC.

-- +goose Up

ALTER TABLE sync_streams ADD COLUMN snapshot_floor TEXT NOT NULL DEFAULT '';

-- +goose Down

ALTER TABLE sync_streams DROP COLUMN snapshot_floor;
