-- Final erasures that wait in sync_outbox (docs/sync-protocol.md §8.3, ADR 0010
-- section 2, issue #746). Local state only, never synced.
--
-- sync_outbox.purge_acl: the hash of the access list this device had accepted
-- when the erasure was confirmed, or when it was taken back from a void segment.
-- Only while this device was an admin in every version since does the erasure go
-- out. NULL for all other changes, and for an erasure that waited before this
-- migration: then every version that lists the device decides.
--
-- sync_outbox.purge_left: the versions this device had accepted and left by then,
-- a JSON object of hash to sync_acl_branches.left_at. These do not count, however
-- the clock of the device was set. NULL like purge_acl: then all of them count.

-- +goose Up

ALTER TABLE sync_outbox ADD COLUMN purge_acl TEXT;
ALTER TABLE sync_outbox ADD COLUMN purge_left TEXT;

-- +goose Down

ALTER TABLE sync_outbox DROP COLUMN purge_left;
ALTER TABLE sync_outbox DROP COLUMN purge_acl;
