-- Voting rights of a general meeting (#320): the minimum age in full years on
-- the day of the meeting that a member needs to vote.

-- +goose Up

-- Synced with scope members.core like the rest of the assemblies row.
-- Existing assemblies get the default 16. The store checks the range on every
-- local write; there is no CHECK constraint, since changes from other devices
-- are applied without the store's checks and a refused write there would stop
-- the whole stream. Adding the column raised the sync schema version to 6
-- (segment.SchemaVersion, upcaster in package engine).
ALTER TABLE assemblies ADD COLUMN voting_min_age INTEGER NOT NULL DEFAULT 16;

-- +goose Down

ALTER TABLE assemblies DROP COLUMN voting_min_age;
