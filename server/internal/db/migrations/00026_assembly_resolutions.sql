-- Resolutions of a general meeting (#322): per agenda item the text of the
-- resolution, the counted votes and the confirmed outcome. Synced in scope
-- members.core like the agenda.

-- +goose Up

-- outcome is adopted or rejected; the app suggests it by simple majority
-- (abstentions do not count) and the user confirms or changes it. Only
-- counted results are recorded, never single votes. There are no CHECK
-- constraints: the store checks every local write, and rows from other
-- devices are applied without the store's checks, where a refused write would
-- stop the whole stream; reads tolerate invalid values. Adding the table
-- raised the sync schema version to 7 (segment.SchemaVersion, upcaster in
-- package engine).
CREATE TABLE assembly_resolutions (
    id              TEXT NOT NULL PRIMARY KEY,
    agenda_item_id  TEXT NOT NULL REFERENCES assembly_agenda_items (id),
    text            TEXT NOT NULL,
    votes_yes       INTEGER NOT NULL DEFAULT 0,
    votes_no        INTEGER NOT NULL DEFAULT 0,
    votes_abstain   INTEGER NOT NULL DEFAULT 0,
    outcome         TEXT NOT NULL,
    created_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at      TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at      TEXT
);
CREATE INDEX assembly_resolutions_item ON assembly_resolutions (agenda_item_id);

-- +goose Down

DROP TABLE assembly_resolutions;
