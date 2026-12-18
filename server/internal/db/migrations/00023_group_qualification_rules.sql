-- Minimum qualification per group (#295): "group X needs at least one member
-- with a valid qualification of type Y". Synced in scope members.core.

-- +goose Up

-- A pair (group_id, type_id) is unique among live rows; the store checks it
-- before local writes (no UNIQUE index on synced tables, see
-- docs/data-model.md).
CREATE TABLE group_qualification_rules (
    id          TEXT NOT NULL PRIMARY KEY,
    group_id    TEXT NOT NULL REFERENCES groups (id),
    type_id     TEXT NOT NULL REFERENCES qualification_types (id),
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    updated_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now')),
    deleted_at  TEXT
);
CREATE INDEX group_qualification_rules_group ON group_qualification_rules (group_id);
CREATE INDEX group_qualification_rules_type ON group_qualification_rules (type_id);

-- +goose Down

DROP TABLE group_qualification_rules;
