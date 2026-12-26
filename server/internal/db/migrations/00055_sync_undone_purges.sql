-- Final erasures that do not count (docs/sync-protocol.md §8.3, ADR 0010
-- section 2, issue #514). Local state only, never synced.
--
-- One row per row of a synced table this device had erased for good on a branch
-- of the access list the root key decided against, and whose values are back
-- since, except those of changes not sent before the erasure. They are not erased
-- again by themselves: the sync status names the row, so that the deletion can be
-- repeated. own is 1 if it was made on this device, which is no admin device any
-- more.
--
-- It holds table, key and data scope only, never a value. An entry is not shown
-- while the row is erased or missing, or its scope may not be read.

-- +goose Up

CREATE TABLE sync_undone_purges (
    tbl      TEXT NOT NULL,
    pk       TEXT NOT NULL,
    scope    TEXT NOT NULL,
    own      INTEGER NOT NULL DEFAULT 0 CHECK (own IN (0, 1)),
    noted_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (tbl, pk)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_undone_purges;
