-- Scope keys a restore found no room for (docs/sync-protocol.md §8.4 and §9,
-- ADR 0009 section 5, issue #771). Local state only, never synced.
--
-- After a fork of the access list the replaced database and the backup can hold
-- different keys of the same epoch, and sync_keys and sync_key_drafts have room
-- for one each. The replaced database's key takes that place; the one of the
-- backup is kept here, since this device's own segments may need it. wrapped is
-- encrypted for this device, like there. draft is 1 for a key that comes from
-- sync_key_drafts: it goes if the device never had a right to read it.

-- +goose Up

CREATE TABLE sync_spare_keys (
    scope    TEXT NOT NULL,
    epoch    INTEGER NOT NULL,
    wrapped  BLOB NOT NULL,
    draft    INTEGER NOT NULL DEFAULT 0 CHECK (draft IN (0, 1)),
    PRIMARY KEY (scope, epoch, wrapped)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_spare_keys;
