-- Clubs this device began to create but did not finish (docs/sync-protocol.md
-- §17.1). Local state only, never synced.
--
-- Creating a club can stop halfway: the folder is gone, or the app ends. Nobody
-- has seen its recovery kit then, so the club is given up and a new one is
-- created. The app never deletes the files of the club in the folder. This table
-- names the folder to the person and lets the next attempt use another one next
-- to it, instead of taking the files for a club of someone else.
--
-- A row is written before the first file and removed once the club is in use.
-- It is a note only: whether a club may be given up is never decided by it.
-- folder is '' if it is not known (the creation stopped before this migration).

-- +goose Up

CREATE TABLE sync_unfinished_clubs (
    club_id     TEXT NOT NULL PRIMARY KEY,
    folder      TEXT NOT NULL DEFAULT '',
    created_at  TEXT NOT NULL DEFAULT (strftime('%Y-%m-%dT%H:%M:%fZ', 'now'))
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_unfinished_clubs;
