-- Link a task to an inventory item, so work on equipment (repair, inspection,
-- purchase) is visible at the item (#472).

-- +goose Up

-- Synced with scope members.core like tasks; the item itself lives in the
-- scope inventory. NULL means no link; existing tasks keep NULL. The column
-- has no foreign key, as tasks.linked_event_id (#294): changes from other
-- devices are applied without the store's checks, a link to an item this
-- device does not have (not synced yet, or its role lacks the scope
-- inventory) must not stop the whole stream. The store checks on every local
-- write that a new link names a live item. A task linked to an item that was
-- deleted later keeps the link; the app shows it as removed.
-- Adding the column raised the sync schema version to 10
-- (segment.SchemaVersion, upcaster in package engine); schema 9 ops naming
-- the column are rejected.
ALTER TABLE tasks ADD COLUMN linked_inventory_id TEXT;
CREATE INDEX tasks_linked_inventory ON tasks (linked_inventory_id);

-- +goose Down

DROP INDEX tasks_linked_inventory;
ALTER TABLE tasks DROP COLUMN linked_inventory_id;
