-- Checking the data again after a device left a branch of the access list
-- (docs/sync-protocol.md §8.3, §17.4). Local state only, never synced.
--
-- sync_acl_branches.recheck is set on versions this device had accepted and
-- left: 'due' while the data applied under them has not been checked against
-- the selected chain (or a rebuild found necessary is not done), 'done'
-- afterwards. Versions only seen as competitors keep NULL. A device that left
-- a branch with an app version without this check has left_at set and gets
-- 'due' here, so it makes up for it on the next sync.
--
-- sync_rebuild_pending.acl_branch is 1 for a scope that is pending only
-- because of that check: segments or the base it was built from do not count
-- under the selected chain, or cannot be checked yet. device_id is then the
-- author of the stream or snapshot concerned, without a cutoff. While a check
-- is due such rows are found anew on every sync.
--
-- sync_streams.own_checked is 1 on a stream of this device whose segments
-- were all checked against the selected chain after it left a branch. It is
-- reset when the device leaves one again and by a restore. A device that
-- never left a branch does not need it: its segments name versions of its
-- chain.

-- +goose Up

ALTER TABLE sync_streams ADD COLUMN own_checked INTEGER NOT NULL DEFAULT 0 CHECK (own_checked IN (0, 1));

ALTER TABLE sync_acl_branches ADD COLUMN recheck TEXT CHECK (recheck IN ('due', 'done'));

UPDATE sync_acl_branches SET recheck = 'due' WHERE left_at IS NOT NULL;

ALTER TABLE sync_rebuild_pending ADD COLUMN acl_branch INTEGER NOT NULL DEFAULT 0 CHECK (acl_branch IN (0, 1));

-- +goose Down

ALTER TABLE sync_rebuild_pending DROP COLUMN acl_branch;

ALTER TABLE sync_acl_branches DROP COLUMN recheck;

ALTER TABLE sync_streams DROP COLUMN own_checked;
