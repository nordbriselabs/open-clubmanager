-- Data not checked after a change of branch, apart from why a rebuild waits
-- (docs/sync-protocol.md §8.3, "Order", issue #514). Local state only, never
-- synced.
--
-- sync_rebuild_pending.unchecked is 1 while the data of the scope was not
-- checked under the selected chain after the device left a branch of the
-- access list, or did not pass that check: the device then writes nothing in
-- the scope. acl_branch only tells the cause of the rebuild and is 0 as soon as
-- there is a revocation as well, so it cannot say that.
--
-- For a scope that waits because of a revocation it is not known whether it
-- was checked. The check after a change of branch is due again then: it runs
-- on the next sync and changes nothing for data that is fine.

-- +goose Up

ALTER TABLE sync_rebuild_pending ADD COLUMN unchecked INTEGER NOT NULL DEFAULT 0 CHECK (unchecked IN (0, 1));

UPDATE sync_rebuild_pending SET unchecked = 1 WHERE acl_branch = 1;

UPDATE sync_acl_branches SET recheck = 'due'
WHERE recheck = 'done' AND EXISTS (SELECT 1 FROM sync_rebuild_pending WHERE acl_branch = 0);

-- +goose Down

ALTER TABLE sync_rebuild_pending DROP COLUMN unchecked;
