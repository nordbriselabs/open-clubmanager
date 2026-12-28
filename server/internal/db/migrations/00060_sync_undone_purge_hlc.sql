-- Which own final erasure was noted as one that does not count
-- (docs/sync-protocol.md §8.3, ADR 0010 section 2, issue #788). Local state only,
-- never synced.
--
-- sync_undone_purges.hlc: the clock of the erasure, which names it. A backup may
-- bring back an erasure that was noted since, in its history or its outbox. It is
-- never sent without a new confirmation, and a later erasure of the same row is
-- another one. So there is one row per erasure now, not per row erased.
--
-- '' if it is not known which erasure it was. That is so for every erasure of
-- another device (own = 0), which holds nothing back, and for all entries from before
-- this migration. With own = 1 such an entry stands for each own erasure of the row
-- that a void segment or the outbox of a backup brings back.
--
-- The primary key changes, so the table is made anew. Every entry is copied.

-- +goose Up

CREATE TABLE sync_undone_purges_new (
    tbl      TEXT NOT NULL,
    pk       TEXT NOT NULL,
    hlc      TEXT NOT NULL DEFAULT '',
    scope    TEXT NOT NULL,
    own      INTEGER NOT NULL DEFAULT 0 CHECK (own IN (0, 1)),
    noted_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (tbl, pk, hlc)
) WITHOUT ROWID;
INSERT INTO sync_undone_purges_new (tbl, pk, scope, own, noted_at)
    SELECT tbl, pk, scope, own, noted_at FROM sync_undone_purges;
DROP TABLE sync_undone_purges;
ALTER TABLE sync_undone_purges_new RENAME TO sync_undone_purges;

-- +goose Down

CREATE TABLE sync_undone_purges_old (
    tbl      TEXT NOT NULL,
    pk       TEXT NOT NULL,
    scope    TEXT NOT NULL,
    own      INTEGER NOT NULL DEFAULT 0 CHECK (own IN (0, 1)),
    noted_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    PRIMARY KEY (tbl, pk)
) WITHOUT ROWID;
INSERT INTO sync_undone_purges_old (tbl, pk, scope, own, noted_at)
    SELECT tbl, pk, MIN(scope), MAX(own), MIN(noted_at) FROM sync_undone_purges GROUP BY tbl, pk;
DROP TABLE sync_undone_purges;
ALTER TABLE sync_undone_purges_old RENAME TO sync_undone_purges;
