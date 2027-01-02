-- Whether the device looked for changes its state of a scope lacks below its positions
-- (ADR 0015 section 6, issue #996). Local state only, never synced.
--
-- A device that started from a snapshot that lacks changes lacks them too, while its
-- positions say that it has them. So it looks once for the segments below its positions
-- that it did not apply itself, and applies what is missing.
--
-- filled_acl is the hash of the version of the access list under which it did that, or ''
-- if it still has to. It counts while that version is on the accepted chain. fill_gap is
-- 1 if a file, a key or a version was missing then, so that it has to look again.
--
-- This says something about the data, not about a file. A rebuild deletes the row of the
-- scope, and a restore and a switch of the database empty filled_acl, whatever the backup
-- says. The update leaves it empty, so every scope is looked at once.

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN filled_acl TEXT NOT NULL DEFAULT '';

ALTER TABLE sync_scopes ADD COLUMN fill_gap INTEGER NOT NULL DEFAULT 0 CHECK (fill_gap IN (0, 1));

-- +goose Down

ALTER TABLE sync_scopes DROP COLUMN fill_gap;

ALTER TABLE sync_scopes DROP COLUMN filled_acl;
