-- What the device keeps per scope about a state that was not verified
-- (docs/sync-protocol.md §20, ADR 0014 section 5, issue #970). Local state only, never
-- synced. Nothing acts on it yet.
--
-- These are tables of their own, since a rebuild deletes the row of sync_scopes.
--
-- sync_scope_marks.mark says that the state of the scope is not verified, and why:
-- 'handover' if an admin knowingly handed it over as such, 'other_base' if the scope
-- rests on another base than one the enrollment checkpoint vouches for. NULL is not
-- marked. floors_reached is 1 once a sync ended in which the scope had a state, every
-- floor of the checkpoint was reached and it waited for no rebuild. It stays 1 as long
-- as the device has that state, whatever happens to a floor later.
--
-- sync_pinned_types holds the type of the snapshot file the checkpoint pins, by the
-- complete-file hash, so that it never stands for another file: 'ordinary', or
-- 'unverified' for the header type "snapshot-unverified". It is recorded from the first
-- bytes with that hash. No row means that the type is not known.
--
-- The update marks nothing. An app version from before it refused the unverified type,
-- so a pinned file is ordinary if the scope rests on exactly that one. If it rests on
-- another one the type is not known: the pinned file may have been refused. Whether all
-- floors were reached follows from the rows. A floor of the checkpoint without a row
-- counts as open: it was lowered to 0, or never stored (before migration 37). The next
-- sync then records it, if all are reached.

-- +goose Up

CREATE TABLE sync_scope_marks (
    scope          TEXT PRIMARY KEY,
    mark           TEXT CHECK (mark IN ('handover', 'other_base')),
    floors_reached INTEGER NOT NULL DEFAULT 0 CHECK (floors_reached IN (0, 1))
) WITHOUT ROWID;

CREATE TABLE sync_pinned_types (
    scope TEXT NOT NULL,
    hash  TEXT NOT NULL,
    type  TEXT NOT NULL CHECK (type IN ('ordinary', 'unverified')),
    PRIMARY KEY (scope, hash)
) WITHOUT ROWID;

INSERT INTO sync_pinned_types (scope, hash, type)
SELECT s.scope, s.hash, 'ordinary'
FROM sync_scopes s, (
    SELECT CASE WHEN json_valid(CAST(checkpoint_body AS TEXT)) THEN CAST(checkpoint_body AS TEXT) END AS body
    FROM sync_club WHERE checkpoint_pinned_at IS NOT NULL) c
WHERE s.snapshot = json_extract(c.body, '$.scopes."' || s.scope || '".snapshot.path')
  AND s.hash = json_extract(c.body, '$.scopes."' || s.scope || '".snapshot.hash');

INSERT INTO sync_scope_marks (scope, floors_reached)
SELECT s.scope, 1
FROM sync_scopes s
WHERE NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors f WHERE f.scope = s.scope AND f.reached_at IS NULL)
  AND NOT EXISTS (SELECT 1 FROM sync_rebuild_pending p WHERE p.scope = s.scope)
  AND NOT EXISTS (
    SELECT 1 FROM (
        SELECT CASE WHEN json_valid(CAST(checkpoint_body AS TEXT)) THEN CAST(checkpoint_body AS TEXT) END AS body
        FROM sync_club WHERE checkpoint_pinned_at IS NOT NULL) c,
      json_each(c.body, '$.scopes."' || s.scope || '".frontiers') named
    WHERE json_extract(named.value, '$.seq') > 0
      AND named.key IS NOT (SELECT device_id FROM sync_device WHERE id = 1)
      AND NOT EXISTS (SELECT 1 FROM sync_checkpoint_floors f WHERE f.scope = s.scope AND f.device_id = named.key));

-- +goose Down

DROP TABLE sync_pinned_types;

DROP TABLE sync_scope_marks;
