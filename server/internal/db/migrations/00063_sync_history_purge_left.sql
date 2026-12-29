-- Final erasures this device has sent (docs/sync-protocol.md §8.3, ADR 0010 section 2,
-- issue #799). Local state only, never synced.
--
-- sync_history.purge_left: for an own final erasure, sync_outbox.purge_left of the entry
-- it was sent from: the versions of the access list this device had accepted and left
-- when the person confirmed it. If its segment turns out void, all others left count,
-- also one left before the erasure is taken back. NULL for all other changes, for an
-- erasure sent before this migration and for one read back from its file: then every
-- version left counts, so at worst the erasure has to be confirmed once more.

-- +goose Up

ALTER TABLE sync_history ADD COLUMN purge_left TEXT;

-- +goose Down

ALTER TABLE sync_history DROP COLUMN purge_left;
