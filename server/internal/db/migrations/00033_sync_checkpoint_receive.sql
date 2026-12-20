-- Receiving the enrollment checkpoint on a joining device
-- (docs/sync-protocol.md §20; ADR 0005, sections 4, 5, 7 and 8).
-- Local state only, never synced. All columns are NULL (count 0) for a
-- device that created its club and for rows written before this migration.

-- +goose Up

-- When the device first saw itself `active` in an ACL version; the 14 days
-- it waits for a checkpoint file count from here.
ALTER TABLE sync_club ADD COLUMN join_active_seen_at TEXT;

-- The fixed checkpoint file: its path, the SHA-256 of its exact ciphertext
-- (32 bytes), its decrypted plaintext, the receipt of the ciphertext and
-- when it was fixed. Written together in one transaction; once set, no other
-- file is checked for this join.
ALTER TABLE sync_club ADD COLUMN checkpoint_path TEXT;
ALTER TABLE sync_club ADD COLUMN checkpoint_file_hash BLOB;
ALTER TABLE sync_club ADD COLUMN checkpoint_plaintext BLOB;
ALTER TABLE sync_club ADD COLUMN checkpoint_receipt TEXT;
ALTER TABLE sync_club ADD COLUMN checkpoint_fixed_at TEXT;

-- Re-reads of a file that failed the size, decryption or framing check
-- before anything was fixed: its path, the number of failed reads and when
-- to read it again.
ALTER TABLE sync_club ADD COLUMN checkpoint_reread_path TEXT;
ALTER TABLE sync_club ADD COLUMN checkpoint_reread_count INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_club ADD COLUMN checkpoint_reread_at TEXT;

-- Why the join failed (e.g. 'several_files'); NULL while it has not.
ALTER TABLE sync_club ADD COLUMN join_failed TEXT;

-- +goose Down

ALTER TABLE sync_club DROP COLUMN join_failed;
ALTER TABLE sync_club DROP COLUMN checkpoint_reread_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_reread_count;
ALTER TABLE sync_club DROP COLUMN checkpoint_reread_path;
ALTER TABLE sync_club DROP COLUMN checkpoint_fixed_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_receipt;
ALTER TABLE sync_club DROP COLUMN checkpoint_plaintext;
ALTER TABLE sync_club DROP COLUMN checkpoint_file_hash;
ALTER TABLE sync_club DROP COLUMN checkpoint_path;
ALTER TABLE sync_club DROP COLUMN join_active_seen_at;
