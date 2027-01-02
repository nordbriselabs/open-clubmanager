-- The access list an invalid segment below a base was found under (ADR 0015 section 6,
-- issue #996). Local state only, never synced.
--
-- While the file of such a segment is missing, the device takes nothing above it. Whether
-- a segment is invalid can depend on the access list. So sync_base_invalid now also names
-- the version it was found under (acl_head, its hash). For that rule a row counts only
-- while the version is on the accepted chain. Otherwise one found on a branch that lost
-- would hold changes back for good if the file never comes back. The rules for the base
-- itself (docs/sync-protocol.md §15.1) go by every row, as before.
--
-- acl_head is part of the key, so the same segment can be found again under another
-- version. Rows from before get the present version: all were found under it or an earlier
-- one, or on a branch the device left before this migration. '' means not known, and such
-- a row always counts. The rows are copied before the old table goes.

-- +goose Up

CREATE TABLE sync_base_invalid_new (
    scope     TEXT NOT NULL,
    base_hash TEXT NOT NULL,
    device_id TEXT NOT NULL,
    seq       INTEGER NOT NULL CHECK (seq > 0),
    acl_head  TEXT NOT NULL DEFAULT '',
    PRIMARY KEY (scope, base_hash, device_id, seq, acl_head)
) WITHOUT ROWID;

INSERT INTO sync_base_invalid_new (scope, base_hash, device_id, seq, acl_head)
    SELECT DISTINCT scope, base_hash, device_id, seq, COALESCE((SELECT acl_hash FROM sync_club WHERE id = 1), '') FROM sync_base_invalid;

DROP TABLE sync_base_invalid;

ALTER TABLE sync_base_invalid_new RENAME TO sync_base_invalid;

-- +goose Down

CREATE TABLE sync_base_invalid_old (
    scope     TEXT NOT NULL,
    base_hash TEXT NOT NULL,
    device_id TEXT NOT NULL,
    seq       INTEGER NOT NULL CHECK (seq > 0),
    PRIMARY KEY (scope, base_hash, device_id, seq)
) WITHOUT ROWID;

INSERT INTO sync_base_invalid_old (scope, base_hash, device_id, seq)
    SELECT DISTINCT scope, base_hash, device_id, seq FROM sync_base_invalid;

DROP TABLE sync_base_invalid;

ALTER TABLE sync_base_invalid_old RENAME TO sync_base_invalid;
