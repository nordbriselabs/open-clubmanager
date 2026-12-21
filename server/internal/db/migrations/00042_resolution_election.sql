-- Mark a resolution of a general meeting as an election (#323): the club
-- office (roles) and the elected member. Taking the result over into
-- member_roles is a separate, explicitly confirmed step of the app; the
-- columns only record what was elected.

-- +goose Up

-- Synced with scope members.core like the resolution. Both NULL means the
-- resolution is no election; existing resolutions keep NULL. The columns
-- have no foreign keys, as tasks.linked_event_id (#294): changes from other
-- devices are applied without the store's checks, and a reference to a role
-- or member this device does not have (yet) must not stop the whole stream.
-- The store checks on every local write that a new election names a live
-- role and a live member. An election whose role or member was deleted later
-- keeps its values; the app shows them as removed.
-- Adding the columns raised the sync schema version to 11
-- (segment.SchemaVersion, upcaster in package engine); schema 10 ops naming
-- the columns are rejected.
ALTER TABLE assembly_resolutions ADD COLUMN election_role_id TEXT;
ALTER TABLE assembly_resolutions ADD COLUMN election_member_id TEXT;

-- +goose Down

ALTER TABLE assembly_resolutions DROP COLUMN election_member_id;
ALTER TABLE assembly_resolutions DROP COLUMN election_role_id;
