package collab

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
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
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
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

// breakUpload makes every upload of deviceID into the club folder at root
// fail: its segment folder becomes a regular file, so creating a segment
// below it fails with ENOTDIR, also as root. Segments already there are
// moved out of the club folder.
func breakUpload(t *testing.T, root, deviceID string) {
	t.Helper()
	dir := filepath.Join(root, "segments", deviceID)
	if err := os.MkdirAll(filepath.Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(dir, filepath.Join(t.TempDir(), "segments")); err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.WriteFile(dir, []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
}

// createMember adds a member on n, so the next sync has a change to upload.
func createMember(t *testing.T, n *node, number int) {
	t.Helper()
	if _, err := store.New(n.conn).CreateMember(context.Background(), store.MemberInput{Number: number, FirstName: "Erika", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncWritesTheCompletionNoteAfterAFailedExchange(t *testing.T) {
	// The note is written on every sync until it is recorded, also when the
	// data exchange of that sync fails.
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	if _, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a"); err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleBoard, "Max")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	safety := exchange(t, a, b)
	code := a.approve(t, a.svc.Requests()[0].DeviceID, safety)
	if st := b.sync(t); st.Checkpoint == nil || st.Checkpoint.State != club.CheckpointFixed {
		t.Fatalf("b: %+v", st)
	}
	var ckpPath string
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
	if st := b.sync(t); st.Mode != club.StatusMember || st.LastError != "" {
		t.Fatalf("b: %+v", st)
	}

	// The note is not recorded yet (a crash after the first attempt), and
	// b's upload fails.
	if err := os.Remove(noteFile); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ckpFile, ct, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := b.conn.Exec(`UPDATE sync_club SET checkpoint_done_at = NULL, checkpoint_deleted_at = NULL`); err != nil {
		t.Fatal(err)
	}
	breakUpload(t, root, b.svc.dev.ID)
	createMember(t, b, 1)

	if st := b.sync(t); st.LastError == "" {
		t.Fatalf("sync without the failed upload: %+v", st)
	}
	note, err := os.ReadFile(noteFile)
	if err != nil {
		t.Fatalf("note after a failed exchange: %v", err)
	}
	if f, err := checkpoint.OpenDone(note); err != nil || f.Done.FileHash != checkpoint.FileHash(ct) {
		t.Fatalf("note %+v: %v", f, err)
	}
	if _, err := os.Stat(ckpFile); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("checkpoint file after a failed exchange: %v", err)
	}
	var doneAt, deletedAt *string
	if err := b.conn.QueryRow(`SELECT checkpoint_done_at, checkpoint_deleted_at FROM sync_club`).Scan(&doneAt, &deletedAt); err != nil ||
		doneAt == nil || deletedAt == nil {
		t.Fatalf("note or deletion not recorded: %v", err)
	}
}

func TestSyncReadsJoinRequestsAfterAFailedExchange(t *testing.T) {
	// A failed data exchange does not hide join requests from an admin
	// device.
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
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	breakUpload(t, a.svc.path, a.svc.dev.ID)
	createMember(t, a, 1)

	st := a.sync(t)
	if st.LastError == "" {
		t.Fatalf("sync without the failed upload: %+v", st)
	}
	reqs := a.svc.Requests()
	if len(reqs) != 1 || reqs[0].DeviceID != b.svc.dev.ID {
		t.Fatalf("requests after a failed exchange: %+v", reqs)
	}
}
