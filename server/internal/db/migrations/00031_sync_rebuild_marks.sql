-- Purge marks compared after a rebuild from a snapshot (docs/sync-protocol.md
-- §15.1, §15.3; ADR 0004, section 2.1, "Purge marks taken over from a
-- snapshot", point "Rebuild and return").
--
-- sync_rebuild_marks is the copy a device writes, per scope, before a
-- rebuild resets anything: its own ["*"] purge marks of the scope (JSON list
-- of {"t", "pk", "e", "h", "d"}: table, primary key and the mark's clock) and
-- its last verified state (clock epoch and HLC of the newest op of the scope
-- in sync_history that it verified, see docs/sync-protocol.md §15.1; NULL
-- when there is none). After taking over the snapshot
-- the device compares the snapshot's marks with this copy, never with the
-- rebuilt state, and removes the copy. Tables, keys and clocks only, never an
-- erased value. Never synced.
--
-- sync_purge_list gets the result for entries of source 'snapshot':
-- not_received = 1 when a rebuild found the mark missing from the copy (or
-- the copy missing or unreadable), and clock_vs_verified whether the mark's
-- clock is 'newer' or 'older' than the last verified state, 'unknown' when
-- that state is not known, '' otherwise. Existing entries keep 0 and ''.

-- +goose Up

CREATE TABLE sync_rebuild_marks (
    scope          TEXT NOT NULL PRIMARY KEY,
    verified_epoch INTEGER,
    verified_hlc   TEXT,
    marks          TEXT NOT NULL,
    recorded_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

ALTER TABLE sync_purge_list ADD COLUMN not_received INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_purge_list ADD COLUMN clock_vs_verified TEXT NOT NULL DEFAULT ''
    CHECK (clock_vs_verified IN ('', 'newer', 'older', 'unknown'));

-- +goose Down

ALTER TABLE sync_purge_list DROP COLUMN clock_vs_verified;
ALTER TABLE sync_purge_list DROP COLUMN not_received;
DROP TABLE sync_rebuild_marks;
