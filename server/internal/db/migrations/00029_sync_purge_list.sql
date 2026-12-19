-- Purge list (docs/sync-protocol.md §15.3; ADR 0004, section 2.1).
--
-- Every purge this device applied, so that no purge is applied silently:
-- source ('op' for a purge op of a segment, 'snapshot' for a purge mark
-- taken over from a snapshot), table, primary key, scope, the device that
-- wrote the op or the snapshot, the clock of the purge, and the members the
-- row belonged to just before the purge (JSON list of {"id", "known"}).
-- suspicious = 1 when the row was unknown or none of these members had left
-- the club (exit date on or before the purge's date, or a tombstone); admin
-- devices show such an entry as a security warning. Only ids and clocks are
-- stored, never an erased value. Never synced.

-- +goose Up

CREATE TABLE sync_purge_list (
    id          INTEGER NOT NULL PRIMARY KEY AUTOINCREMENT,
    source      TEXT NOT NULL CHECK (source IN ('op', 'snapshot')),
    tbl         TEXT NOT NULL,
    pk          TEXT NOT NULL,
    scope       TEXT NOT NULL,
    author      TEXT NOT NULL,
    hlc         TEXT NOT NULL,
    row_known   INTEGER NOT NULL,
    members     TEXT NOT NULL,
    suspicious  INTEGER NOT NULL,
    recorded_at TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE UNIQUE INDEX sync_purge_list_entry ON sync_purge_list (source, tbl, pk, author, hlc);

-- +goose Down

DROP TABLE sync_purge_list;
