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

-- +goose Down

DROP TABLE sync_acl_branches;
