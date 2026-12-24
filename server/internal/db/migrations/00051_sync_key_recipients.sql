-- Who may have a scope key (docs/sync-protocol.md §9, ADR 0012 section 2).
-- Local state only, never synced.
--
-- An admin device writes all key files before the version of the access list
-- they belong to. If the version is then not published, a device may have a key
-- its role does not allow, and it can delete its file after reading it. So the
-- admin device stores here for whom it writes which key, before the first file.
--
-- key_check is the entry of the key in key_checks. It names the key itself; the
-- epoch number may stand for another key on another branch. found is 1 for a
-- device this one only found named in the folder. Nothing here is secret. Rows
-- stay until the device leaves the club; attempts from before this migration are
-- not known.

-- +goose Up

CREATE TABLE sync_key_recipients (
    scope      TEXT NOT NULL,
    key_check  TEXT NOT NULL,
    recipient  TEXT NOT NULL,
    found      INTEGER NOT NULL DEFAULT 0 CHECK (found IN (0, 1)),
    PRIMARY KEY (scope, key_check, recipient)
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_key_recipients;
