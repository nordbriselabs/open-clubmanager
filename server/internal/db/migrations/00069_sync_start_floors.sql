-- The floors this device named in the enrollment checkpoints of its approvals
-- (docs/sync-protocol.md §8.4, "Floors of earlier approvals", issue #967). Local
-- state only, never synced.
--
-- An approval names per stream the position the new device has to reach. It may come
-- from the snapshot of another admin device that is ahead of this one. If this device
-- then writes a snapshot of its own, that one names a lower position, and the next
-- approval would start from it. A change whose file vanished from the folder in between
-- would be missing on that new device without a notice.
--
-- One row per scope, stream (device_id) and author, a device that vouched for a
-- position: this device, if it had verified the stream up to there, or the author of a
-- snapshot. Each of them has its own row, also with a lower position than another one.
-- seq only rises. There is no row for this device's own position in its own stream.
-- What counts of a row follows from the accepted access list on
-- every use: nothing once its author may not write snapshots of the scope any more, and
-- at most the cutoff of a removed device. So the rows stay as they are when the access
-- list changes. A restore keeps the higher position of both databases.
--
-- The table starts empty: checkpoints of earlier approvals are stored only encrypted
-- for the new device.

-- +goose Up

CREATE TABLE sync_start_floors (
  scope     TEXT NOT NULL,
  device_id TEXT NOT NULL,
  author    TEXT NOT NULL,
  seq       INTEGER NOT NULL CHECK (seq > 0),
  hash      TEXT NOT NULL CHECK (hash != ''),
  PRIMARY KEY (scope, device_id, author)
);

-- +goose Down

DROP TABLE sync_start_floors;
