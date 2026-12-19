-- Safety code with commitment and admin challenge (docs/sync-protocol.md
-- §17.2, §20; ADR 0006 section 7). Local state only, never synced.

-- +goose Up

-- Invites: version of the invite code (1 = old 24-character code, 2 = code
-- with version byte), whether a challenge was issued for it (one challenge
-- per invite), whether it is contested (another request used it), and
-- whether it was withdrawn by the update or by a restore ("veraltet").
-- Invites created before this migration are v1 codes: an updated joining
-- device refuses them, so they are treated as withdrawn (ADR 0006 section 6).
ALTER TABLE sync_invites ADD COLUMN version INTEGER NOT NULL DEFAULT 1;
ALTER TABLE sync_invites ADD COLUMN challenge_issued INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_invites ADD COLUMN contested INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_invites ADD COLUMN withdrawn INTEGER NOT NULL DEFAULT 0;

-- Joining device: hash of its own request bytes, the secret nonce n_N (until
-- the join ends), the exact bytes of the challenge it fixed, whether it wrote
-- its reveal, and whether a restore discarded the join (the device then
-- removes its files and the person starts again).
ALTER TABLE sync_club ADD COLUMN join_request_hash BLOB;
ALTER TABLE sync_club ADD COLUMN join_nonce BLOB;
ALTER TABLE sync_club ADD COLUMN join_challenge BLOB;
ALTER TABLE sync_club ADD COLUMN join_reveal_written INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sync_club ADD COLUMN join_discarded INTEGER NOT NULL DEFAULT 0;

-- Admin device: the pinned join request of an invite (at most one, since one
-- challenge is issued per invite): exact request bytes and their SHA-256, the
-- challenge nonce n_A, the verified n_N, wrong safety codes typed, and why
-- the request can no longer be approved (a foreign challenge or a bad reveal
-- in the folder). Deleted on approval or rejection; kept until the invite
-- expires if the request vanished from the folder.
CREATE TABLE sync_join_pins (
    invite_id     TEXT NOT NULL PRIMARY KEY,
    device_id     TEXT NOT NULL,
    request       BLOB NOT NULL,
    request_hash  BLOB NOT NULL,
    challenge     BLOB NOT NULL,
    reveal        BLOB,
    wrong_codes   INTEGER NOT NULL DEFAULT 0,
    failed        TEXT CHECK (failed IN ('foreign_challenge', 'bad_reveal')),
    created_at    TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
);

-- +goose Down

DROP TABLE sync_join_pins;
ALTER TABLE sync_club DROP COLUMN join_discarded;
ALTER TABLE sync_club DROP COLUMN join_reveal_written;
ALTER TABLE sync_club DROP COLUMN join_challenge;
ALTER TABLE sync_club DROP COLUMN join_nonce;
ALTER TABLE sync_club DROP COLUMN join_request_hash;
ALTER TABLE sync_invites DROP COLUMN withdrawn;
ALTER TABLE sync_invites DROP COLUMN contested;
ALTER TABLE sync_invites DROP COLUMN challenge_issued;
ALTER TABLE sync_invites DROP COLUMN version;
