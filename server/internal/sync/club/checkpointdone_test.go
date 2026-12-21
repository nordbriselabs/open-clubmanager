package club

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The completion note of the joining device (ADR 0005, sections 3 and 5):
// written right after pinning, recorded only after its own bytes were read
// back, and only then is the fixed checkpoint file deleted.

// noteTransport logs every operation on checkpoints/ and injects faults.
type noteTransport struct {
	transport.Transport
	mu sync.Mutex
	// ops is the log of "list|get|create|delete:<path>" for paths under
	// checkpoints/.
	ops []string
	// Faults: the operation on a path with this prefix fails.
	listErr, createErr, deleteErr, getErr map[string]error
	// readBack, if set, is returned by GetLimited for the note path instead
	// of the stored bytes (another client replaced the file meanwhile).
	readBack []byte
	// onDelete runs before a delete.
	onDelete func(path string)
	// dirs are paths a folder writer turned into non-empty directories:
	// List does not show them, Create finds the path taken, and reading or
	// deleting fails.
	dirs map[string]bool
}

var errIsDir = errors.New("is a non-empty directory")

func newNoteTransport(tr transport.Transport) *noteTransport {
	return &noteTransport{Transport: tr, listErr: map[string]error{}, createErr: map[string]error{},
		deleteErr: map[string]error{}, getErr: map[string]error{}, dirs: map[string]bool{}}
}

// isDir reports whether path is one of dirs.
func (n *noteTransport) isDir(path string) bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dirs[path]
}

// makeDir turns path into a directory: the file there is removed.
func (n *noteTransport) makeDir(path string) {
	if err := n.Transport.Delete(ctx, path); err != nil {
		panic(err)
	}
	n.mu.Lock()
	n.dirs[path] = true
	n.mu.Unlock()
}

func (n *noteTransport) log(op, path string) {
	if strings.HasPrefix(path, layout.CheckpointsDir) {
		n.mu.Lock()
		n.ops = append(n.ops, op+":"+path)
		n.mu.Unlock()
	}
}

func fault(m map[string]error, path string) error {
	for p, err := range m {
		if strings.HasPrefix(path, p) {
			return err
		}
	}
	return nil
}

func (n *noteTransport) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	n.log("list", prefix)
	if err := fault(n.listErr, prefix); err != nil {
		return nil, err
	}
	return n.Transport.List(ctx, prefix)
}

func (n *noteTransport) Get(ctx context.Context, path string) ([]byte, error) {
	n.log("get", path)
	if err := fault(n.getErr, path); err != nil {
		return nil, err
	}
	return n.Transport.Get(ctx, path)
}

func (n *noteTransport) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	n.log("get", path)
	if err := fault(n.getErr, path); err != nil {
		return nil, err
	}
	if n.isDir(path) {
		return nil, errIsDir
	}
	if n.readBack != nil && strings.HasSuffix(path, ".done") {
		return slices.Clone(n.readBack), nil
	}
	return n.Transport.GetLimited(ctx, path, limit)
}

func (n *noteTransport) Create(ctx context.Context, path string, data []byte) error {
	n.log("create", path)
	if err := fault(n.createErr, path); err != nil {
		return err
	}
	if n.isDir(path) {
		return transport.ErrExists
	}
	return n.Transport.Create(ctx, path, data)
}

func (n *noteTransport) Delete(ctx context.Context, path string) error {
	n.log("delete", path)
	if n.onDelete != nil {
		n.onDelete(path)
	}
	if err := fault(n.deleteErr, path); err != nil {
		return err
	}
	if n.isDir(path) {
		return errIsDir
	}
	return n.Transport.Delete(ctx, path)
}

// take returns the logged operations and clears the log.
func (n *noteTransport) take() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	ops := n.ops
	n.ops = nil
	return ops
}

// doneSetup is a pinSetup whose b has fixed a's honest checkpoint, with a
// noteTransport between b and the folder.
type doneSetup struct {
	*pinSetup
	nt       *noteTransport
	code     string
	ckpPath  string
	donePath string
	note     []byte // the note b must write
}

func newDoneSetup(t *testing.T) *doneSetup {
	t.Helper()
	s := &doneSetup{pinSetup: newPinSetup(t)}
	s.code = s.write(s.honest(nil))
	s.fix()
	s.nt = newNoteTransport(s.mem)
	s.b.club.tr = s.nt
	s.ckpPath = queryString(t, s.b.conn, `SELECT checkpoint_path FROM sync_club`)
	e, ok := layout.Parse(s.ckpPath)
	if !ok || e.Kind != layout.KindCheckpoint {
		t.Fatalf("fixed path %q", s.ckpPath)
	}
	s.donePath = layout.CheckpointDonePath(s.b.dev.ID, e.CheckpointID)
	ct, err := s.mem.Get(ctx, s.ckpPath)
	if err != nil {
		t.Fatal(err)
	}
	// Ed25519 is deterministic: the note b builds is exactly this.
	s.note, err = checkpoint.SignDone(checkpoint.Done{DeviceID: s.b.dev.ID, CheckpointID: e.CheckpointID,
		FileHash: checkpoint.FileHash(ct)}, s.b.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// pin types the code; the checkpoint must be pinned.
func (s *doneSetup) pin() {
	s.t.Helper()
	s.expectPinned(s.enter(checkpoint.FormatCode(s.code)))
}

// doneState is the stored note state: whether bytes are stored, whether
// they equal the expected note, and whether it is recorded and the
// checkpoint file deleted.
func (s *doneSetup) doneState() string {
	s.t.Helper()
	var stored []byte
	var doneAt, deletedAt *string
	if err := s.b.conn.QueryRow(`SELECT checkpoint_done, checkpoint_done_at, checkpoint_deleted_at FROM sync_club`).
		Scan(&stored, &doneAt, &deletedAt); err != nil {
		s.t.Fatal(err)
	}
	note := "none"
	if stored != nil {
		note = "other"
		if bytes.Equal(stored, s.note) {
			note = "own"
		}
	}
	return fmt.Sprintf("note=%s recorded=%v deleted=%v", note, doneAt != nil, deletedAt != nil)
}

func (s *doneSetup) expectState(want string) {
	s.t.Helper()
	if got := s.doneState(); got != want {
		s.t.Fatalf("note state %q, want %q", got, want)
	}
}

// inFolder reports whether path exists and returns its bytes.
func (s *doneSetup) inFolder(path string) ([]byte, bool) {
	raw, err := s.mem.Get(ctx, path)
	if errors.Is(err, transport.ErrNotExist) {
		return nil, false
	}
	if err != nil {
		s.t.Fatal(err)
	}
	return raw, true
}

// expectFinished checks the end state: own note in the folder, recorded,
// checkpoint file deleted.
func (s *doneSetup) expectFinished() {
	s.t.Helper()
	s.expectState("note=own recorded=true deleted=true")
	if raw, ok := s.inFolder(s.donePath); !ok || !bytes.Equal(raw, s.note) {
		s.t.Fatalf("note in the folder: %x (present %v)", raw, ok)
	}
	if _, ok := s.inFolder(s.ckpPath); ok {
		s.t.Fatal("checkpoint file still in the folder")
	}
}

func (s *doneSetup) finish() error { return s.b.club.FinishJoin(ctx) }

func index(ops []string, op string) int { return slices.Index(ops, op) }

func TestCompletionNoteWrittenRightAfterPinning(t *testing.T) {
	s := newDoneSetup(t)
	// Before pinning there is no note.
	s.expectState("note=none recorded=false deleted=false")
	if err := s.finish(); err != nil {
		t.Fatalf("finish before pinning: %v", err)
	}
	if _, ok := s.inFolder(s.donePath); ok {
		t.Fatal("note before pinning")
	}
	s.nt.take()

	s.pin()
	ops := s.nt.take()
	// The first attempt follows pinning directly, before any scope key is
	// fetched (that happens on the next Refresh).
	if len(s.b.cachedScopes()) != 0 {
		t.Fatalf("keys before the next refresh: %v", s.b.cachedScopes())
	}
	s.expectFinished()
	// The note is the signed OCD1 note of ADR 0005 section 3.
	raw, _ := s.inFolder(s.donePath)
	f, err := checkpoint.OpenDone(raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(s.b.dev.SignPub()); err != nil {
		t.Fatalf("note signature: %v", err)
	}
	ct := s.mustFixedCiphertextHash()
	if f.Done.DeviceID != s.b.dev.ID || f.Done.FileHash != ct || layout.CheckpointDonePath(s.b.dev.ID, f.Done.CheckpointID) != s.donePath {
		t.Fatalf("note %+v", f.Done)
	}
	// Order: the note is created and read back before the checkpoint file
	// is deleted.
	create, del := index(ops, "create:"+s.donePath), index(ops, "delete:"+s.ckpPath)
	readBack := slices.Index(ops[create+1:], "get:"+s.donePath)
	if create < 0 || readBack < 0 || del < create+1+readBack {
		t.Fatalf("operations %v", ops)
	}

	// Then the device fetches its keys; later syncs do not touch
	// checkpoints/ any more, and another file there is ignored.
	s.b.refresh()
	if len(s.b.cachedScopes()) == 0 {
		t.Fatal("no keys after pinning")
	}
	s.write(s.honest(nil))
	s.mem.Put(layout.CheckpointDir(s.b.dev.ID)+".DS_Store", []byte("x"))
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if ops := s.nt.take(); len(ops) != 0 {
		t.Fatalf("operations on checkpoints/ after the note was recorded: %v", ops)
	}
	if s.b.club.Status() != StatusMember {
		t.Fatalf("status %s", s.b.club.Status())
	}
}

// mustFixedCiphertextHash returns the stored SHA-256 of the fixed file.
func (s *doneSetup) mustFixedCiphertextHash() [32]byte {
	s.t.Helper()
	var h []byte
	if err := s.b.conn.QueryRow(`SELECT checkpoint_file_hash FROM sync_club`).Scan(&h); err != nil || len(h) != 32 {
		s.t.Fatalf("fixed hash %x: %v", h, err)
	}
	return [32]byte(h)
}

func TestCompletionNoteReplacesAForeignFile(t *testing.T) {
	for _, tc := range []struct {
		name     string
		foreign  func(note []byte) []byte
		download bool
	}{
		{"same size, other bytes", func(n []byte) []byte {
			b := slices.Clone(n)
			b[len(b)-1] ^= 1
			return b
		}, true},
		{"shorter", func(n []byte) []byte { return n[:len(n)-1] }, false},
		{"longer", func(n []byte) []byte { return append(slices.Clone(n), 0) }, false},
		{"beyond the size limit", func([]byte) []byte { return make([]byte, checkpoint.MaxDoneFileSize+1) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDoneSetup(t)
			s.mem.Put(s.donePath, tc.foreign(s.note))
			s.nt.take()
			s.pin()
			ops := s.nt.take()
			s.expectFinished()
			del, create := index(ops, "delete:"+s.donePath), index(ops, "create:"+s.donePath)
			if del < 0 || create < del {
				t.Fatalf("foreign file not deleted before creating the note: %v", ops)
			}
			downloaded := slices.Contains(ops[:del], "get:"+s.donePath)
			if downloaded != tc.download {
				t.Fatalf("downloaded the foreign file: %v, want %v (%v)", downloaded, tc.download, ops)
			}
		})
	}
}

func TestCompletionNoteKeepsItsOwnFile(t *testing.T) {
	// The own note is already there (written before a crash): it is read,
	// found byte-identical and neither deleted nor created again.
	s := newDoneSetup(t)
	s.mem.Put(s.donePath, s.note)
	s.nt.take()
	s.pin()
	ops := s.nt.take()
	s.expectFinished()
	if slices.Contains(ops, "delete:"+s.donePath) || slices.Contains(ops, "create:"+s.donePath) {
		t.Fatalf("own note rewritten: %v", ops)
	}
}

func TestCompletionNoteRecordedOnlyAfterReadingBackItsBytes(t *testing.T) {
	s := newDoneSetup(t)
	// Another client replaces the file right after it was written: the
	// read-back shows other bytes.
	other := slices.Clone(s.note)
	other[10] ^= 1
	s.nt.readBack = other
	s.pin()
	s.expectState("note=own recorded=false deleted=false")
	if _, ok := s.inFolder(s.ckpPath); !ok {
		t.Fatal("checkpoint file deleted before the note was recorded")
	}
	// Every sync tries again; the stored bytes are the ones written.
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectState("note=own recorded=false deleted=false")
	s.nt.readBack = nil
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectFinished()
}

func TestCompletionNoteAfterACrashBeforeTheRecord(t *testing.T) {
	// The first attempt does not get the note written (the app stops, the
	// folder is not writable); the note is stored but not recorded.
	t.Run("checkpoint file still there", func(t *testing.T) {
		s := newDoneSetup(t)
		s.nt.createErr[s.donePath] = errors.New("disk full")
		s.pin()
		s.expectState("note=own recorded=false deleted=false")
		delete(s.nt.createErr, s.donePath)
		s.b.club = s.reopen(s.b.conn)
		s.b.club.tr = s.nt
		if err := s.finish(); err != nil {
			t.Fatal(err)
		}
		s.expectFinished()
	})
	t.Run("checkpoint file gone", func(t *testing.T) {
		s := newDoneSetup(t)
		s.nt.createErr[s.donePath] = errors.New("disk full")
		s.pin()
		delete(s.nt.createErr, s.donePath)
		// The admin device removed the checkpoint file (join finished by
		// another way, deadline or revocation): a note written now would
		// never be removed.
		if err := s.mem.Delete(ctx, s.ckpPath); err != nil {
			t.Fatal(err)
		}
		s.nt.take()
		if err := s.finish(); err != nil {
			t.Fatal(err)
		}
		s.expectState("note=own recorded=true deleted=true")
		if _, ok := s.inFolder(s.donePath); ok {
			t.Fatal("note written after the checkpoint file was gone")
		}
		for _, op := range s.nt.take() {
			if strings.HasPrefix(op, "create:") {
				t.Fatalf("wrote %s", op)
			}
		}
	})
	t.Run("crash after the note was written", func(t *testing.T) {
		// The note reached the folder, but the record did not happen.
		s := newDoneSetup(t)
		s.nt.readBack = []byte("x")
		s.pin()
		s.nt.readBack = nil
		if _, ok := s.inFolder(s.donePath); !ok {
			t.Fatal("setup: note not in the folder")
		}
		s.nt.take()
		if err := s.finish(); err != nil {
			t.Fatal(err)
		}
		s.expectFinished()
		if ops := s.nt.take(); slices.Contains(ops, "create:"+s.donePath) {
			t.Fatalf("own note created again: %v", ops)
		}
	})
}

func TestCompletionNoteDeletesTheCheckpointOnlyAfterTheRecord(t *testing.T) {
	s := newDoneSetup(t)
	var recordedAtDelete []bool
	s.nt.onDelete = func(path string) {
		if path == s.ckpPath {
			recordedAtDelete = append(recordedAtDelete,
				queryString(t, s.b.conn, `SELECT quote(checkpoint_done_at) FROM sync_club`) != "NULL")
		}
	}
	s.pin()
	if !slices.Equal(recordedAtDelete, []bool{true}) {
		t.Fatalf("checkpoint file deleted with the note recorded: %v", recordedAtDelete)
	}
	s.expectFinished()
}

func TestCompletionNoteErrorPaths(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		name  string
		set   func(s *doneSetup)
		state string // after the failed attempt
	}{
		{"listing the note path", func(s *doneSetup) { s.nt.listErr[s.donePath] = broken }, "note=own recorded=false deleted=false"},
		{"reading the note path", func(s *doneSetup) {
			s.mem.Put(s.donePath, make([]byte, len(s.note)))
			s.nt.getErr[s.donePath] = broken
		}, "note=own recorded=false deleted=false"},
		{"deleting a foreign note", func(s *doneSetup) {
			s.mem.Put(s.donePath, []byte("foreign"))
			s.nt.deleteErr[s.donePath] = broken
		}, "note=own recorded=false deleted=false"},
		{"creating the note", func(s *doneSetup) { s.nt.createErr[s.donePath] = broken }, "note=own recorded=false deleted=false"},
		{"listing the checkpoint file", func(s *doneSetup) { s.nt.listErr[s.ckpPath] = broken }, "note=own recorded=true deleted=false"},
		{"deleting the checkpoint file", func(s *doneSetup) { s.nt.deleteErr[s.ckpPath] = broken }, "note=own recorded=true deleted=false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newDoneSetup(t)
			tc.set(s)
			// The first attempt's failure does not stop pinning.
			s.pin()
			s.expectState(tc.state)
			// A later attempt fails with the error and changes nothing.
			if err := s.finish(); !errors.Is(err, broken) {
				t.Fatalf("finish: %v", err)
			}
			s.expectState(tc.state)
			if _, ok := s.inFolder(s.ckpPath); !ok {
				t.Fatal("checkpoint file deleted although the attempt failed")
			}
			// Once the fault is gone, the next sync finishes.
			s.nt.listErr, s.nt.getErr, s.nt.deleteErr, s.nt.createErr = map[string]error{}, map[string]error{}, map[string]error{}, map[string]error{}
			s.nt.take()
			if err := s.finish(); err != nil {
				t.Fatal(err)
			}
			s.expectFinished()
			if tc.state == "note=own recorded=true deleted=false" {
				// Only the deletion was left; the note is not written again.
				if ops := s.nt.take(); !slices.Equal(ops, []string{"list:" + s.ckpPath, "delete:" + s.ckpPath}) {
					t.Fatalf("operations: %v", ops)
				}
			}
		})
	}
}

func TestCompletionNoteDatabaseErrors(t *testing.T) {
	for _, col := range []string{"checkpoint_done_at", "checkpoint_deleted_at"} {
		for name, raise := range raises {
			t.Run(col+"/"+name, func(t *testing.T) {
				s := newDoneSetup(t)
				s.exec(`CREATE TRIGGER done_fails BEFORE UPDATE OF ` + col + ` ON sync_club BEGIN SELECT ` + raise + `; END`)
				s.pin()
				before := s.doneState()
				if err := s.finish(); err == nil {
					t.Fatal("finish despite the trigger")
				}
				if after := s.doneState(); after != before {
					t.Fatalf("state changed by a failed step: %s, %s", before, after)
				}
				if col == "checkpoint_done_at" {
					if _, ok := s.inFolder(s.ckpPath); !ok {
						t.Fatal("checkpoint file deleted although the note was not recorded")
					}
				}
				s.exec(`DROP TRIGGER done_fails`)
				if err := s.finish(); err != nil {
					t.Fatal(err)
				}
				s.expectFinished()
			})
		}
	}
}

func TestCompletionNoteStoredWhenPinning(t *testing.T) {
	// The note is built once, in the statement that pins: a database error
	// there pins nothing and stores no note.
	s := newDoneSetup(t)
	s.exec(`CREATE TRIGGER pin_fails BEFORE UPDATE OF checkpoint_done ON sync_club BEGIN SELECT RAISE(ABORT, 'broken'); END`)
	if st, err := s.enter(s.code); err == nil || st != nil {
		t.Fatalf("enter = %+v, %v", st, err)
	}
	s.expectState("note=none recorded=false deleted=false")
	if queryString(t, s.b.conn, `SELECT quote(checkpoint_pinned_at) FROM sync_club`) != "NULL" || s.b.club.Status() != StatusJoining {
		t.Fatal("pinned without a note")
	}
	if _, ok := s.inFolder(s.donePath); ok {
		t.Fatal("note written without pinning")
	}
	s.exec(`DROP TRIGGER pin_fails`)
	s.expectPinned(s.b.club.JoinStep(ctx))
	s.expectFinished()
}

func TestCompletionNoteOfADevicePinnedBeforeTheNote(t *testing.T) {
	// A device that pinned with the app before the note has no stored
	// bytes: it builds the note on the next sync and writes it while the
	// checkpoint file is there.
	s := newDoneSetup(t)
	s.nt.createErr[s.donePath] = errors.New("disk full")
	s.pin()
	delete(s.nt.createErr, s.donePath)
	s.exec(`UPDATE sync_club SET checkpoint_done = NULL`)
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectFinished()

	t.Run("storing the note fails", func(t *testing.T) {
		s := newDoneSetup(t)
		s.nt.createErr[s.donePath] = errors.New("disk full")
		s.pin()
		delete(s.nt.createErr, s.donePath)
		s.exec(`UPDATE sync_club SET checkpoint_done = NULL`)
		s.exec(`CREATE TRIGGER store_fails BEFORE UPDATE OF checkpoint_done ON sync_club BEGIN SELECT RAISE(IGNORE); END`)
		if err := s.finish(); err == nil {
			t.Fatal("finish without a stored note")
		}
		if _, ok := s.inFolder(s.donePath); ok {
			t.Fatal("note written without storing it")
		}
		s.exec(`DROP TRIGGER store_fails`)
		if err := s.finish(); err != nil {
			t.Fatal(err)
		}
		s.expectFinished()
	})
}

func TestCompletionNoteOnlyForAPinnedCheckpoint(t *testing.T) {
	// A device that created its club has no note to write.
	s := newPinSetup(t)
	nt := newNoteTransport(s.mem)
	s.a.club.tr = nt
	if err := s.a.club.FinishJoin(ctx); err != nil {
		t.Fatal(err)
	}
	if ops := nt.take(); len(ops) != 0 {
		t.Fatalf("operations: %v", ops)
	}
}

func TestRestoreKeepsTheRecordedNote(t *testing.T) {
	// A backup from after pinning but before the note was recorded: the
	// restore keeps the record and the deletion.
	s := newDoneSetup(t)
	s.nt.createErr[s.donePath] = errors.New("disk full")
	s.pin()
	delete(s.nt.createErr, s.donePath)
	backup := backupOf(t, s.b.conn)
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	want := joinColumns(t, s.b.conn)

	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
}

func TestRestoreBeforePinningKeepsTheNote(t *testing.T) {
	s := newDoneSetup(t)
	backup := backupOf(t, s.b.conn)
	s.pin()
	want := joinColumns(t, s.b.conn)
	if !strings.Contains(want, fmt.Sprintf("%X", s.note)) {
		t.Fatalf("setup: note not in %s", want)
	}
	restored, reason := restoreOver(t, s.b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
}

func TestRestoreKeepsTheRecordOfTheSameCheckpoint(t *testing.T) {
	// The replaced database pinned the same checkpoint but has no record
	// (for example an older backup restored before); the backup recorded
	// the note and the deletion. On the tie the replaced database wins, and
	// only the same checkpoint body keeps the backup's record.
	s := newDoneSetup(t)
	s.nt.createErr[s.donePath] = errors.New("disk full")
	s.pin()
	replaced := openCopy(t, backupOf(t, s.b.conn))
	delete(s.nt.createErr, s.donePath)
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectFinished()
	want := joinColumns(t, s.b.conn)
	backup := backupOf(t, s.b.conn)

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := joinColumns(t, restored); got != want {
		t.Fatalf("checkpoint state after restore:\n%s\nwant\n%s", got, want)
	}
}

func TestRestoreDropsTheRecordOfAnotherCheckpoint(t *testing.T) {
	// The replaced database pinned another checkpoint body without a
	// record; the backup recorded its note and the deletion. On the tie the
	// replaced database wins, and the backup's record belongs to another
	// checkpoint: it is not kept.
	s := newDoneSetup(t)
	s.nt.createErr[s.donePath] = errors.New("disk full")
	s.pin()
	replaced := openCopy(t, backupOf(t, s.b.conn))
	// Another body that still decodes: the same JSON with a trailing space.
	if _, err := replaced.Exec(`UPDATE sync_club SET checkpoint_body = CAST(checkpoint_body || ' ' AS BLOB)`); err != nil {
		t.Fatal(err)
	}
	var otherBody []byte
	if err := replaced.QueryRow(`SELECT checkpoint_body FROM sync_club`).Scan(&otherBody); err != nil {
		t.Fatal(err)
	}
	delete(s.nt.createErr, s.donePath)
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectFinished()
	backup := backupOf(t, s.b.conn)

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	var body, done []byte
	var doneAt, deletedAt *string
	if err := restored.QueryRow(`SELECT checkpoint_body, checkpoint_done, checkpoint_done_at, checkpoint_deleted_at FROM sync_club`).
		Scan(&body, &done, &doneAt, &deletedAt); err != nil {
		t.Fatal(err)
	}
	// The replaced database's values: its body, its stored note, no record.
	if !bytes.Equal(body, otherBody) || !bytes.Equal(done, s.note) || doneAt != nil || deletedAt != nil {
		t.Fatalf("after restore: replaced body %v, own note %v, done_at %v, deleted_at %v",
			bytes.Equal(body, otherBody), bytes.Equal(done, s.note), doneAt != nil, deletedAt != nil)
	}
}

func TestRememberedMarksKeepTheNoteState(t *testing.T) {
	// Marks remembered by a blocked restore keep the note, its record and
	// the deletion (JSON round trip).
	s := newDoneSetup(t)
	s.pin()
	s.expectFinished()
	other := newPinSetup(t)
	insertOwnMarks(t, other.b.conn, s.b.conn)
	m, err := readRemembered(ctx, other.b.conn)
	if err != nil || m == nil || m.Join == nil {
		t.Fatalf("remembered: %+v, %v", m, err)
	}
	doneAt := queryString(t, s.b.conn, `SELECT checkpoint_done_at FROM sync_club`)
	deletedAt := queryString(t, s.b.conn, `SELECT checkpoint_deleted_at FROM sync_club`)
	if !bytes.Equal(m.Join.Done, s.note) || m.Join.DoneAt == nil || *m.Join.DoneAt != doneAt ||
		m.Join.DeletedAt == nil || *m.Join.DeletedAt != deletedAt {
		t.Fatalf("remembered note state: %x, %v, %v", m.Join.Done, m.Join.DoneAt, m.Join.DeletedAt)
	}
}

func TestCompletionNoteNotWrittenForAFailedJoin(t *testing.T) {
	// The replaced database holds a failed join, the backup a pinned
	// checkpoint whose note is not yet written. The failure wins the
	// restore, and the pin stays next to it: no note is built, written or
	// recorded for it.
	s := newDoneSetup(t)
	replaced := openCopy(t, backupOf(t, s.b.conn))
	if _, err := replaced.Exec(`UPDATE sync_club SET join_failed = ?`, JoinFailedSeveralFiles); err != nil {
		t.Fatal(err)
	}
	s.nt.createErr[s.donePath] = errors.New("disk full")
	s.pin()
	delete(s.nt.createErr, s.donePath)
	backup := backupOf(t, s.b.conn)

	restored, reason := restoreOver(t, replaced, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if queryString(t, restored, `SELECT join_failed FROM sync_club`) != JoinFailedSeveralFiles ||
		queryString(t, restored, `SELECT quote(checkpoint_pinned_at) FROM sync_club`) == "NULL" {
		t.Fatalf("setup: %s", joinColumns(t, restored))
	}
	c := s.reopen(restored)
	c.tr = s.nt
	s.nt.take()
	c.mu.Lock()
	err := c.finishJoin(ctx, false)
	c.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if err := c.FinishJoin(ctx); err != nil && !errors.Is(err, ErrNoClub) && !errors.Is(err, ErrSyncBlocked) {
		t.Fatal(err)
	}
	if ops := s.nt.take(); len(ops) != 0 {
		t.Fatalf("operations on checkpoints/ after a failed join: %v", ops)
	}
	if _, ok := s.inFolder(s.donePath); ok {
		t.Fatal("note written for a failed join")
	}
	if got := queryString(t, restored, `SELECT quote(checkpoint_done) || quote(checkpoint_done_at) || quote(checkpoint_deleted_at) FROM sync_club`); got != "NULLNULLNULL" {
		t.Fatalf("note state after a failed join: %s", got)
	}
}

func TestCompletionNoteWithADirectoryAtTheCheckpointPath(t *testing.T) {
	// A folder writer puts a non-empty directory at the checkpoint path
	// after the note was recorded: it cannot be deleted, and readers ignore
	// it, so the deletion is recorded without it.
	s := newDoneSetup(t)
	swapped := false
	s.nt.onDelete = func(path string) {
		if path == s.ckpPath && !swapped {
			swapped = true
			s.nt.makeDir(path)
		}
	}
	s.pin()
	s.expectState("note=own recorded=true deleted=false")
	s.nt.take()
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectState("note=own recorded=true deleted=true")
	if ops := s.nt.take(); slices.Contains(ops, "delete:"+s.ckpPath) {
		t.Fatalf("deleted the directory: %v", ops)
	}
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	if ops := s.nt.take(); len(ops) != 0 {
		t.Fatalf("operations after the deletion was recorded: %v", ops)
	}
}

func TestCompletionNoteWithADirectoryAtTheNotePath(t *testing.T) {
	// A directory at the note path is not listed, takes the path and
	// cannot be read: the note stays unconfirmed, without an error on every
	// sync, and the checkpoint file stays.
	s := newDoneSetup(t)
	s.nt.dirs[s.donePath] = true
	s.pin()
	for range 2 {
		if err := s.finish(); err != nil {
			t.Fatal(err)
		}
		s.expectState("note=own recorded=false deleted=false")
		if _, ok := s.inFolder(s.ckpPath); !ok {
			t.Fatal("checkpoint file deleted without a confirmed note")
		}
	}
	delete(s.nt.dirs, s.donePath)
	if err := s.finish(); err != nil {
		t.Fatal(err)
	}
	s.expectFinished()
}
