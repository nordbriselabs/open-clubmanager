-- One check of the snapshots the scopes started from (docs/sync-protocol.md §8.3,
-- "Bases from before the rule", issue #752). Local state only, never synced.
--
-- A snapshot derived on a branch of the access list that lost may lack changes that
-- count. App versions without the rule for that may have started a scope from one,
-- on joining or in a rebuild, and nothing shows it later.
--
-- sync_scopes.base_due is 1 for a scope of a device that knows a version outside its
-- accepted chain, until that check is done; a restore sets it as well. It is cleared
-- once the snapshot passed, and by the transaction that rebuilds the scope, as that
-- writes a new row. Until then every sync repeats the check, and the scope counts as
-- incomplete. A base taken later passed the rule.
--
-- While it is 1, assumed does not count for a base or an own snapshot this device
-- proved or wrote itself: that rests on the old rule too.

-- +goose Up

ALTER TABLE sync_scopes ADD COLUMN base_due INTEGER NOT NULL DEFAULT 0 CHECK (base_due IN (0, 1));

UPDATE sync_scopes SET base_due = 1
WHERE EXISTS (SELECT 1 FROM sync_acl_branches WHERE hash NOT IN (SELECT hash FROM sync_acl));

-- +goose Down

ALTER TABLE sync_scopes DROP COLUMN base_due;
