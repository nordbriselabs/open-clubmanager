-- The ACL version an attempt to start a new epoch was made on
-- (docs/sync-protocol.md §9, ADR 0009 section 5, issue #765). Local state only,
-- never synced.
--
-- base_acl_version and base_acl_hash are the number and the hash of the version
-- the attempt follows. The version the attempt was for may have been published
-- right before a crash and be gone from the folder. A device that could read the
-- scope in the version before it, but has no file of the attempt, may be the one
-- it removed: then the key of the attempt must not become a current one.
--
-- Rows from before this migration stay as they are, without a version. Their
-- attempts are never used again; the next change takes a new key.

-- +goose Up

ALTER TABLE sync_key_files ADD COLUMN base_acl_version INTEGER;
ALTER TABLE sync_key_files ADD COLUMN base_acl_hash TEXT;

-- +goose Down

ALTER TABLE sync_key_files DROP COLUMN base_acl_hash;
ALTER TABLE sync_key_files DROP COLUMN base_acl_version;
