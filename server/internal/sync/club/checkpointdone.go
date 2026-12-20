package club

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// This file is the last step of the new device's side of the enrollment
// checkpoint (ADR 0005, sections 3, 5 and 8): the completion note
// checkpoints/<device_id>/<checkpoint_id>.done, which tells the admin device
// "checkpoint accepted". The note is built once, when pinning, and its exact
// bytes are stored in sync_club. The first attempt to write it follows
// pinning directly; scope keys are unwrapped only on the next Refresh, so
// they wait for that attempt but never for its success. The note is recorded
// as written only after exactly its bytes were read back from the path,
// and only then is the fixed checkpoint file deleted. After pinning, the
// device reads nothing in checkpoints/<own device_id>/ but its note path
// and, until the fixed file is recorded as deleted, whether it is still
// there as a regular file. A failed join writes no note.

// doneState is the stored state of the completion note.
type doneState struct {
	pinned    bool
	failed    bool
	path      sql.NullString
	fileHash  []byte
	note      []byte
	doneAt    sql.NullString
	deletedAt sql.NullString
}

func (c *Club) readDoneState(ctx context.Context) (*doneState, error) {
	st := &doneState{}
	var pinnedAt, failed sql.NullString
	err := c.db.QueryRowContext(ctx, `SELECT checkpoint_pinned_at, join_failed, checkpoint_path, checkpoint_file_hash, checkpoint_done,
		checkpoint_done_at, checkpoint_deleted_at FROM sync_club WHERE id = 1`).
		Scan(&pinnedAt, &failed, &st.path, &st.fileHash, &st.note, &st.doneAt, &st.deletedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNoClub
	}
	if err != nil {
		return nil, err
	}
	st.pinned, st.failed = pinnedAt.Valid, failed.Valid
	return st, nil
}

// buildNote returns the path of the completion note for the fixed file at
// path and, with sign, the note itself, signed by this device: it names the
// file's checkpoint id and fileHash, the SHA-256 of its ciphertext.
func (c *Club) buildNote(path string, fileHash []byte, sign bool) (note []byte, notePath string, err error) {
	e, ok := layout.Parse(path)
	if !ok || e.Kind != layout.KindCheckpoint || e.DeviceID != c.dev.ID || len(fileHash) != len(checkpoint.Done{}.FileHash) {
		return nil, "", fmt.Errorf("club: stored checkpoint file %q cannot be named in a note", path)
	}
	notePath = layout.CheckpointDonePath(c.dev.ID, e.CheckpointID)
	if !sign {
		return nil, notePath, nil
	}
	note, err = checkpoint.SignDone(checkpoint.Done{DeviceID: c.dev.ID, CheckpointID: e.CheckpointID, FileHash: [32]byte(fileHash)}, c.dev.Sign)
	if err != nil {
		return nil, "", err
	}
	return note, notePath, nil
}

// FinishJoin goes on with the completion note of a device that pinned its
// checkpoint, on every sync until the fixed checkpoint file is deleted: it
// writes the stored note while the fixed file is still in the folder and
// records it once its own bytes read back; if the fixed file is gone, it
// records the note without writing anything, so no note is left that no
// admin device removes. Then it deletes the fixed file. A device without a
// pinned checkpoint, or that finished this, does nothing. Errors are
// storage and database failures; they leave the stored state as it was,
// and the next sync tries again.
func (c *Club) FinishJoin(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == "" {
		return ErrNoClub
	}
	if c.blocked != "" {
		return ErrSyncBlocked
	}
	return c.finishJoin(ctx, false)
}

// finishJoin is FinishJoin. first is set for the attempt right after
// pinning, which writes the note without first looking for the checkpoint
// file. Callers hold c.mu.
func (c *Club) finishJoin(ctx context.Context, first bool) error {
	st, err := c.readDoneState(ctx)
	if err != nil {
		return err
	}
	if !st.pinned || st.failed || st.deletedAt.Valid {
		// A failed join confirms nothing, also when a restore carried a
		// pinned checkpoint over next to the failure: the stored path may
		// name the file the join failed on.
		return nil
	}
	if !st.path.Valid {
		return errors.New("club: pinned checkpoint without a fixed file")
	}
	note, notePath, err := c.buildNote(st.path.String, st.fileHash, st.note == nil)
	if err != nil {
		return err
	}
	if st.note == nil {
		// Pinned by an app before the note: build it once now.
		res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_done = ? WHERE id = 1 AND checkpoint_done IS NULL AND checkpoint_pinned_at IS NOT NULL AND join_failed IS NULL`, note)
		if err != nil {
			return err
		}
		if err := oneRow(res, "storing the completion note"); err != nil {
			return err
		}
		st.note = note
	}
	// Every write uses the stored bytes.
	note = st.note

	if !st.doneAt.Valid {
		if !first {
			// After a crash, or a failed attempt, the note is written again
			// only while the fixed checkpoint file is in the folder.
			there, err := c.exists(ctx, st.path.String)
			if err != nil {
				return err
			}
			if !there {
				return c.recordDone(ctx, true)
			}
		}
		written, err := c.writeNote(ctx, notePath, note)
		if err != nil || !written {
			return err
		}
		if err := c.recordDone(ctx, false); err != nil {
			return err
		}
	}
	// The note is recorded: now the fixed checkpoint file may go. Only a
	// regular file is deleted. Anything else at the path (a folder writer
	// may put a directory there) is ignored by every reader, and a delete
	// that keeps failing on it must not keep this step open forever.
	there, err := c.exists(ctx, st.path.String)
	if err != nil {
		return err
	}
	if there {
		if err := c.tr.Delete(ctx, st.path.String); err != nil {
			return err
		}
	}
	return c.recordDeleted(ctx)
}

// recordDone records the note as written; with gone, the fixed checkpoint
// file is gone as well, so nothing is left to delete.
func (c *Club) recordDone(ctx context.Context, gone bool) error {
	at := db.FormatTime(c.Now().UTC())
	deleted := sql.NullString{String: at, Valid: gone}
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_done_at = ?, checkpoint_deleted_at = ?
		WHERE id = 1 AND checkpoint_pinned_at IS NOT NULL AND join_failed IS NULL AND checkpoint_done IS NOT NULL AND checkpoint_done_at IS NULL`, at, deleted)
	if err != nil {
		return err
	}
	return oneRow(res, "recording the completion note")
}

// recordDeleted records that the fixed checkpoint file was deleted.
func (c *Club) recordDeleted(ctx context.Context) error {
	res, err := c.db.ExecContext(ctx, `UPDATE sync_club SET checkpoint_deleted_at = ?
		WHERE id = 1 AND checkpoint_done_at IS NOT NULL AND checkpoint_deleted_at IS NULL`, db.FormatTime(c.Now().UTC()))
	if err != nil {
		return err
	}
	return oneRow(res, "recording the deleted checkpoint file")
}

// exists reports whether a file is at exactly path. It lists only that
// path, never the rest of the folder.
func (c *Club) exists(ctx context.Context, path string) (bool, error) {
	f, err := c.stat(ctx, path)
	return f != nil, err
}

// stat returns the listing of exactly path, or nil if nothing is there.
func (c *Club) stat(ctx context.Context, path string) (*transport.FileInfo, error) {
	files, err := c.tr.List(ctx, path)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if f.Path == path {
			return &f, nil
		}
	}
	return nil, nil
}

// writeNote makes the file at notePath exactly note and reports whether it
// read back exactly those bytes. The path is predictable, so a folder
// writer may occupy it first: a missing file is created; a file whose size
// before download differs from the note is deleted without being
// downloaded; any other file is read and, unless byte-identical, deleted.
// A read-back with other bytes is no error: the next sync tries again.
func (c *Club) writeNote(ctx context.Context, notePath string, note []byte) (bool, error) {
	f, err := c.stat(ctx, notePath)
	if err != nil {
		return false, err
	}
	create := f == nil
	if f != nil {
		replace := f.Size != int64(len(note))
		if !replace {
			raw, err := c.tr.GetLimited(ctx, notePath, int64(len(note)))
			switch {
			case errors.Is(err, transport.ErrNotExist):
				create = true
			case errors.Is(err, transport.ErrTooLarge):
				replace = true
			case err != nil:
				return false, err
			default:
				replace = !bytes.Equal(raw, note)
			}
		}
		if replace {
			if err := c.tr.Delete(ctx, notePath); err != nil {
				return false, err
			}
			create = true
		}
	}
	taken := false
	if create {
		// A file created meanwhile by someone else is left to the
		// read-back below and the next sync.
		err := c.tr.Create(ctx, notePath, note)
		if err != nil && !errors.Is(err, transport.ErrExists) {
			return false, err
		}
		taken = err != nil
	}
	raw, err := c.tr.GetLimited(ctx, notePath, int64(len(note)))
	if errors.Is(err, transport.ErrNotExist) || errors.Is(err, transport.ErrTooLarge) {
		return false, nil
	}
	if err != nil && taken {
		// Something the listing did not show holds the path (a directory,
		// for example). Like foreign bytes, it leaves the note unconfirmed,
		// without an error on every sync.
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return bytes.Equal(raw, note), nil
}
