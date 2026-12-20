package club

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The error paths of ReceiveCheckpoint: an error is returned for storage
// and database failures only, and it changes no stored state. Once the
// failure is gone, the next step goes on as if it had not happened.

// faultTransport injects storage errors into List and GetLimited. With
// grown, List reports every file as empty: the file grew after it was
// listed.
type faultTransport struct {
	transport.Transport
	listErr, getErr error
	grown           bool
}

func (f *faultTransport) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	files, err := f.Transport.List(ctx, prefix)
	if f.grown {
		for i := range files {
			files[i].Size = 0
		}
	}
	return files, err
}

func (f *faultTransport) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if f.getErr != nil {
		return nil, f.getErr
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// faults puts a faultTransport between b and the folder.
func (s *receiveSetup) faults() *faultTransport {
	f := &faultTransport{Transport: s.mem}
	s.b.club.tr = f
	return f
}

// state is every stored column of receiving the checkpoint.
func (s *receiveSetup) state() string {
	s.t.Helper()
	return queryString(s.t, s.b.conn, `SELECT quote(join_active_seen_at) || '|' || quote(checkpoint_path) || '|' ||
		quote(checkpoint_file_hash) || '|' || quote(checkpoint_plaintext) || '|' || quote(checkpoint_receipt) || '|' ||
		quote(checkpoint_fixed_at) || '|' || quote(checkpoint_reread_path) || '|' || quote(checkpoint_reread_count) || '|' ||
		quote(checkpoint_reread_at) || '|' || quote(join_failed) FROM sync_club WHERE id = 1`)
}

// failing expects ReceiveCheckpoint to fail (with wantErr, if not nil) and
// to leave the stored state as it was.
func (s *receiveSetup) failing(wantErr error) {
	s.t.Helper()
	before := s.state()
	st, err := s.b.club.ReceiveCheckpoint(ctx)
	if err == nil || (wantErr != nil && !errors.Is(err, wantErr)) {
		s.t.Fatalf("receive = %+v, %v; want error %v", st, err, wantErr)
	}
	if st != nil {
		s.t.Fatalf("status %+v next to error %v", st, err)
	}
	if after := s.state(); after != before {
		s.t.Fatalf("state changed by a failed step:\n%s\n%s", before, after)
	}
}

func (s *receiveSetup) exec(query string) {
	s.t.Helper()
	if _, err := s.b.conn.Exec(query); err != nil {
		s.t.Fatal(err)
	}
}

func (s *receiveSetup) rereadCount() int {
	s.t.Helper()
	return queryInt(s.t, s.b.conn, `SELECT checkpoint_reread_count FROM sync_club`)
}

var errStorage = errors.New("storage offline")

// seen lets b note that it saw itself active, the one thing a step stores
// before it reads the folder.
func (s *receiveSetup) seen() {
	s.t.Helper()
	s.expect(s.receive(), CheckpointWaiting, "")
	if queryString(s.t, s.b.conn, `SELECT join_active_seen_at FROM sync_club`) == "" {
		s.t.Fatal("active time not stored")
	}
}

// TestCheckpointActiveTimeKeptOnStorageError checks that a step that fails
// to read the folder still notes when the device first saw itself active:
// that time is true whatever the folder holds.
func TestCheckpointActiveTimeKeptOnStorageError(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.faults().listErr = errStorage
	if _, err := s.b.club.ReceiveCheckpoint(ctx); !errors.Is(err, errStorage) {
		t.Fatalf("receive: %v", err)
	}
	if queryString(t, s.b.conn, `SELECT join_active_seen_at FROM sync_club`) == "" {
		t.Fatal("active time not stored")
	}
	s.expectNothingFixed()
}

func TestCheckpointStorageErrorsBeforeFixing(t *testing.T) {
	s := newReceiveSetup(t, true)
	f := s.faults()
	s.seen()
	ct := s.file(s.checkpoint(nil))
	path := s.newPath()
	s.mem.Put(path, ct)

	f.listErr = errStorage
	s.failing(errStorage)
	f.listErr, f.getErr = nil, errStorage
	s.failing(errStorage)
	s.expectNothingFixed()

	// The same file is fixed once the folder can be read again.
	f.getErr = nil
	s.expect(s.receive(), CheckpointFixed, "")
	if s.fixed().path.String != path {
		t.Fatal("other path fixed")
	}
}

// TestCheckpointStorageErrorsDuringRereads checks that a storage error while
// a file is re-read consumes no re-read.
func TestCheckpointStorageErrorsDuringRereads(t *testing.T) {
	s := newReceiveSetup(t, true)
	f := s.faults()
	ct := s.file(s.checkpoint(nil))
	path := s.newPath()
	s.mem.Put(path, ct[:len(ct)-1])
	s.expect(s.receive(), CheckpointTransferring, "")
	if n := s.rereadCount(); n != 1 {
		t.Fatalf("re-read count %d", n)
	}

	s.now = s.now.Add(time.Minute)
	f.listErr = errStorage
	s.failing(errStorage)
	f.listErr, f.getErr = nil, errStorage
	s.failing(errStorage)

	f.getErr = nil
	s.mem.Put(path, ct)
	s.expect(s.receive(), CheckpointFixed, "")
}

func TestCheckpointStorageErrorsAfterFixing(t *testing.T) {
	s := newReceiveSetup(t, true)
	f := s.faults()
	ct := s.file(s.checkpoint(nil))
	s.mem.Put(s.newPath(), ct)
	s.expect(s.receive(), CheckpointFixed, "")

	f.listErr = errStorage
	s.failing(errStorage)
	f.listErr, f.getErr = nil, errStorage
	s.failing(errStorage)

	f.getErr = nil
	s.expect(s.receive(), CheckpointFixed, "")
}

// TestCheckpointFileGrewAfterList checks a file that List reports small but
// that is larger than the limit when it is read: before fixing it is read
// again later, after fixing the fixed path holds other bytes.
func TestCheckpointFileGrewAfterList(t *testing.T) {
	t.Run("before fixing", func(t *testing.T) {
		s := newReceiveSetup(t, true)
		s.faults().grown = true
		s.mem.Put(s.newPath(), make([]byte, checkpoint.MaxFileSize+1))
		s.expect(s.receive(), CheckpointTransferring, "")
		if n := s.rereadCount(); n != 1 {
			t.Fatalf("re-read count %d", n)
		}
		s.expectNothingFixed()
	})
	t.Run("after fixing", func(t *testing.T) {
		s := newReceiveSetup(t, true)
		s.faults().grown = true
		path := s.newPath()
		s.mem.Put(path, s.file(s.checkpoint(nil)))
		s.expect(s.receive(), CheckpointFixed, "")
		s.mem.Put(path, make([]byte, checkpoint.MaxFileSize+1))
		s.expect(s.receive(), CheckpointFailed, JoinFailedSwapped)
	})
}

func TestCheckpointDatabaseErrorWhenSeenActive(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.exec(`CREATE TRIGGER seen_fails BEFORE UPDATE OF join_active_seen_at ON sync_club BEGIN SELECT RAISE(ABORT, 'seen broken'); END`)
	s.failing(nil)
	s.exec(`DROP TRIGGER seen_fails`)
	s.expect(s.receive(), CheckpointWaiting, "")
	if queryString(t, s.b.conn, `SELECT join_active_seen_at FROM sync_club`) == "" {
		t.Fatal("active time not stored after the retry")
	}
}

func TestCheckpointDatabaseErrorWhenFixing(t *testing.T) {
	for name, raise := range map[string]string{
		"error":      `RAISE(ABORT, 'fix broken')`,
		"no row hit": `RAISE(IGNORE)`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newReceiveSetup(t, true)
			s.seen()
			ct := s.file(s.checkpoint(nil))
			path := s.newPath()
			s.mem.Put(path, ct)
			s.exec(`CREATE TRIGGER fix_fails BEFORE UPDATE OF checkpoint_path ON sync_club BEGIN SELECT ` + raise + `; END`)
			s.failing(nil)
			s.expectNothingFixed()

			s.exec(`DROP TRIGGER fix_fails`)
			st := s.receive()
			s.expect(st, CheckpointFixed, "")
			if s.fixed().path.String != path || st.Receipt != checkpoint.Receipt(ct) {
				t.Fatal("another file fixed after the retry")
			}
		})
	}
}

func TestCheckpointDatabaseErrorWhenRereading(t *testing.T) {
	for name, raise := range map[string]string{
		"error":      `RAISE(ABORT, 'reread broken')`,
		"no row hit": `RAISE(IGNORE)`,
	} {
		t.Run(name, func(t *testing.T) {
			s := newReceiveSetup(t, true)
			path := s.newPath()
			s.mem.Put(path, []byte("broken"))
			s.expect(s.receive(), CheckpointTransferring, "")

			s.exec(`CREATE TRIGGER reread_fails BEFORE UPDATE OF checkpoint_reread_count ON sync_club BEGIN SELECT ` + raise + `; END`)
			s.now = s.now.Add(time.Minute)
			s.failing(nil)
			if n := s.rereadCount(); n != 1 {
				t.Fatalf("re-read count %d", n)
			}

			s.exec(`DROP TRIGGER reread_fails`)
			s.expect(s.receive(), CheckpointTransferring, "")
			if n := s.rereadCount(); n != 2 {
				t.Fatalf("re-read count %d after the retry", n)
			}
		})
	}
}

func TestCheckpointDatabaseErrorWhenFailing(t *testing.T) {
	s := newReceiveSetup(t, true)
	s.seen()
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.mem.Put(s.newPath(), s.file(s.checkpoint(nil)))
	s.exec(`CREATE TRIGGER fail_fails BEFORE UPDATE OF join_failed ON sync_club BEGIN SELECT RAISE(ABORT, 'fail broken'); END`)
	s.failing(nil)

	s.exec(`DROP TRIGGER fail_fails`)
	s.expect(s.receive(), CheckpointFailed, JoinFailedSeveralFiles)
	s.expectNothingFixed()
}
