-- How old the snapshot is that a state of this device rests on, and one more check of
-- the snapshots the scopes started from (docs/sync-protocol.md §8.3, "Values made up
-- on a lost branch", issue #944). Local state only, never synced.
--
-- A device that was an admin only on a branch of the access list that lost may have
-- made up values, and a snapshot written by another admin device on that branch may
-- hold them. No segment shows it, so the positions in assumed (migration 47) say
-- nothing about that.
--
-- rests_acl, in both tables, is the number of the access list named by the snapshot
-- the state rests on: the scope's base, or if that was proven or is an own one, the
-- snapshot the proof or the state behind it began with. Everything later this device
-- derived itself from segments. If the number is below a fork, the state holds nothing
-- made up on the branch that lost it. NULL is not known; the next sync fills it in
-- for sync_scopes from the file of the base, if that is there.
--
-- The snapshots the scopes started from passed without that rule, so they are due to
-- be checked once more, under the condition of migration 65 (base_due).

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN rests_acl INTEGER CHECK (rests_acl > 0);

ALTER TABLE sync_own_snapshots ADD COLUMN rests_acl INTEGER CHECK (rests_acl > 0);

UPDATE sync_scopes SET base_due = 1
WHERE EXISTS (SELECT 1 FROM sync_acl_branches WHERE hash NOT IN (SELECT hash FROM sync_acl));

-- +goose Down

ALTER TABLE sync_own_snapshots DROP COLUMN rests_acl;

ALTER TABLE sync_scopes DROP COLUMN rests_acl;
