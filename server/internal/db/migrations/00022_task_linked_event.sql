-- Link a task to an event, so the preparation of an event is visible in one
-- place (#294).

-- +goose Up

-- Synced with scope members.core like tasks and events. NULL means no link;
-- existing tasks keep NULL. The column has no foreign key: changes from other
-- devices are applied without the store's checks, and a link to an event this
-- device does not have (yet) must not stop the whole stream. The store checks
-- on every local write that a new link names a live event. A task linked to
-- an event that was deleted later keeps the link; the app shows it as removed.
-- Adding the column raised the sync schema version to 3 (segment.SchemaVersion,
-- upcaster in package engine); schema 2 ops naming the column are rejected.
ALTER TABLE tasks ADD COLUMN linked_event_id TEXT;
CREATE INDEX tasks_linked_event ON tasks (linked_event_id);

-- +goose Down

DROP INDEX tasks_linked_event;
ALTER TABLE tasks DROP COLUMN linked_event_id;
