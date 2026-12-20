package club

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// receiveSetup is a club of admin device a and joining device b on a shared
// in-memory folder, with b's clock under test control.
type receiveSetup struct {
	t    *testing.T
	mem  *transport.Memory
	a, b *node
	now  time.Time
}

var receiveStart = time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)

// newReceiveSetup lets b join a's club. With approve, a approves b and b
// refreshes, so its chain lists it active.
func newReceiveSetup(t *testing.T, approve bool) *receiveSetup {
	t.Helper()
	mem := transport.NewMemory()
	s := &receiveSetup{t: t, mem: mem, a: newNode(t, "a", mem), b: newNode(t, "b", mem), now: receiveStart}
	s.a.create("TSV Beispielstadt e.V.").Wipe()
	s.b.join(s.a.invite("board"))
	s.b.club.Now = func() time.Time { return s.now }
	if approve {
		if _, err := s.a.club.Approve(ctx, s.b.dev.ID); err != nil {
			t.Fatal(err)
		}
		s.refreshJoining()
	}
	return s
}

// refreshJoining refreshes b and keeps it joining. ADR 0005 section 5
// leaves the status "joining" until the checkpoint is pinned, also when an
// ACL version lists the device active; today's join flow does not do that
// yet and turns an approved device into a member at once, so the tests set
// the status the join flow will keep.
func (s *receiveSetup) refreshJoining() {
	s.t.Helper()
	s.b.refresh()
	s.b.club.status = StatusJoining
}

// checkpoint returns an honest checkpoint for b, changed by edit.
func (s *receiveSetup) checkpoint(edit func(*checkpoint.Checkpoint)) *checkpoint.Checkpoint {
	s.t.Helper()
	nonce, err := checkpoint.NewNonce()
	if err != nil {
		s.t.Fatal(err)
	}
	c := &checkpoint.Checkpoint{
		ClubID:      s.a.club.Genesis().ClubID,
		RootSignPub: s.a.club.Genesis().RootPub(),
		DeviceID:    s.b.dev.ID,
		Author:      s.a.dev.ID,
		CreatedHLC:  "0000019a1b2c-0005",
		Nonce:       nonce,
		ACL:         checkpoint.ACLRef{Version: 2, Hash: sha256.Sum256([]byte("acl version 2"))},
		Scopes:      map[db.Scope]checkpoint.Scope{},
	}
	copy(c.RequestHash[:], storedRequestHash(s.t, s.b))
	if edit != nil {
		edit(c)
	}
	return c
}

// file returns the encrypted checkpoint file of c, signed by a.
func (s *receiveSetup) file(c *checkpoint.Checkpoint) []byte {
	s.t.Helper()
	plain, err := checkpoint.Sign(c, s.a.dev.Sign)
	if err != nil {
		s.t.Fatal(err)
	}
	return s.encrypt(plain)
}

// encrypt encrypts any plaintext to b, as a folder writer can.
func (s *receiveSetup) encrypt(plain []byte) []byte {
	s.t.Helper()
	ct, err := checkpoint.Encrypt(plain, s.b.dev.AgeRecipient())
	if err != nil {
		s.t.Fatal(err)
	}
	return ct
}

// rawFrame frames body without a valid signature: the checks before
// fixing do not look at it.
func rawFrame(body []byte) []byte {
	out := []byte(checkpoint.Magic)
	out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
	out = append(out, body...)
	return append(out, make([]byte, 64)...)
}

func (s *receiveSetup) path(id string) string { return layout.CheckpointPath(s.b.dev.ID, id) }

func (s *receiveSetup) newPath() string {
	s.t.Helper()
	id, err := checkpoint.NewID()
	if err != nil {
		s.t.Fatal(err)
	}
	return s.path(id)
}

func (s *receiveSetup) receive() *CheckpointStatus {
	s.t.Helper()
	st, err := s.b.club.ReceiveCheckpoint(ctx)
	if err != nil {
		s.t.Fatalf("receive: %v", err)
	}
	return st
}

func (s *receiveSetup) expect(st *CheckpointStatus, state, reason string) {
	s.t.Helper()
	if st.State != state || st.Reason != reason {
		s.t.Fatalf("status %+v, want state %q reason %q", st, state, reason)
	}
	if (state == CheckpointFixed) != (st.Receipt != "") {
		s.t.Fatalf("receipt %q in state %s", st.Receipt, st.State)
	}
	if state == CheckpointFailed && st.SecurityWarning != (reason != JoinFailedNoCheckpoint) {
		s.t.Fatalf("security warning %v for reason %s", st.SecurityWarning, reason)
	}
	// The stored state reads back the same.
	stored, err := s.b.club.CheckpointStatus(ctx)
	if err != nil {
		s.t.Fatal(err)
	}
	if stored.State != st.State || stored.Reason != st.Reason || stored.Receipt != st.Receipt || stored.SecurityWarning != st.SecurityWarning {
		s.t.Fatalf("stored status %+v, returned %+v", stored, st)
	}
}

type fixedRow struct {
	path      sql.NullString
	hash      []byte
	plaintext []byte
	receipt   sql.NullString
	fixedAt   sql.NullString
}

func (s *receiveSetup) fixed() fixedRow {
	s.t.Helper()
	var r fixedRow
	if err := s.b.conn.QueryRow(`SELECT checkpoint_path, checkpoint_file_hash, checkpoint_plaintext, checkpoint_receipt, checkpoint_fixed_at FROM sync_club WHERE id = 1`).
		Scan(&r.path, &r.hash, &r.plaintext, &r.receipt, &r.fixedAt); err != nil {
		s.t.Fatal(err)
	}
	return r
}

func (s *receiveSetup) expectNothingFixed() {
	s.t.Helper()
	if r := s.fixed(); r.path.Valid || r.hash != nil || r.plaintext != nil || r.receipt.Valid || r.fixedAt.Valid {
		s.t.Fatalf("a file was fixed: %+v", r)
	}
}

func TestCheckpointWaitsForAFile(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.expect(s.receive(), CheckpointWaiting, "")
	// Files of other devices and other names do not count.
	other := newNode(t, "c", s.mem)
	s.mem.Put(layout.CheckpointPath(other.dev.ID, "0123456789abcdef0123456789abcdef"), s.file(s.checkpoint(nil)))
	s.mem.Put(layout.CheckpointDir(s.b.dev.ID)+"0123456789abcdef0123456789abcdef (1).ckp", s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointWaiting, "")
	s.expectNothingFixed()
}

func TestCheckpointFixesTheOneFile(t *testing.T) {
	s := newReceiveSetup(t, true)
	c := s.checkpoint(nil)
	plain, err := checkpoint.Sign(c, s.a.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	ct := s.encrypt(plain)
	path := s.newPath()
	dir := layout.CheckpointDir(s.b.dev.ID)
	// Ignored names next to the one checkpoint file.
	s.mem.Put(dir+".DS_Store", []byte("finder"))
	s.mem.Put(dir+transport.TempPrefix+"0011223344556677", ct[:10])
	s.mem.Put(path[:len(path)-len(".ckp")]+" (1).ckp", s.file(s.checkpoint(nil)))
	s.mem.Put(dir+"0123456789ABCDEF0123456789ABCDEF.ckp", s.file(s.checkpoint(nil)))
	s.mem.Put(layout.CheckpointDonePath(s.b.dev.ID, "0123456789abcdef0123456789abcdef"), []byte("note"))
	s.mem.Put(path, ct)

	st := s.receive()
	s.expect(st, CheckpointFixed, "")
	if st.Receipt != checkpoint.Receipt(ct) {
		t.Fatalf("receipt %s, want %s", st.Receipt, checkpoint.Receipt(ct))
	}
	r := s.fixed()
	want := sha256.Sum256(ct)
	if r.path.String != path || !bytes.Equal(r.hash, want[:]) || !bytes.Equal(r.plaintext, plain) {
		t.Fatalf("fixed %q %x, plaintext equal %v", r.path.String, r.hash, bytes.Equal(r.plaintext, plain))
	}
	if at, ok := db.ParseTime(r.fixedAt.String); !ok || !at.Equal(receiveStart) {
		t.Fatalf("fixed at %q", r.fixedAt.String)
	}

	// Later polls keep the fixed file; it is only checked, not replaced.
	s.now = s.now.Add(time.Hour)
	s.expect(s.receive(), CheckpointFixed, "")
	if s.fixed().path.String != path {
		t.Fatal("fixed path changed")
	}
}

// TestCheckpointNoReceiptBeforeFixing checks that a waiting or transferring
// device has no receipt, also before it was approved.
func TestCheckpointNoReceiptBeforeFixing(t *testing.T) {
	s := newReceiveSetup(t, false)
	st, err := s.b.club.CheckpointStatus(ctx)
	if err != nil || st.State != CheckpointWaiting || st.Receipt != "" {
		t.Fatalf("status %+v, %v", st, err)
	}
	ct := s.file(s.checkpoint(nil))
	s.mem.Put(s.newPath(), ct[:len(ct)-5])
	s.expect(s.receive(), CheckpointTransferring, "")
}

// TestCheckpointFixesBeforeApprovalIsSeen checks that a file that arrives
// before the ACL version admitting the device is fixed all the same.
func TestCheckpointFixesBeforeApprovalIsSeen(t *testing.T) {
	s := newReceiveSetup(t, false)
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFixed, "")
}

func TestCheckpointSeveralFilesFailBeforeFixing(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFailed, JoinFailedSeveralFiles)
	s.expectNothingFixed()

	// A failed join stays failed, also when only one valid file is left.
	files, _ := s.mem.List(ctx, layout.CheckpointDir(s.b.dev.ID))
	s.mem.Delete(ctx, files[0].Path)
	s.expect(s.receive(), CheckpointFailed, JoinFailedSeveralFiles)
	s.expectNothingFixed()
}

// TestCheckpointIncompleteFileCompletes checks the re-read of a file that is
// still being synced: no read before it is due, and the complete file is
// fixed on the re-read. The re-read state survives reopening the club.
func TestCheckpointIncompleteFileCompletes(t *testing.T) {
	s := newReceiveSetup(t, true)
	ct := s.file(s.checkpoint(nil))
	path := s.newPath()
	s.mem.Put(path, ct[:len(ct)/2])
	st := s.receive()
	s.expect(st, CheckpointTransferring, "")
	if !st.NextRead.Equal(receiveStart.Add(time.Minute)) {
		t.Fatalf("next read %v", st.NextRead)
	}

	// Complete now, but the re-read is not due yet.
	s.mem.Put(path, ct)
	s.now = s.now.Add(59 * time.Second)
	s.expect(s.receive(), CheckpointTransferring, "")
	s.expectNothingFixed()

	reopened, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	reopened.Now = func() time.Time { return s.now }
	reopened.status = StatusJoining // as refreshJoining
	s.b.club = reopened
	if st, err := reopened.CheckpointStatus(ctx); err != nil || st.State != CheckpointTransferring {
		t.Fatalf("after reopening: %+v, %v", st, err)
	}

	s.now = receiveStart.Add(time.Minute)
	st = s.receive()
	s.expect(st, CheckpointFixed, "")
	if st.Receipt != checkpoint.Receipt(ct) {
		t.Fatal("receipt of another file")
	}
	var count int
	var rereadPath, rereadAt sql.NullString
	if err := s.b.conn.QueryRow(`SELECT checkpoint_reread_path, checkpoint_reread_count, checkpoint_reread_at FROM sync_club`).Scan(&rereadPath, &count, &rereadAt); err != nil {
		t.Fatal(err)
	}
	if rereadPath.Valid || count != 0 || rereadAt.Valid {
		t.Fatalf("re-read state left after fixing: %v %d %v", rereadPath, count, rereadAt)
	}
}

// TestCheckpointUnreadableFails checks the re-reads after 1, 2, 4, 8 and 16
// minutes for each kind of check-1 failure, and that the join fails only
// after the last one.
func TestCheckpointUnreadableFails(t *testing.T) {
	cases := map[string]func(s *receiveSetup) []byte{
		"too large": func(*receiveSetup) []byte { return make([]byte, checkpoint.MaxFileSize+1) },
		"not age":   func(*receiveSetup) []byte { return []byte("not an age file") },
		"truncated": func(s *receiveSetup) []byte {
			ct := s.file(s.checkpoint(nil))
			return ct[:len(ct)-1]
		},
		"wrong magic": func(s *receiveSetup) []byte {
			plain := rawFrame([]byte(`{}`))
			copy(plain, "XXXX")
			return s.encrypt(plain)
		},
		"wrong length": func(s *receiveSetup) []byte {
			plain, err := checkpoint.Sign(s.checkpoint(nil), s.a.dev.Sign)
			if err != nil {
				s.t.Fatal(err)
			}
			return s.encrypt(plain[:len(plain)-1])
		},
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			s := newReceiveSetup(t, true)
			s.mem.Put(s.newPath(), content(s))
			s.expect(s.receive(), CheckpointTransferring, "")
			for _, wait := range []time.Duration{1, 2, 4, 8} {
				// Not due yet: nothing happens.
				s.now = s.now.Add(wait*time.Minute - time.Second)
				s.expect(s.receive(), CheckpointTransferring, "")
				s.now = s.now.Add(time.Second)
				s.expect(s.receive(), CheckpointTransferring, "")
			}
			s.now = s.now.Add(16*time.Minute - time.Second)
			s.expect(s.receive(), CheckpointTransferring, "")
			s.now = s.now.Add(time.Second)
			s.expect(s.receive(), CheckpointFailed, JoinFailedUnreadable)
			s.expectNothingFixed()
		})
	}
}

// TestCheckpointRereadsAreInjectable checks a test schedule.
func TestCheckpointRereadsAreInjectable(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.b.club.CheckpointRereads = []time.Duration{time.Second}
	s.mem.Put(s.newPath(), []byte("broken"))
	s.expect(s.receive(), CheckpointTransferring, "")
	s.now = s.now.Add(time.Second)
	s.expect(s.receive(), CheckpointFailed, JoinFailedUnreadable)
}

// TestCheckpointRereadOfVanishedFile checks that a file that disappears
// while it is re-read counts as a failed read.
func TestCheckpointRereadOfVanishedFile(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.b.club.CheckpointRereads = []time.Duration{time.Minute}
	path := s.newPath()
	s.mem.Put(path, []byte("broken"))
	s.expect(s.receive(), CheckpointTransferring, "")
	s.mem.Delete(ctx, path)
	s.now = s.now.Add(time.Minute)
	s.expect(s.receive(), CheckpointFailed, JoinFailedUnreadable)
}

// TestCheckpointOtherFileDuringRereads checks that another checkpoint name
// that appears while a file is re-read fails the join: only the path read
// first is a candidate.
func TestCheckpointOtherFileDuringRereads(t *testing.T) {
	s := newReceiveSetup(t, true)
	path := s.newPath()
	s.mem.Put(path, []byte("broken"))
	s.expect(s.receive(), CheckpointTransferring, "")
	s.mem.Delete(ctx, path)
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFailed, JoinFailedSeveralFiles)
	s.expectNothingFixed()
}

// TestCheckpointInvalidFailsAtOnce checks that a complete, decryptable file
// an honest admin never writes fails the join without re-reads.
func TestCheckpointInvalidFailsAtOnce(t *testing.T) {
	cases := map[string]func(s *receiveSetup) []byte{
		"not json": func(s *receiveSetup) []byte { return s.encrypt(rawFrame([]byte(`{"type":`))) },
		"unknown key": func(s *receiveSetup) []byte {
			body, err := s.checkpoint(nil).MarshalBody()
			if err != nil {
				s.t.Fatal(err)
			}
			return s.encrypt(rawFrame(append(body[:len(body)-1], []byte(`,"extra":1}`)...)))
		},
		"wrong type": func(s *receiveSetup) []byte {
			body, err := s.checkpoint(nil).MarshalBody()
			if err != nil {
				s.t.Fatal(err)
			}
			return s.encrypt(rawFrame(bytes.Replace(body, []byte(`"ocm.checkpoint"`), []byte(`"ocm.checkpoint-done"`), 1)))
		},
		"wrong v": func(s *receiveSetup) []byte {
			body, err := s.checkpoint(nil).MarshalBody()
			if err != nil {
				s.t.Fatal(err)
			}
			return s.encrypt(rawFrame(bytes.Replace(body, []byte(`"v":1`), []byte(`"v":2`), 1)))
		},
		"other device": func(s *receiveSetup) []byte {
			return s.file(s.checkpoint(func(c *checkpoint.Checkpoint) { c.DeviceID = s.a.dev.ID }))
		},
		"other request": func(s *receiveSetup) []byte {
			return s.file(s.checkpoint(func(c *checkpoint.Checkpoint) { c.RequestHash[0] ^= 1 }))
		},
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			s := newReceiveSetup(t, true)
			s.mem.Put(s.newPath(), content(s))
			s.expect(s.receive(), CheckpointFailed, JoinFailedInvalid)
			s.expectNothingFixed()
		})
	}
}

// TestCheckpointChangesAfterFixing checks the deviations after a file was
// fixed: another name, a second file or other bytes at the fixed path fail
// the join; a fixed file that only disappears changes nothing.
func TestCheckpointChangesAfterFixing(t *testing.T) {
	fix := func(t *testing.T) (*receiveSetup, string, []byte) {
		s := newReceiveSetup(t, true)
		ct := s.file(s.checkpoint(nil))
		path := s.newPath()
		s.mem.Put(path, ct)
		s.expect(s.receive(), CheckpointFixed, "")
		return s, path, ct
	}
	expectKept := func(s *receiveSetup, path string, ct []byte) {
		s.t.Helper()
		r := s.fixed()
		want := sha256.Sum256(ct)
		if r.path.String != path || !bytes.Equal(r.hash, want[:]) {
			s.t.Fatalf("fixed file changed: %+v", r)
		}
	}

	t.Run("disappears", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Delete(ctx, path)
		s.expect(s.receive(), CheckpointFixed, "")
		expectKept(s, path, ct)
	})
	t.Run("second file", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
		s.expect(s.receive(), CheckpointFailed, JoinFailedSwapped)
		expectKept(s, path, ct)
	})
	t.Run("swapped name", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Delete(ctx, path)
		s.mem.Put(s.newPath(), ct)
		s.expect(s.receive(), CheckpointFailed, JoinFailedSwapped)
		expectKept(s, path, ct)
	})
	t.Run("other bytes", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Put(path, s.file(s.checkpoint(nil)))
		s.expect(s.receive(), CheckpointFailed, JoinFailedSwapped)
		expectKept(s, path, ct)
	})
	t.Run("too large at the fixed path", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Put(path, make([]byte, checkpoint.MaxFileSize+1))
		s.expect(s.receive(), CheckpointFailed, JoinFailedSwapped)
		expectKept(s, path, ct)
	})
	t.Run("ignored names", func(t *testing.T) {
		s, path, ct := fix(t)
		s.mem.Put(path[:len(path)-len(".ckp")]+" (1).ckp", []byte("conflict copy"))
		s.mem.Put(layout.CheckpointDir(s.b.dev.ID)+".DS_Store", []byte("finder"))
		s.expect(s.receive(), CheckpointFixed, "")
		expectKept(s, path, ct)
	})
}

// TestCheckpointFileDeadline checks the 14 days for a file, counted from
// when the device first saw itself active.
func TestCheckpointFileDeadline(t *testing.T) {
	s := newReceiveSetup(t, false)
	// Not yet approved: the ordinary wait for approval, no deadline.
	s.expect(s.receive(), CheckpointWaiting, "")
	s.now = s.now.Add(30 * 24 * time.Hour)
	s.expect(s.receive(), CheckpointWaiting, "")
	var seen sql.NullString
	if err := s.b.conn.QueryRow(`SELECT join_active_seen_at FROM sync_club`).Scan(&seen); err != nil || seen.Valid {
		t.Fatalf("active seen before approval: %v, %v", seen, err)
	}

	if _, err := s.a.club.Approve(ctx, s.b.dev.ID); err != nil {
		t.Fatal(err)
	}
	s.refreshJoining()
	activeAt := s.now
	s.expect(s.receive(), CheckpointWaiting, "")
	if err := s.b.conn.QueryRow(`SELECT join_active_seen_at FROM sync_club`).Scan(&seen); err != nil {
		t.Fatal(err)
	}
	if at, ok := db.ParseTime(seen.String); !ok || !at.Equal(activeAt) {
		t.Fatalf("active seen at %q, want %v", seen.String, activeAt)
	}

	// The first time stays; later polls do not move it.
	s.now = activeAt.Add(14*24*time.Hour - time.Second)
	s.expect(s.receive(), CheckpointWaiting, "")
	s.now = activeAt.Add(14 * 24 * time.Hour)
	s.expect(s.receive(), CheckpointFailed, JoinFailedNoCheckpoint)

	// A file that arrives later is not fixed.
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFailed, JoinFailedNoCheckpoint)
	s.expectNothingFixed()
}

// TestCheckpointFixedBeforeDeadline checks that a file fixed in time is not
// affected by the deadline for a file.
func TestCheckpointFixedBeforeDeadline(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.expect(s.receive(), CheckpointWaiting, "")
	s.now = s.now.Add(13 * 24 * time.Hour)
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFixed, "")
	s.now = s.now.Add(2 * 24 * time.Hour)
	s.expect(s.receive(), CheckpointFixed, "")
}

// TestCheckpointNeedsAJoinRequest checks that a device without a stored
// join request (it created the club, or joined with an older app) does not
// look for a checkpoint.
func TestCheckpointNeedsAJoinRequest(t *testing.T) {
	s := newReceiveSetup(t, true)
	if _, err := s.a.club.ReceiveCheckpoint(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("receive on the creating device: %v", err)
	}
	if _, err := s.a.club.CheckpointStatus(ctx); !errors.Is(err, ErrNoJoinRequestHash) {
		t.Fatalf("status on the creating device: %v", err)
	}
	// A joining device without a stored request (an older app).
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET join_request_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.club.ReceiveCheckpoint(ctx); !errors.Is(err, ErrNoJoinRequestHash) {
		t.Fatalf("receive without a request: %v", err)
	}
}

// TestCheckpointOnlyWhileJoining checks that a device that already is a
// member (it joined with today's flow and kept its join request hash)
// never looks for a checkpoint and never stores a failed join, whatever
// the folder holds and however much time passed.
func TestCheckpointOnlyWhileJoining(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.b.refresh() // today's flow: approved means member
	if s.b.club.Status() != StatusMember || len(storedRequestHash(t, s.b)) != sha256.Size {
		t.Fatalf("status %s", s.b.club.Status())
	}
	before := s.state()
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.mem.Put(s.newPath(), []byte("broken"))
	for _, at := range []time.Time{receiveStart, receiveStart.Add(30 * 24 * time.Hour)} {
		s.now = at
		if _, err := s.b.club.ReceiveCheckpoint(ctx); !errors.Is(err, ErrNotJoining) {
			t.Fatalf("receive on a member: %v", err)
		}
	}
	if after := s.state(); after != before {
		t.Fatalf("state changed: %s -> %s", before, after)
	}
	if failed := queryString(t, s.b.conn, `SELECT join_failed FROM sync_club`); failed != "" {
		t.Fatalf("join failed %q on a member", failed)
	}
}

// TestCheckpointReceiveLeavesJoinFlow checks that receiving a checkpoint
// does not change the status, the ACL or the request of today's join flow.
func TestCheckpointReceiveLeavesJoinFlow(t *testing.T) {
	s := newReceiveSetup(t, false)
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.expect(s.receive(), CheckpointFixed, "")
	if s.b.club.Status() != StatusJoining {
		t.Fatalf("status %s", s.b.club.Status())
	}
	if _, err := s.mem.Get(ctx, layout.RequestPath(s.b.dev.ID)); err != nil {
		t.Fatalf("request: %v", err)
	}
	if _, err := s.a.club.Approve(ctx, s.b.dev.ID); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if s.b.club.Status() != StatusMember {
		t.Fatalf("status after approval %s", s.b.club.Status())
	}
}
