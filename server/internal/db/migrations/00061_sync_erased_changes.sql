-- What an own final erasure that was never sent took from changes that were not sent
-- either (docs/sync-protocol.md §8.3, ADR 0010 section 2, issue #829). Local state
-- only, never synced.
--
-- sync_undone_purges.sent: 0 if the erasure was never in a segment of this device, so
-- the values it took reach nobody any more. 1 if it was in one, a void one as a rule:
-- the values come back then. NULL if that is not known, as for every erasure of another
-- device and all entries from before this migration.
--
-- sync_erased_changes: the own changes of the row that had not gone out under the
-- selected access list when the erasure hlc = purge_hlc was made. They are sent only
-- without the columns it took, wherever they come from later: the history, a void
-- segment or the outbox of a backup. An entry holds only while its erasure is in
-- sync_undone_purges and was not sent. Keys and clocks only, never a value.

-- +goose Up

ALTER TABLE sync_undone_purges ADD COLUMN sent INTEGER CHECK (sent IN (0, 1));

CREATE TABLE sync_erased_changes (
    tbl       TEXT NOT NULL,
    pk        TEXT NOT NULL,
    purge_hlc TEXT NOT NULL,
    hlc       TEXT NOT NULL,
    PRIMARY KEY (tbl, pk, purge_hlc, hlc)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_erased_changes;
ALTER TABLE sync_undone_purges DROP COLUMN sent;
