-- Purge marks (docs/sync-protocol.md §15.3, §20; ADR 0004, section 2).
--
-- A purge erases the values of a row for good (GDPR Art. 17). A purged
-- column is its field clock row with purged = 1; a row purged with ["*"]
-- gets an additional field clock row with col = '*' and purged = 1, carrying
-- the clock of its newest ["*"] purge. From then on no op can set a purged
-- value again, whatever its clock. Existing field clocks are not purged.
-- Never synced.

-- +goose Up

ALTER TABLE sync_field_clock ADD COLUMN purged INTEGER NOT NULL DEFAULT 0;

-- +goose Down

ALTER TABLE sync_field_clock DROP COLUMN purged;
