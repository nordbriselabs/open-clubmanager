-- Optional gender of a member (#292), needed for the membership census by age
-- and gender.

-- +goose Up

-- Synced with scope members.core like the birthday. Values: 'female', 'male',
-- 'diverse'; NULL means no statement. Existing members keep NULL. The store
-- checks the values on every local write (store.ValidateMemberInput). There
-- is no CHECK constraint: changes from other devices are applied without the
-- store's checks, and a refused write there would stop the whole stream.
-- Adding the column raised the sync schema version to 2 (segment.SchemaVersion,
-- upcaster in package engine).
ALTER TABLE members ADD COLUMN gender TEXT;

-- +goose Down

ALTER TABLE members DROP COLUMN gender;
