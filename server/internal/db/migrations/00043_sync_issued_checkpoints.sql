-- The enrollment checkpoints this admin device writes when it approves a
-- device (docs/sync-protocol.md §8.4, §17.2, §20; ADR 0005, sections 3, 4
-- and 8). Local state only, never synced.
--
-- One row per approved device. It is written with the planned checkpoint id
-- before the ACL version that admits the device, so a crash after that
-- version leaves everything needed to finish: the retry builds the
-- checkpoint under the planned id. ciphertext, code, the ACL version named
-- in the checkpoint and written_at are stored in one transaction before the
-- file is created; from then on only these bytes are ever uploaded and
-- nothing is built again. uploaded_at is set once the file was created.
-- code is the confirmation code; it is forgotten (NULL) at the deadline or
-- after three receipts that did not match. released_at is when a matching
-- receipt first released the code. closed_at is when the request files were
-- removed and the invite marker updated; until then every sync tries again.

-- +goose Up

CREATE TABLE sync_issued_checkpoints (
    device_id          TEXT NOT NULL PRIMARY KEY,
    checkpoint_id      TEXT NOT NULL,
    invite_id          TEXT NOT NULL,
    request_hash       BLOB NOT NULL,
    planned_at         TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    acl_version        INTEGER,
    acl_hash           TEXT,
    ciphertext         BLOB,
    code               TEXT,
    written_at         TEXT,
    uploaded_at        TEXT,
    receipt_mismatches INTEGER NOT NULL DEFAULT 0,
    released_at        TEXT,
    closed_at          TEXT,
    CHECK ((ciphertext IS NULL) = (written_at IS NULL)),
    CHECK ((ciphertext IS NULL) = (acl_version IS NULL)),
    CHECK ((ciphertext IS NULL) = (acl_hash IS NULL)),
    CHECK (ciphertext IS NOT NULL OR (code IS NULL AND uploaded_at IS NULL AND released_at IS NULL))
);

-- +goose Down

DROP TABLE sync_issued_checkpoints;
