-- ACL versions outside the accepted chain (docs/sync-protocol.md §8.3, §8.4,
-- §20). Local state only, never synced.
--
-- A fork of the access list is only visible while both files lie in the
-- folder, which anyone with access to it can change. The competing versions
-- of an undecided fork are therefore kept here, so that the device stays
-- stopped until the root key decides. left_at is set on versions this device
-- had accepted and left because a root-signed version chose another branch:
-- the old pin, kept for a later check. Rows are never deleted while the
-- device belongs to the club.

-- +goose Up

CREATE TABLE sync_acl_branches (
    hash    TEXT NOT NULL PRIMARY KEY,
    version INTEGER NOT NULL,
    body    BLOB NOT NULL,
    sig     BLOB NOT NULL,
    seen_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    left_at TEXT
);

-- The exact key files this device wrote or is about to write for a new
-- current epoch of a scope, until an ACL version with that key is accepted
-- (§9, ADR 0009). An ACL version is only published while the files in the
-- folder hold exactly these bytes, also when an aborted attempt is repeated.
-- They are the same age-encrypted texts as in the folder.
CREATE TABLE sync_key_files (
    scope     TEXT NOT NULL,
    epoch     INTEGER NOT NULL,
    recipient TEXT NOT NULL,
    wrapped   BLOB NOT NULL,
    PRIMARY KEY (scope, epoch, recipient)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_key_files;

DROP TABLE sync_acl_branches;
