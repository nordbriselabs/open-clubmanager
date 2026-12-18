-- General meetings (Mitgliederversammlungen, #318): an event of category
-- assembly with its own details and an agenda. Synced in scope members.core.

-- +goose Up

-- One row per event of category assembly, keyed by the event. notice_days is
-- the period of notice in days the invitation must be sent before the
-- meeting. Later details of an assembly (voting rights, quorum) are added as
-- columns here.
CREATE TABLE assemblies (
    event_id     TEXT NOT NULL PRIMARY KEY REFERENCES events (id),
    notice_days  INTEGER NOT NULL DEFAULT 14,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at   TEXT
);

-- Agenda items of an assembly, ordered by position (then id). Positions need
-- not be consecutive; concurrent reorders on two devices may leave equal
-- positions, which the id breaks deterministically.
CREATE TABLE assembly_agenda_items (
    id           TEXT NOT NULL PRIMARY KEY,
    event_id     TEXT NOT NULL REFERENCES assemblies (event_id),
    position     INTEGER NOT NULL,
    title        TEXT NOT NULL,
    description  TEXT,
    created_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at   TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at   TEXT
);
CREATE INDEX assembly_agenda_items_event ON assembly_agenda_items (event_id);

-- +goose Down

DROP TABLE assembly_agenda_items;
DROP TABLE assemblies;
