package collab

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

func TestSyncWritesTheCompletionNote(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "Max")
	if err != nil {
		t.Fatal(err)
	}
	safety, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false)
	if err != nil {
		t.Fatal(err)
	}
	a.sync(t)
	code := a.approve(t, a.svc.Requests()[0].DeviceID, safety)

	var ckpPath string
	st := b.sync(t)
	if st.Checkpoint == nil || st.Checkpoint.State != club.CheckpointFixed {
		t.Fatalf("b: %+v", st)
	}
	if err := b.conn.QueryRow(`SELECT checkpoint_path FROM sync_club`).Scan(&ckpPath); err != nil {
		t.Fatal(err)
	}
	e, _ := layout.Parse(ckpPath)
	root := b.svc.path
	ckpFile := filepath.Join(root, filepath.FromSlash(ckpPath))
	noteFile := filepath.Join(root, filepath.FromSlash(layout.CheckpointDonePath(e.DeviceID, e.CheckpointID)))
	ct, err := os.ReadFile(ckpFile)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.EnterCheckpointCode(ctx, code); err != nil {
		t.Fatal(err)
	}
	if st := b.sync(t); st.Mode != club.StatusMember {
		t.Fatalf("b: %+v", st)
	}
	note, err := os.ReadFile(noteFile)
	if err != nil {
		t.Fatalf("note: %v", err)
	}
	f, err := checkpoint.OpenDone(note)
	if err != nil || f.Done.FileHash != checkpoint.FileHash(ct) || f.Verify(b.svc.dev.SignPub()) != nil {
		t.Fatalf("note %+v: %v", f, err)
	}
	if _, err := os.Stat(ckpFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("checkpoint file after the note: %v", err)
	}

	// After a crash before the record, with the checkpoint file still in
	// the folder, the next sync writes the note again and then deletes the
	// checkpoint file.
	if err := os.Remove(noteFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ckpFile, ct, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.conn.Exec(`UPDATE sync_club SET checkpoint_done_at = NULL, checkpoint_deleted_at = NULL`); err != nil {
		t.Fatal(err)
	}
	if st := b.sync(t); st.LastError != "" {
		t.Fatalf("sync: %s", st.LastError)
	}
	if again, err := os.ReadFile(noteFile); err != nil || !bytes.Equal(again, note) {
		t.Fatalf("note after the crash: %v", err)
	}
	if _, err := os.Stat(ckpFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("checkpoint file after the crash: %v", err)
	}

	// A folder writer puts a non-empty directory at the checkpoint path
	// before the deletion was recorded: it cannot be deleted and readers
	// ignore it, so the deletion is recorded and syncs stay without error.
	if err := os.MkdirAll(filepath.Join(ckpFile, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := b.conn.Exec(`UPDATE sync_club SET checkpoint_deleted_at = NULL`); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if st := b.sync(t); st.LastError != "" {
			t.Fatalf("sync with a directory at the checkpoint path: %s", st.LastError)
		}
	}
	var deleted *string
	if err := b.conn.QueryRow(`SELECT checkpoint_deleted_at FROM sync_club`).Scan(&deleted); err != nil || deleted == nil {
		t.Fatalf("deletion not recorded: %v", err)
	}
}
