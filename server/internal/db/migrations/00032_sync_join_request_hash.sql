-- Hash of the own join request (docs/sync-protocol.md §20; ADR 0005,
-- section 5, check 2 and section 8). Local state only, never synced.
--
-- A joining device stores the SHA-256 (32 raw bytes) of the exact request
-- bytes it wrote to requests/<device_id>.json, so it can check the
-- request_hash of its enrollment checkpoint later. NULL for a device that
-- created its club, and for rows written before this migration: a device
-- that joined with an older app has no checkpoint to check.

-- +goose Up

ALTER TABLE sync_club ADD COLUMN join_request_hash BLOB;

-- +goose Down

ALTER TABLE sync_club DROP COLUMN join_request_hash;
