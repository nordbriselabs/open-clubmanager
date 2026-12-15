-- Duplicate detection of the CAMT.053 import: the key of the statement entry
-- each imported transaction came from.

-- +goose Up

-- Device-local (db.LocalTables), not synced: on a device that may write bank
-- data the key is derived from the payer's IBAN (scope members.bank), which
-- must not reach devices that only hold the finance scope, and a local table
-- needs no change of the sync schema. On a device without that permission the
-- key is computed without the IBAN. import_key is a SHA-256 hex digest (see
-- handlers.camt053ImportKey); the same key may occur on several transactions,
-- e.g. two identical transfers on one day. Existing transactions get no row
-- and stay unchanged.
--
-- No foreign key on transaction_id: the sync engine rebuilds synced tables by
-- deleting and reinserting their rows with the same ids, which a cascade
-- would turn into the silent loss of all keys, and ClearSyncedData defers the
-- foreign key checks. Keys of deleted transactions are removed by
-- DeleteTransaction, ResetFinance and ClearSyncedData; the import counts only
-- keys of live transactions, so a key left behind otherwise has no effect.
CREATE TABLE finance_import_keys (
    transaction_id  TEXT NOT NULL PRIMARY KEY,
    import_key      TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);
CREATE INDEX finance_import_keys_key ON finance_import_keys (import_key);

-- +goose Down

DROP TABLE finance_import_keys;
