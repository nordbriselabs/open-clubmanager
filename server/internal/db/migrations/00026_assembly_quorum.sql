-- Quorum of a general meeting (#321): how many members entitled to vote must
-- be present for the meeting to have a quorum.

-- +goose Up

-- Synced with scope members.core like the rest of the assemblies row.
-- quorum_kind is 'none' (no quorum: the meeting always has one), 'percent'
-- (quorum_value percent of the members entitled to vote, rounded up) or
-- 'count' (at least quorum_value of them). Existing assemblies get 'none'
-- and 0, which is what they showed before. The store checks kind and value on
-- every local write and reads an invalid pair as 'none'; there is no CHECK
-- constraint, since changes from other devices are applied without the
-- store's checks and a refused write there would stop the whole stream.
-- Adding the columns raised the sync schema version to 7
-- (segment.SchemaVersion, upcaster in package engine).
ALTER TABLE assemblies ADD COLUMN quorum_kind TEXT NOT NULL DEFAULT 'none';
ALTER TABLE assemblies ADD COLUMN quorum_value INTEGER NOT NULL DEFAULT 0;

-- +goose Down

ALTER TABLE assemblies DROP COLUMN quorum_value;
ALTER TABLE assemblies DROP COLUMN quorum_kind;
