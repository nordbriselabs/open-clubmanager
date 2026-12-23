-- The epoch an attempt to start a new one was made under (docs/sync-protocol.md
-- §9, ADR 0011 section 2). Local state only, never synced.
--
-- sync_key_files.base is the key_checks entry of the current epoch of the scope
-- in the ACL version the attempt follows. An aborted attempt is used again only
-- while that epoch is still the current one: its key may be known to a device
-- that gained rights since, so it must not become the key of a later epoch.
--
-- Rows from before this migration stay as they are, without a base. Their
-- attempts are never used again; the next change takes a new key.

-- +goose Up

ALTER TABLE sync_key_files ADD COLUMN base TEXT;

-- +goose Down

ALTER TABLE sync_key_files DROP COLUMN base;
