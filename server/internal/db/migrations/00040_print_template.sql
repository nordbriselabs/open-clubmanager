-- Print template for report PDFs (ADR 0007 section 1). Local to the device
-- (db.LocalTables), never synced: one row per database, id always 1.
-- Values are checked in Go when written and again when read (ADR 0007
-- sections 2 and 6), so a restored backup cannot bypass the checks; the
-- table itself only fixes the single row.

-- +goose Up

CREATE TABLE print_template (
    id            INTEGER PRIMARY KEY CHECK (id = 1),
    club_name     TEXT NOT NULL,
    accent_color  TEXT,
    font          TEXT NOT NULL,
    footer        TEXT NOT NULL,
    page_numbers  INTEGER NOT NULL,
    logo_png      BLOB,
    logo_width    INTEGER,
    logo_height   INTEGER,
    updated_at    TEXT NOT NULL
);

-- +goose Down

DROP TABLE print_template;
