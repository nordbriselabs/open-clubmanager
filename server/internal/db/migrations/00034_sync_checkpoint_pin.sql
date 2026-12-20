-- Confirmation code and pinning of the enrollment checkpoint on a joining
-- device (docs/sync-protocol.md §8.4, §20; ADR 0005, sections 4, 5, 7 and 8).
-- Local state only, never synced. All columns are NULL (count 0) for a
-- device that created its club, joined before the checkpoint, and for rows
-- written before this migration, except checkpoint_required (see below).

-- +goose Up

-- Wrong confirmation codes typed for the fixed file (check 3). After 3 the
-- join fails.
ALTER TABLE sync_club ADD COLUMN checkpoint_code_attempts INTEGER NOT NULL DEFAULT 0;

-- When the typed code matched the fixed file. Checks 4 to 6 then run on the
-- fixed plaintext; the device may still wait for the ACL version.
ALTER TABLE sync_club ADD COLUMN checkpoint_code_ok_at TEXT;

-- The pinned checkpoint: when it was pinned, its body (the JSON of
-- ADR 0005 section 2, signature verified) and its author. Set in the same
-- statement that ends the status "joining".
ALTER TABLE sync_club ADD COLUMN checkpoint_pinned_at TEXT;
ALTER TABLE sync_club ADD COLUMN checkpoint_body BLOB;
ALTER TABLE sync_club ADD COLUMN checkpoint_author TEXT;

-- 1 for a device that joined with an invite and so has to pin its enrollment
-- checkpoint before it is a member (ADR 0005, section 5). Set once when the
-- device joins and never cleared, so no status change (revoked, a reorg)
-- ends that duty without a pinned checkpoint. 0 for a device that created
-- its club, recovered with the root key or joined before the checkpoint:
-- such a device never waits for one.
ALTER TABLE sync_club ADD COLUMN checkpoint_required INTEGER NOT NULL DEFAULT 0;

-- A device still waiting for approval when updating gets the duty. A device
-- with scope keys or streams was a member before (an older app set a member
-- missing from a competing ACL version back to "joining"): it keeps its
-- data and gets no duty.
UPDATE sync_club SET checkpoint_required = 1
 WHERE status = 'joining' AND join_invite_id IS NOT NULL
   AND NOT EXISTS (SELECT 1 FROM sync_keys) AND NOT EXISTS (SELECT 1 FROM sync_streams);

-- +goose Down

ALTER TABLE sync_club DROP COLUMN checkpoint_required;
ALTER TABLE sync_club DROP COLUMN checkpoint_author;
ALTER TABLE sync_club DROP COLUMN checkpoint_body;
ALTER TABLE sync_club DROP COLUMN checkpoint_pinned_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_code_ok_at;
ALTER TABLE sync_club DROP COLUMN checkpoint_code_attempts;
