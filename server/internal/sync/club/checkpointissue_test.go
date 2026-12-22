package club

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// These tests cover the admin side of the enrollment checkpoint (ADR 0005,
// sections 3, 4 and 8): the crash-safe order of writing it and the release
// of its code. The content per scope is tested in package engine; here every
// scope has kind "streams" without floors.

func streamStarts(_ context.Context, v CheckpointView) (map[db.Scope]checkpoint.Scope, error) {
	out := map[db.Scope]checkpoint.Scope{}
	for _, s := range db.Scopes {
		if v.ACL.Perm(v.DeviceID, s).CanRead() {
			out[s] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
		}
	}
	return out, nil
}

var errStarts = errors.New("scope not ready")

func failingStarts(context.Context, CheckpointView) (map[db.Scope]checkpoint.Scope, error) {
	return nil, errStarts
}

// flakyFolder fails chosen operations: creates and deletes as failingWrites
// does, and every List of acl/ after an ACL version was created while
// blindAfterACL is set, like a folder that goes offline right after it.
type flakyFolder struct {
	failingWrites
	blindAfterACL, blind bool
	// onList runs before every List.
	onList func(prefix string)
}

func (f *flakyFolder) Create(ctx context.Context, path string, data []byte) error {
	err := f.failingWrites.Create(ctx, path, data)
	if err == nil && f.blindAfterACL && strings.HasPrefix(path, layout.ACLDir) && strings.HasSuffix(path, ".json") {
		f.blind = true
	}
	return err
}

func (f *flakyFolder) List(ctx context.Context, prefix string) ([]transport.FileInfo, error) {
	if f.onList != nil {
		f.onList(prefix)
	}
	if f.blind {
		return nil, errors.New("folder offline")
	}
	return f.failingWrites.List(ctx, prefix)
}

// issueSetup is a club of admin a, whose clock is under test control, with
// the join request of b ready to be approved with the code shown.
type issueSetup struct {
	t     *testing.T
	mem   *transport.Memory
	tr    *flakyFolder
	a, b  *node
	shown string
	hash  [32]byte
	now   time.Time
	kit   string // text of the recovery kit
}

func newIssueSetup(t *testing.T) *issueSetup {
	t.Helper()
	mem := transport.NewMemory()
	s := &issueSetup{t: t, mem: mem, tr: &flakyFolder{failingWrites: failingWrites{Transport: mem}}, now: time.Now()}
	s.a, s.b = newNode(t, "a", s.tr), newNode(t, "b", mem)
	kit := s.a.create("TSV")
	s.kit = kit.Text()
	kit.Wipe()
	s.a.club.Now = func() time.Time { return s.now }
	s.b.join(s.a.invite(acl.RoleCoach))
	s.shown = s.a.exchange(s.b)
	s.hash = sha256.Sum256(s.a.pinnedRequest(s.b))
	return s
}

func (s *issueSetup) approve(starts ScopeStarts) (*Approval, error) {
	return s.a.club.ApproveWithCheckpoint(ctx, s.b.dev.ID, s.shown, starts)
}

func (s *issueSetup) mustApprove() {
	s.t.Helper()
	if _, err := s.approve(streamStarts); err != nil {
		s.t.Fatal(err)
	}
}

func (s *issueSetup) resume(starts ScopeStarts) error {
	s.t.Helper()
	s.a.refresh()
	return s.a.club.ResumeCheckpoints(ctx, starts)
}

// files returns the checkpoint files of b in the folder by path.
func (s *issueSetup) files() map[string][]byte {
	s.t.Helper()
	infos, err := s.mem.List(ctx, layout.CheckpointDir(s.b.dev.ID))
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range infos {
		if out[f.Path], err = s.mem.Get(ctx, f.Path); err != nil {
			s.t.Fatal(err)
		}
	}
	return out
}

// one returns the path and bytes of the only checkpoint file.
func (s *issueSetup) one() (string, []byte) {
	s.t.Helper()
	all := s.files()
	if len(all) != 1 {
		s.t.Fatalf("%d checkpoint files, want 1", len(all))
	}
	for p, raw := range all {
		return p, raw
	}
	return "", nil
}

func (s *issueSetup) exec(q string, args ...any) {
	s.t.Helper()
	if _, err := s.a.conn.Exec(q, args...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *issueSetup) col(name string) string {
	s.t.Helper()
	return queryString(s.t, s.a.conn, `SELECT `+name+` FROM sync_issued_checkpoints WHERE device_id = ?`, s.b.dev.ID)
}

// joins checks that the checkpoint in the folder names the pinned request,
// and that b finishes its join with the receipt it shows and the code a then
// releases.
func (s *issueSetup) joins() {
	s.t.Helper()
	path, raw := s.one()
	if want := layout.CheckpointPath(s.b.dev.ID, s.col("checkpoint_id")); path != want {
		s.t.Fatalf("checkpoint at %s, planned %s", path, want)
	}
	plain, err := checkpoint.Decrypt(raw, s.b.dev.Age)
	if err != nil {
		s.t.Fatal(err)
	}
	f, err := checkpoint.Open(plain)
	if err != nil || f.Verify(s.a.dev.SignPub()) != nil {
		s.t.Fatalf("checkpoint: %v", err)
	}
	if f.Checkpoint.RequestHash != s.hash {
		s.t.Fatal("checkpoint names another request than the pinned one")
	}
	s.b.refresh()
	st, err := s.b.club.JoinStep(ctx)
	if err != nil || st.State != CheckpointFixed {
		s.t.Fatalf("join step: %+v, %v", st, err)
	}
	code, err := s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, st.Receipt)
	if err != nil {
		s.t.Fatal(err)
	}
	if st, err = s.b.club.EnterCheckpointCode(ctx, code); err != nil || st.State != CheckpointPinned {
		s.t.Fatalf("code: %+v, %v", st, err)
	}
	if r := s.b.refresh(); s.b.club.Status() != StatusMember || len(r.MissingKeys) != 0 {
		s.t.Fatalf("status %s, missing keys %v", s.b.club.Status(), r.MissingKeys)
	}
}

// settled checks that nothing of the request is left on a.
func (s *issueSetup) settled() {
	s.t.Helper()
	for _, p := range []string{layout.RequestPath(s.b.dev.ID), layout.ChallengePath(s.b.dev.ID), layout.RevealPath(s.b.dev.ID)} {
		if exists(s.t, s.mem, p) {
			s.t.Errorf("%s left in the folder", p)
		}
	}
	if n := queryInt(s.t, s.a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 0 {
		s.t.Error("pin left")
	}
	if n := queryInt(s.t, s.a.conn, `SELECT COUNT(*) FROM sync_invites WHERE used_by = ?`, s.b.dev.ID); n != 1 {
		s.t.Error("invite not marked used")
	}
}

func TestApproveWritesCheckpoint(t *testing.T) {
	s := newIssueSetup(t)
	ap, err := s.approve(streamStarts)
	if err != nil || ap.RequestHash != s.hash || ap.Version.Device(s.b.dev.ID) == nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	s.settled()
	s.joins()
	if _, err := s.approve(streamStarts); err == nil {
		t.Fatal("device approved twice")
	}
	if err := s.resume(failingStarts); err != nil {
		t.Fatalf("resume of a finished approval: %v", err)
	}
	s.one()
}

// If the checkpoint cannot be built, nothing is approved and the same code
// approves later.
func TestApproveFailsBeforeTheACL(t *testing.T) {
	s := newIssueSetup(t)
	version := s.a.club.Head().ACL.Version
	if ap, err := s.approve(failingStarts); !errors.Is(err, errStarts) || ap != nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	s.a.refresh()
	if s.a.club.Head().ACL.Version != version || len(s.files()) != 0 {
		t.Fatal("something was written")
	}
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 {
		t.Fatal("checkpoint planned")
	}
	s.mustApprove()
	s.joins()
}

// An error right after the ACL version was published leaves the device
// listed and the approval open. A further approval, whatever code is typed,
// or the next sync finishes it with the hash of the pinned request, also
// when the request file was replaced meanwhile.
func TestApproveRecoversAfterPublish(t *testing.T) {
	for _, tc := range []struct {
		name  string
		retry func(s *issueSetup) error
	}{
		{"approve again", func(s *issueSetup) error {
			ap, err := s.a.club.ApproveWithCheckpoint(ctx, s.b.dev.ID, "", streamStarts)
			if err == nil && (ap.RequestHash != s.hash || ap.Version.Device(s.b.dev.ID) == nil) {
				s.t.Errorf("approval %+v", ap)
			}
			return err
		}},
		{"next sync", func(s *issueSetup) error { return s.resume(streamStarts) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newIssueSetup(t)
			s.tr.blindAfterACL = true
			if ap, err := s.approve(streamStarts); err == nil || ap != nil {
				t.Fatalf("approve with the folder offline: %+v, %v", ap, err)
			}
			s.tr.blind, s.tr.blindAfterACL = false, false
			if len(s.files()) != 0 {
				t.Fatal("checkpoint written before the ACL version was accepted")
			}
			planned := s.col("checkpoint_id")
			s.mem.Put(layout.RequestPath(s.b.dev.ID), []byte(`{"type":"ocm.join.v2"}`))

			if err := tc.retry(s); err != nil {
				t.Fatal(err)
			}
			if got := s.col("checkpoint_id"); got != planned {
				t.Fatalf("checkpoint id %s, planned %s", got, planned)
			}
			s.settled()
			s.joins()
		})
	}
}

// child signs a valid ACL version after prev with a's key, or with the root
// key, without publishing it. salt changes its bytes.
func (s *issueSetup) child(prev *acl.Version, root bool, salt int64) *acl.Version {
	s.t.Helper()
	next, key := prev.Next(s.a.dev.ID, hlc.Timestamp{MS: uint64(1000 + salt)}), s.a.dev.Sign
	if root {
		kit, err := s.a.club.openKit(s.kit)
		if err != nil {
			s.t.Fatal(err)
		}
		next.Author, key = acl.AuthorRoot, kit.Root.Sign
	}
	raw, sig, err := acl.Sign(next, key)
	if err != nil {
		s.t.Fatal(err)
	}
	v, err := acl.Verify(s.a.club.genesis, prev, raw, sig)
	if err != nil {
		s.t.Fatal(err)
	}
	return v
}

// loser returns a valid version that competes with v and loses against it.
func (s *issueSetup) loser(prev, v *acl.Version) *acl.Version {
	s.t.Helper()
	for salt := int64(1); salt < 5000; salt++ {
		if l := s.child(prev, false, salt); bytes.Compare(l.Sum[:], v.Sum[:]) > 0 {
			return l
		}
	}
	s.t.Fatal("no losing version found")
	return nil
}

func (s *issueSetup) put(v *acl.Version) {
	s.mem.Put(layout.SigPath(v.Path()), v.Sig)
	s.mem.Put(v.Path(), v.Raw)
}

// second publishes ACL version 2 and returns it with a losing sibling,
// which is not published.
func (s *issueSetup) second() (v, loser *acl.Version) {
	s.t.Helper()
	first := s.a.club.Head()
	v = s.child(first, false, 0)
	s.put(v)
	s.a.refresh()
	return v, s.loser(first, v)
}

// recovered publishes a root-signed version that extends a's accepted chain.
func (s *issueSetup) recovered() {
	s.t.Helper()
	if _, err := s.a.club.Recover(ctx, s.kit, "Person a", "Laptop", ""); err != nil {
		s.t.Fatal(err)
	}
}

// refused checks that an approval fails with ErrACLFork and writes nothing.
func (s *issueSetup) refused() {
	s.t.Helper()
	count := func() int {
		n := 0
		for _, dir := range []string{layout.ACLDir, layout.CheckpointsDir, "keys/"} {
			files, err := s.mem.List(ctx, dir)
			if err != nil {
				s.t.Fatal(err)
			}
			n += len(files)
		}
		return n
	}
	before := count()
	if ap, err := s.approve(streamStarts); !errors.Is(err, ErrACLFork) || ap != nil {
		s.t.Fatalf("approve during a fork: %+v, %v", ap, err)
	}
	if after := count(); after != before {
		s.t.Fatalf("%d files written during a fork", after-before)
	}
	if n := queryInt(s.t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 {
		s.t.Fatal("checkpoint planned during a fork")
	}
}

// Without an unambiguous ACL chain nothing is approved (ADR 0005, section 2;
// §8.3); only a root-signed version that extends the accepted branch ends
// that.
func TestApproveDuringACLFork(t *testing.T) {
	t.Run("fork, then decided by the root key", func(t *testing.T) {
		s := newIssueSetup(t)
		_, loser := s.second()
		s.put(loser)
		s.refused()
		s.recovered()
		s.mustApprove()
		s.joins()
	})
	t.Run("fork arrives after the first refresh", func(t *testing.T) {
		s := newIssueSetup(t)
		_, loser := s.second()
		done := false
		s.tr.onList = func(prefix string) {
			if prefix == layout.RequestsDir && !done {
				done = true
				s.put(loser)
			}
		}
		before, err := s.mem.List(ctx, layout.ACLDir)
		if err != nil {
			t.Fatal(err)
		}
		if ap, err := s.approve(streamStarts); !errors.Is(err, ErrACLFork) || ap != nil || !done {
			t.Fatalf("approve: %+v, %v", ap, err)
		}
		if after, _ := s.mem.List(ctx, layout.ACLDir); len(after) != len(before)+2 || len(s.files()) != 0 {
			t.Fatalf("ACL files %d, before the fork %d", len(after), len(before))
		}
		if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 {
			t.Fatal("checkpoint planned during a fork")
		}
	})
	t.Run("root-signed version extends the other branch", func(t *testing.T) {
		s := newIssueSetup(t)
		_, loser := s.second()
		s.put(loser)
		s.refused()
		s.put(s.child(loser, true, 0))
		s.mustApprove()
		if s.a.club.Chain()[1].Sum != loser.Sum {
			t.Fatal("not on the branch the root key selected")
		}
		s.joins()
	})
	t.Run("root-signed versions extend both branches", func(t *testing.T) {
		s := newIssueSetup(t)
		v, loser := s.second()
		s.put(loser)
		s.put(s.child(loser, true, 0))
		own := s.child(v, true, 1)
		s.put(own)
		s.refused()
		if _, err := s.a.club.Recover(ctx, s.kit, "Person a", "Laptop", own.Hash()); err != nil {
			t.Fatal(err)
		}
		s.mustApprove()
		s.joins()
	})
	t.Run("root-signed version before the fork", func(t *testing.T) {
		s := newIssueSetup(t)
		s.recovered()
		_, loser := s.second()
		s.put(loser)
		s.refused()
	})
}

// An approval left open after its ACL version was published builds no
// checkpoint while that version, or an earlier one, competes with another.
func TestResumeDuringACLFork(t *testing.T) {
	s := newIssueSetup(t)
	first := s.a.club.Head()
	s.tr.blindAfterACL = true
	if _, err := s.approve(streamStarts); err == nil {
		t.Fatal("error not reported")
	}
	s.tr.blind, s.tr.blindAfterACL = false, false
	s.a.refresh()
	s.put(s.loser(first, s.a.club.Head()))

	if err := s.resume(streamStarts); !errors.Is(err, ErrACLFork) {
		t.Fatalf("resume: %v", err)
	}
	if ap, err := s.approve(streamStarts); !errors.Is(err, ErrACLFork) || ap == nil {
		t.Fatalf("approve again: %+v, %v", ap, err)
	}
	if len(s.files()) != 0 || s.col("ciphertext") != "" || s.col("checkpoint_id") == "" {
		t.Fatal("checkpoint built, or its plan lost, during a fork")
	}
	s.recovered()
	if err := s.resume(streamStarts); err != nil {
		t.Fatal(err)
	}
	s.settled()
	s.joins()
}

// Only removing the request files fails: every sync tries it again although
// the checkpoint is uploaded, and the admitted device cannot be rejected
// meanwhile.
func TestRequestDeletionIsRetried(t *testing.T) {
	s := newIssueSetup(t)
	s.tr.prefix, s.tr.deletes = layout.RequestPath(s.b.dev.ID), 2
	if ap, err := s.approve(streamStarts); err == nil || ap == nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	_, raw := s.one()
	if err := s.a.club.RejectRequest(ctx, s.b.dev.ID); !errors.Is(err, ErrAlreadyListed) {
		t.Fatalf("reject an admitted device: %v", err)
	}
	if exists(t, s.mem, layout.RejectionPath(s.b.dev.ID)) {
		t.Fatal("rejection notice for an admitted device")
	}
	if err := s.resume(failingStarts); err == nil {
		t.Fatal("second failure not reported")
	}
	if !exists(t, s.mem, layout.RequestPath(s.b.dev.ID)) {
		t.Fatal("setup: request already gone")
	}
	if err := s.resume(failingStarts); err != nil {
		t.Fatal(err)
	}
	s.settled()
	if _, now := s.one(); !bytes.Equal(now, raw) {
		t.Fatal("checkpoint changed")
	}
	s.joins()
}

// A rejection right after an approval that failed behind its published ACL
// version sees that version first.
func TestRejectAfterPublish(t *testing.T) {
	s := newIssueSetup(t)
	s.tr.blindAfterACL = true
	s.approve(streamStarts)
	s.tr.blind, s.tr.blindAfterACL = false, false
	if err := s.a.club.RejectRequest(ctx, s.b.dev.ID); !errors.Is(err, ErrAlreadyListed) {
		t.Fatalf("reject: %v", err)
	}
	if err := s.resume(streamStarts); err != nil {
		t.Fatal(err)
	}
	s.joins()
}

// A checkpoint that never reached the folder is not uploaded any more once
// the device is revoked or the deadline has passed, and its code is gone.
func TestNoUploadAfterRevocationOrDeadline(t *testing.T) {
	stored := func(t *testing.T) *issueSetup {
		t.Helper()
		s := newIssueSetup(t)
		s.tr.prefix, s.tr.creates = layout.CheckpointsDir, 1
		if ap, err := s.approve(streamStarts); err == nil || ap == nil || s.col("code") == "" {
			t.Fatalf("setup: %+v, %v", ap, err)
		}
		return s
	}
	t.Run("revoked", func(t *testing.T) {
		s := stored(t)
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.resume(failingStarts); !errors.Is(err, ErrDeviceRevoked) {
			t.Fatalf("resume: %v", err)
		}
		if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 || len(s.files()) != 0 {
			t.Fatal("record or file for a revoked device")
		}
	})
	t.Run("deadline", func(t *testing.T) {
		s := stored(t)
		s.now = s.now.Add(CodeUnreleasedWait)
		if err := s.resume(failingStarts); !errors.Is(err, ErrCodeExpired) {
			t.Fatalf("resume: %v", err)
		}
		if err := s.resume(failingStarts); err != nil {
			t.Fatalf("reported again: %v", err)
		}
		if len(s.files()) != 0 || s.col("code") != "" || s.col("checkpoint_id") == "" {
			t.Fatal("uploaded after the deadline, code kept or record lost")
		}
		if _, err := s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, "1234"); !errors.Is(err, ErrCodeExpired) {
			t.Fatalf("release: %v", err)
		}
	})
	t.Run("revoked after the upload", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		if err := s.resume(failingStarts); err != nil || s.col("code") != "" {
			t.Fatalf("code of a revoked device kept: %v", err)
		}
	})
}

// If the ciphertext cannot be stored, no file is written and the pin stays;
// the retry builds the checkpoint under the planned id.
func TestCheckpointStoreFails(t *testing.T) {
	s := newIssueSetup(t)
	if _, err := s.a.conn.Exec(`CREATE TRIGGER store_fails BEFORE UPDATE ON sync_invites WHEN NEW.used_at IS NOT NULL
		BEGIN SELECT RAISE(ABORT, 'disk full'); END`); err != nil {
		t.Fatal(err)
	}
	ap, err := s.approve(streamStarts)
	if err == nil || ap == nil || ap.RequestHash != s.hash {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	if len(s.files()) != 0 || s.col("ciphertext") != "" || s.col("code") != "" {
		t.Fatal("checkpoint stored or written although the transaction failed")
	}
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 1 {
		t.Fatal("pin lost")
	}
	if _, err := s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, "0000"); !errors.Is(err, ErrCheckpointPending) {
		t.Fatalf("release: %v", err)
	}
	if _, err := s.a.conn.Exec(`DROP TRIGGER store_fails`); err != nil {
		t.Fatal(err)
	}
	if err := s.resume(streamStarts); err != nil {
		t.Fatal(err)
	}
	s.settled()
	s.joins()
}

// Once the ciphertext is stored, only its bytes are ever uploaded; nothing
// is built again.
func TestCheckpointUploadRetry(t *testing.T) {
	t.Run("file not created", func(t *testing.T) {
		s := newIssueSetup(t)
		s.tr.prefix, s.tr.creates = layout.CheckpointsDir, 1
		ap, err := s.approve(streamStarts)
		if err == nil || ap == nil || ap.RequestHash != s.hash {
			t.Fatalf("approve: %+v, %v", ap, err)
		}
		if len(s.files()) != 0 {
			t.Fatal("file after a failed write")
		}
		s.settled() // the request goes although the checkpoint waits
		stored := s.col("ciphertext")
		if err := s.resume(failingStarts); err != nil {
			t.Fatal(err)
		}
		if _, raw := s.one(); stored == "" || string(raw) != stored {
			t.Fatal("uploaded other bytes than stored")
		}
		s.joins()
	})
	t.Run("crash before the upload was recorded", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, before := s.one()
		s.exec(`UPDATE sync_issued_checkpoints SET uploaded_at = NULL`)
		if err := s.resume(failingStarts); err != nil {
			t.Fatal(err)
		}
		if _, raw := s.one(); !bytes.Equal(raw, before) {
			t.Fatal("file changed")
		}
		s.joins()
	})
	t.Run("foreign bytes at the path", func(t *testing.T) {
		for _, foreign := range []string{"short", strings.Repeat("x", 100_000)} {
			s := newIssueSetup(t)
			s.mustApprove()
			path, _ := s.one()
			s.mem.Put(path, []byte(foreign))
			s.exec(`UPDATE sync_issued_checkpoints SET uploaded_at = NULL`)
			if err := s.resume(failingStarts); !errors.Is(err, ErrCheckpointReplaced) {
				t.Fatalf("resume: %v", err)
			}
			if got, raw := s.one(); got != path || string(raw) != foreign {
				t.Fatal("foreign file overwritten, or a second checkpoint written")
			}
			if err := s.resume(failingStarts); err != nil {
				t.Fatalf("reported again: %v", err)
			}
		}
	})
}

// wrongReceipt returns a receipt that does not match raw.
func wrongReceipt(raw []byte) string { return wrongCode(checkpoint.Receipt(raw)) }

func TestReleaseCheckpointCode(t *testing.T) {
	release := func(s *issueSetup, receipt string) (string, error) {
		return s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, receipt)
	}
	t.Run("mismatch, then match", func(t *testing.T) {
		s := newIssueSetup(t)
		if _, err := release(s, "1234"); !errors.Is(err, ErrNoCheckpointIssued) {
			t.Fatalf("before the approval: %v", err)
		}
		s.mustApprove()
		_, raw := s.one()
		for _, bad := range []string{"", "123", "12345", "12a4", "１２３４"} {
			if _, err := release(s, bad); !errors.Is(err, ErrBadReceiptFormat) {
				t.Errorf("receipt %q: %v", bad, err)
			}
		}
		for range MaxReceiptMismatches - 1 {
			if code, err := release(s, wrongReceipt(raw)); !errors.Is(err, ErrReceiptMismatch) || code != "" {
				t.Fatalf("wrong receipt: %q, %v", code, err)
			}
		}
		if _, err := s.a.club.ShowCheckpointCode(ctx, s.b.dev.ID); !errors.Is(err, ErrCodeNotReleased) {
			t.Fatalf("shown before the release: %v", err)
		}
		code, err := release(s, checkpoint.Receipt(raw))
		if err != nil || len(code) != 9 {
			t.Fatalf("release: %q, %v", code, err)
		}
		if again, err := s.a.club.ShowCheckpointCode(ctx, s.b.dev.ID); err != nil || again != code {
			t.Fatalf("shown again: %q, %v", again, err)
		}
		s.joins()
	})
	t.Run("three mismatches", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, raw := s.one()
		for range MaxReceiptMismatches - 1 {
			release(s, wrongReceipt(raw))
		}
		if _, err := release(s, wrongReceipt(raw)); !errors.Is(err, ErrReceiptRejected) {
			t.Fatalf("third mismatch: %v", err)
		}
		if code, err := release(s, checkpoint.Receipt(raw)); !errors.Is(err, ErrReceiptRejected) || code != "" {
			t.Fatalf("matching receipt afterwards: %q, %v", code, err)
		}
		if s.col("code") != "" {
			t.Fatal("code kept")
		}
	})
	t.Run("count not stored", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, raw := s.one()
		s.exec(`CREATE TRIGGER release_fails BEFORE UPDATE ON sync_issued_checkpoints BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
		if _, err := release(s, wrongReceipt(raw)); err == nil || errors.Is(err, ErrReceiptMismatch) {
			t.Fatalf("mismatch not counted: %v", err)
		}
		if code, err := release(s, checkpoint.Receipt(raw)); err == nil || code != "" {
			t.Fatalf("code shown without recording its release: %q, %v", code, err)
		}
	})
	t.Run("revoked", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, raw := s.one()
		if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
			t.Fatal(err)
		}
		if _, err := release(s, checkpoint.Receipt(raw)); !errors.Is(err, ErrDeviceRevoked) {
			t.Fatalf("release for a revoked device: %v", err)
		}
	})
	t.Run("superseded", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, raw := s.one()
		s.exec(`UPDATE sync_issued_checkpoints SET acl_hash = 'sha256:other'`)
		if _, err := release(s, checkpoint.Receipt(raw)); !errors.Is(err, ErrCheckpointSuperseded) {
			t.Fatalf("release for a lost ACL version: %v", err)
		}
	})
}

// The code is released for 28 days after writing, and shown again for 14
// days after its first release; then it is forgotten, by the next request
// for it or the next sync.
func TestCheckpointCodeDeadline(t *testing.T) {
	const day = 24 * time.Hour
	for _, tc := range []struct {
		name            string
		release, expiry time.Duration // since writing; release 0: never
	}{
		{"never released", 0, 28 * day},
		{"released at once", time.Minute, 14*day + time.Minute},
		{"released late", 27 * day, 41 * day},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newIssueSetup(t)
			s.mustApprove()
			_, raw := s.one()
			start := s.now
			get := func() error {
				_, err := s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, checkpoint.Receipt(raw))
				return err
			}
			if tc.release > 0 {
				s.now = start.Add(tc.release)
				if err := get(); err != nil {
					t.Fatal(err)
				}
			}
			s.now = start.Add(tc.expiry - time.Second)
			if err := s.resume(failingStarts); err != nil || s.col("code") == "" {
				t.Fatalf("code forgotten before the deadline: %v", err)
			}
			s.now = start.Add(tc.expiry)
			if err := get(); !errors.Is(err, ErrCodeExpired) {
				t.Fatalf("at the deadline: %v", err)
			}
			if s.col("code") != "" {
				t.Fatal("code kept after the deadline")
			}
			s.now = start // a clock set back does not bring it back
			if err := get(); !errors.Is(err, ErrCodeExpired) {
				t.Fatalf("after the deadline: %v", err)
			}
		})
	}
	t.Run("forgotten by the sync", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		s.now = s.now.Add(28 * day)
		if err := s.resume(failingStarts); err != nil || s.col("code") != "" || s.col("ciphertext") == "" {
			t.Fatalf("after the deadline: code %q, %v", s.col("code"), err)
		}
	})
}

// A planned checkpoint whose ACL version was never accepted is kept while
// the request can still be approved, and dropped afterwards.
func TestPlannedCheckpointWithoutACL(t *testing.T) {
	s := newIssueSetup(t)
	s.tr.prefix, s.tr.creates = layout.ACLDir, 1
	if ap, err := s.approve(streamStarts); err == nil || ap != nil {
		t.Fatalf("approve: %+v, %v", ap, err)
	}
	planned := s.col("checkpoint_id")
	if err := s.resume(streamStarts); err != nil || planned == "" || s.col("checkpoint_id") != planned {
		t.Fatalf("plan %q lost: %v", planned, err)
	}
	s.mustApprove()
	if s.col("checkpoint_id") != planned {
		t.Fatal("second approval planned another id")
	}
	s.joins()

	s = newIssueSetup(t)
	s.tr.prefix, s.tr.creates = layout.ACLDir, 1
	if _, err := s.approve(streamStarts); err == nil {
		t.Fatal("failed ACL write not reported")
	}
	if err := s.a.club.RejectRequest(ctx, s.b.dev.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.resume(streamStarts); err != nil {
		t.Fatal(err)
	}
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 || len(s.files()) != 0 {
		t.Fatal("plan of a rejected request kept")
	}
}

// A device revoked before its checkpoint was built gets none.
func TestRevokedBeforeCheckpoint(t *testing.T) {
	s := newIssueSetup(t)
	s.tr.blindAfterACL = true
	if _, err := s.approve(streamStarts); err == nil {
		t.Fatal("error not reported")
	}
	s.tr.blind, s.tr.blindAfterACL = false, false
	s.a.refresh()
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	if err := s.resume(streamStarts); !errors.Is(err, ErrDeviceRevoked) {
		t.Fatalf("resume: %v", err)
	}
	s.settled()
	if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 || len(s.files()) != 0 {
		t.Fatal("checkpoint for a revoked device")
	}
	if err := s.resume(streamStarts); err != nil {
		t.Fatalf("reported again: %v", err)
	}
}

// A device that is no admin (any more) finishes nothing and shows no code.
func TestCheckpointNeedsAdmin(t *testing.T) {
	s := newIssueSetup(t)
	s.mustApprove()
	s.joins()
	if err := s.b.club.ResumeCheckpoints(ctx, failingStarts); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, "1234"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("release: %v", err)
	}
}

// A restore never leads to a second checkpoint and never gives a rejected
// receipt new attempts: the replaced database's record wins.
func TestRestoreKeepsIssuedCheckpoint(t *testing.T) {
	open := func(s *issueSetup, path string) {
		t.Helper()
		restored, reason := restoreOver(t, s.a.conn, path)
		if reason != "" {
			t.Fatalf("restore blocked: %s", reason)
		}
		c, err := Open(ctx, restored, s.a.dev, s.tr)
		if err != nil {
			t.Fatal(err)
		}
		c.Now = func() time.Time { return s.now }
		s.a.conn, s.a.club = restored, c
	}
	t.Run("backup from before the approval", func(t *testing.T) {
		s := newIssueSetup(t)
		backup := backupOf(t, s.a.conn)
		s.mustApprove()
		_, before := s.one()
		open(s, backup)
		if err := s.resume(failingStarts); err != nil {
			t.Fatal(err)
		}
		if _, raw := s.one(); !bytes.Equal(raw, before) {
			t.Fatal("checkpoint changed")
		}
		s.joins()
	})
	t.Run("backup with the checkpoint only planned", func(t *testing.T) {
		s := newIssueSetup(t)
		s.tr.blindAfterACL = true
		s.approve(streamStarts)
		s.tr.blind, s.tr.blindAfterACL = false, false
		backup := backupOf(t, s.a.conn)
		if err := s.resume(streamStarts); err != nil {
			t.Fatal(err)
		}
		open(s, backup)
		if err := s.resume(failingStarts); err != nil {
			t.Fatal(err)
		}
		s.joins()
	})
	t.Run("mismatches", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		_, raw := s.one()
		backup := backupOf(t, s.a.conn)
		for range MaxReceiptMismatches {
			s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, wrongReceipt(raw))
		}
		open(s, backup)
		if _, err := s.a.club.ReleaseCheckpointCode(ctx, s.b.dev.ID, checkpoint.Receipt(raw)); !errors.Is(err, ErrReceiptRejected) {
			t.Fatalf("after the restore: %v", err)
		}
		if s.col("code") != "" {
			t.Fatal("restore brought the code back")
		}
	})
	t.Run("forgotten code", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		backup := backupOf(t, s.a.conn)
		s.exec(`UPDATE sync_issued_checkpoints SET code = NULL`)
		open(s, backup)
		if s.col("code") != "" {
			t.Fatal("restore brought the code back")
		}
	})
	t.Run("record the replaced database dropped", func(t *testing.T) {
		s := newIssueSetup(t)
		s.mustApprove()
		backup := backupOf(t, s.a.conn)
		s.exec(`DELETE FROM sync_issued_checkpoints`)
		open(s, backup)
		if n := queryInt(t, s.a.conn, `SELECT COUNT(*) FROM sync_issued_checkpoints`); n != 0 {
			t.Fatal("restore brought the record back")
		}
	})
}

// Marks remembered from a restore hold no confirmation code; a later restore
// of the club's own database takes it from there.
func TestRememberedMarksHoldNoCheckpointCode(t *testing.T) {
	s := newIssueSetup(t)
	s.mustApprove()
	code := s.col("code")
	own := backupOf(t, s.a.conn)
	empty := newNode(t, "x", s.mem)
	blank, _ := restoreOver(t, s.a.conn, backupOf(t, empty.conn))
	marks := queryString(t, blank, `SELECT marks FROM sync_restore_marks`)
	if code == "" || !strings.Contains(marks, `"issued_checkpoints":[{`) || strings.Contains(marks, code) {
		t.Fatalf("remembered marks lack the record or hold the code: %t", strings.Contains(marks, code))
	}
	back, reason := restoreOver(t, blank, own)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if got := queryString(t, back, `SELECT code FROM sync_issued_checkpoints`); got != code {
		t.Fatalf("code %q after restoring the own database", got)
	}
}

// A device whose approval lost against a concurrent ACL version and that
// joins again with a new request gets one new checkpoint; the old file goes
// first.
func TestApproveAgainReplacesLostCheckpoint(t *testing.T) {
	s := newIssueSetup(t)
	s.exec(`INSERT INTO sync_issued_checkpoints (device_id, checkpoint_id, invite_id, request_hash, acl_version, acl_hash, ciphertext, code, written_at, uploaded_at)
		VALUES (?, ?, ?, ?, 2, ?, ?, '00000000', '2025-03-01T08:15:00.000Z', '2025-03-01T08:15:00.000Z')`,
		s.b.dev.ID, strings.Repeat("a", 32), wire.EncodeB64([]byte("12345")), make([]byte, 32), wire.Hash(nil), []byte("old"))
	s.mem.Put(layout.CheckpointPath(s.b.dev.ID, strings.Repeat("a", 32)), []byte("old"))
	s.mustApprove()
	s.joins()
}
