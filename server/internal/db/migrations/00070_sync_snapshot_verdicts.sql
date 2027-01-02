-- Whether a snapshot holds all the changes it claims to hold (ADR 0015 section 1, issue
-- #995). Local state only, never synced. Nothing uses it yet.
--
-- An app version from before the read-back of own segments could write a snapshot after a
-- restore that names segments whose changes it lacks. A device finds that out by applying
-- those segments to the state of the snapshot once more. The result is kept here, since
-- anybody with access to the folder can delete a segment later.
--
-- One row per snapshot (hash, of the complete file) and the version of the access list it
-- was checked under (acl_head, its hash). Which segments count depends on that, so a row
-- holds only while that version is on the accepted chain. 'complete': no covered segment
-- adds anything. 'lacking': the segments listed in segments (JSON, device, seq and hash)
-- hold changes the snapshot lacks; gap is 1 if another covered segment could not be read
-- or judged, so that it may lack more. A check without a result has no row.
--
-- Rows stay, as a restore can bring an older state of the device back. A restore keeps
-- those of both databases. The table starts empty: every snapshot is checked when needed.

-- +goose Up

CREATE TABLE sync_snapshot_verdicts (
    hash     TEXT NOT NULL CHECK (hash != ''),
    acl_head TEXT NOT NULL CHECK (acl_head != ''),
    scope    TEXT NOT NULL,
    path     TEXT NOT NULL,
    verdict  TEXT NOT NULL CHECK (verdict IN ('complete', 'lacking')),
    gap      INTEGER NOT NULL DEFAULT 0 CHECK (gap IN (0, 1)),
    segments TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(segments)),
    PRIMARY KEY (hash, acl_head),
    CHECK ((verdict = 'lacking') = (segments != '[]')),
    CHECK (gap = 0 OR verdict = 'lacking')
) WITHOUT ROWID;

-- +goose Down

DROP TABLE sync_snapshot_verdicts;
