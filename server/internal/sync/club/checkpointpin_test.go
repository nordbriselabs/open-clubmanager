package club

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The helpers below write the checkpoint an approving admin device writes
// (the admin side, #379, does not exist yet), with the encoding functions of
// package checkpoint.

// requestHashIn returns the SHA-256 of the exact request bytes of deviceID,
// as the admin reads them before approving.
func requestHashIn(t *testing.T, tr transport.Transport, deviceID string) [32]byte {
	t.Helper()
	raw, err := tr.Get(ctx, layout.RequestPath(deviceID))
	if err != nil {
		t.Fatalf("read request: %v", err)
	}
	return sha256.Sum256(raw)
}

// honestCheckpoint returns the checkpoint n writes for m from its head: the
// head's ACL version and hash and every scope m can read there.
func (n *node) honestCheckpoint(m *node, reqHash [32]byte) *checkpoint.Checkpoint {
	n.t.Helper()
	head := n.club.Head()
	nonce, err := checkpoint.NewNonce()
	if err != nil {
		n.t.Fatal(err)
	}
	c := &checkpoint.Checkpoint{
		ClubID: n.club.Genesis().ClubID, RootSignPub: n.club.Genesis().RootPub(), DeviceID: m.dev.ID,
		RequestHash: reqHash, Author: n.dev.ID, CreatedHLC: "0000019a1b2c-0005", Nonce: nonce,
		ACL:    checkpoint.ACLRef{Version: head.ACL.Version, Hash: head.Sum},
		Scopes: map[db.Scope]checkpoint.Scope{},
	}
	for _, s := range db.Scopes {
		if head.Perm(m.dev.ID, s).CanRead() {
			c.Scopes[s] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
		}
	}
	return c
}

// writeCheckpoint signs c with n's key, encrypts it to the device it names
// and writes it under a new id. It returns the confirmation code.
func (n *node) writeCheckpoint(c *checkpoint.Checkpoint) string {
	n.t.Helper()
	return writeSignedCheckpoint(n.t, n.tr, c, n.dev.Sign, n.club.Head().Device(c.DeviceID).AgeRecipient, "")
}

// writeSignedCheckpoint signs c with priv, encrypts it to recipient and
// writes it to path (a new path if empty). It returns the code.
func writeSignedCheckpoint(t *testing.T, tr transport.Transport, c *checkpoint.Checkpoint, priv ed25519.PrivateKey, recipient, path string) string {
	t.Helper()
	plain, err := checkpoint.Sign(c, priv)
	if err != nil {
		t.Fatal(err)
	}
	ct, err := checkpoint.Encrypt(plain, recipient)
	if err != nil {
		t.Fatal(err)
	}
	if path == "" {
		id, err := checkpoint.NewID()
		if err != nil {
			t.Fatal(err)
		}
		path = layout.CheckpointPath(c.DeviceID, id)
	}
	if err := tr.Create(ctx, path, ct); err != nil {
		t.Fatal(err)
	}
	return checkpoint.Code(plain)
}

// approve approves m's request on n and writes m's checkpoint. It returns
// the confirmation code.
func (n *node) approve(m *node) string {
	n.t.Helper()
	h := requestHashIn(n.t, n.tr, m.dev.ID)
	if _, err := n.club.Approve(ctx, m.dev.ID); err != nil {
		n.t.Fatalf("approve %s: %v", m.name, err)
	}
	return n.writeCheckpoint(n.honestCheckpoint(m, h))
}

// complete finishes m's join: refresh, fix the file, type the code, refresh.
func (m *node) complete(code string) *RefreshResult {
	m.t.Helper()
	m.refresh()
	if st, err := m.club.JoinStep(ctx); err != nil || st.State != CheckpointFixed {
		m.t.Fatalf("%s join step: %+v, %v", m.name, st, err)
	}
	if st, err := m.club.EnterCheckpointCode(ctx, code); err != nil || st.State != CheckpointPinned {
		m.t.Fatalf("%s code: %+v, %v", m.name, st, err)
	}
	return m.refresh()
}

// wrongCode returns code with its last digit changed.
func wrongCode(code string) string {
	b := []byte(code)
	b[len(b)-1] = '0' + (b[len(b)-1]-'0'+1)%10
	return string(b)
}

// pinSetup is a club of admin a (with its recovery kit) and device b, whose
// request a approved; b refreshed and is joining. b's clock is under test
// control.
type pinSetup struct {
	t       *testing.T
	mem     *transport.Memory
	a, b    *node
	kit     *identity.RecoveryKit
	reqHash [32]byte
	now     time.Time
}

func newPinSetup(t *testing.T) *pinSetup {
	t.Helper()
	mem := transport.NewMemory()
	s := &pinSetup{t: t, mem: mem, a: newNode(t, "a", mem), b: newNode(t, "b", mem), now: receiveStart}
	s.kit = s.a.create("TSV Beispielstadt e.V.")
	t.Cleanup(s.kit.Wipe)
	s.b.join(s.a.invite(acl.RoleCoach))
	s.b.club.Now = func() time.Time { return s.now }
	s.reqHash = requestHashIn(t, mem, s.b.dev.ID)
	if _, err := s.a.club.Approve(ctx, s.b.dev.ID); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if st := s.b.club.Status(); st != StatusJoining {
		t.Fatalf("approved b is %s before the checkpoint", st)
	}
	return s
}

// honest returns a's honest checkpoint for b, changed by edit.
func (s *pinSetup) honest(edit func(*checkpoint.Checkpoint)) *checkpoint.Checkpoint {
	s.t.Helper()
	c := s.a.honestCheckpoint(s.b, s.reqHash)
	if edit != nil {
		edit(c)
	}
	return c
}

// write writes c signed by a and returns its code.
func (s *pinSetup) write(c *checkpoint.Checkpoint) string {
	s.t.Helper()
	return s.a.writeCheckpoint(c)
}

// fix runs a join step that must fix the file.
func (s *pinSetup) fix() {
	s.t.Helper()
	if st, err := s.b.club.JoinStep(ctx); err != nil || st.State != CheckpointFixed || st.AttemptsLeft != MaxCodeAttempts {
		s.t.Fatalf("join step: %+v, %v", st, err)
	}
}

func (s *pinSetup) enter(code string) (*CheckpointStatus, error) {
	return s.b.club.EnterCheckpointCode(ctx, code)
}

func (s *pinSetup) expectPinned(st *CheckpointStatus, err error) {
	s.t.Helper()
	if err != nil || st.State != CheckpointPinned {
		s.t.Fatalf("not pinned: %+v, %v", st, err)
	}
	if s.b.club.Status() != StatusMember || queryString(s.t, s.b.conn, `SELECT status FROM sync_club`) != StatusMember {
		s.t.Fatalf("status after pinning: %s", s.b.club.Status())
	}
}

// expectFailed checks a failed join: the error and status name the reason
// and the warning, and the local club state is gone.
func (s *pinSetup) expectFailed(st *CheckpointStatus, err error, reason string, warn bool) {
	s.t.Helper()
	var jf *JoinFailedError
	if !errors.As(err, &jf) || !errors.Is(err, ErrJoinFailed) || jf.Reason != reason || jf.SecurityWarning != warn {
		s.t.Fatalf("error %v, want join failed for %s (warning %v)", err, reason, warn)
	}
	if st == nil || st.State != CheckpointFailed || st.Reason != reason || st.SecurityWarning != warn {
		s.t.Fatalf("status %+v", st)
	}
	if n := queryInt(s.t, s.b.conn, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		s.t.Fatalf("club state left after a failed join: %d rows", n)
	}
	if n := queryInt(s.t, s.b.conn, `SELECT COUNT(*) FROM sync_keys`); n != 0 {
		s.t.Fatalf("keys left after a failed join: %d", n)
	}
	if s.b.club.Status() != "" {
		s.t.Fatalf("status %q after a failed join", s.b.club.Status())
	}
	if _, err := Open(ctx, s.b.conn, s.b.dev, s.mem); !errors.Is(err, ErrNoClub) {
		s.t.Fatalf("open after a failed join: %v", err)
	}
}

func (s *pinSetup) attempts() int {
	return queryInt(s.t, s.b.conn, `SELECT checkpoint_code_attempts FROM sync_club`)
}

func TestCheckpointPinsAnHonestCheckpoint(t *testing.T) {
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	// Before pinning: still joining, no scope key fetched, and the engine's
	// gate (status member) stays closed.
	s.b.refresh()
	if s.b.club.Status() != StatusJoining || len(s.b.cachedScopes()) != 0 {
		t.Fatalf("before pinning: %s, keys %v", s.b.club.Status(), s.b.cachedScopes())
	}
	if _, err := s.b.club.ScopeKey(ctx, db.ScopeMembersCore, 1); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("scope key before pinning: %v", err)
	}

	s.expectPinned(s.enter(checkpoint.FormatCode(code)))
	var body []byte
	var author, pinnedAt string
	if err := s.b.conn.QueryRow(`SELECT checkpoint_body, checkpoint_author, checkpoint_pinned_at FROM sync_club`).Scan(&body, &author, &pinnedAt); err != nil {
		t.Fatal(err)
	}
	if cp, err := checkpoint.DecodeBody(body); err != nil || cp.ACL.Version != 2 || author != s.a.dev.ID || pinnedAt == "" {
		t.Fatalf("pinned %s by %s at %s: %v", body, author, pinnedAt, err)
	}
	if st, err := s.b.club.CheckpointStatus(ctx); err != nil || st.State != CheckpointPinned {
		t.Fatalf("stored status %+v, %v", st, err)
	}
	// Then the device fetches its keys like any member.
	s.b.refresh()
	if got := s.b.cachedScopes(); !slices.Equal(got, []string{"inventory/1", "members.core/1"}) {
		t.Fatalf("keys after pinning: %v", got)
	}
	if _, err := s.enter(code); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("code after pinning: %v", err)
	}
	if _, err := s.b.club.JoinStep(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("join step after pinning: %v", err)
	}
	// Reopened from local state, the device is still a member.
	re, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil || re.Status() != StatusMember {
		t.Fatalf("reopen: %v", err)
	}
	if _, err := re.Refresh(ctx); err != nil || re.Status() != StatusMember {
		t.Fatalf("refresh after reopen: %s, %v", re.Status(), err)
	}
}

func TestApprovedAdminDeviceHasNoRightsBeforePinning(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleBoard))
	code := a.approve(b)
	b.refresh()
	if !b.club.Head().IsAdmin(b.dev.ID) || b.club.Status() != StatusJoining {
		t.Fatalf("setup: %s", b.club.Status())
	}
	if _, err := b.club.CreateInvite(ctx, acl.RoleCoach, "", 0); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("invite before pinning: %v", err)
	}
	if _, err := b.club.JoinRequests(ctx); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("requests before pinning: %v", err)
	}
	if _, err := b.club.ChangeRole(ctx, a.dev.ID, acl.RoleCoach); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("role change before pinning: %v", err)
	}
	if _, err := b.club.JoinStep(ctx); err != nil {
		t.Fatal(err)
	}
	if st, err := b.club.EnterCheckpointCode(ctx, code); err != nil || st.State != CheckpointPinned {
		t.Fatalf("pin: %+v, %v", st, err)
	}
	b.refresh()
	if _, err := b.club.CreateInvite(ctx, acl.RoleCoach, "", 0); err != nil {
		t.Fatalf("invite after pinning: %v", err)
	}
}

func TestCheckpointNoCodeBeforeFixing(t *testing.T) {
	s := newPinSetup(t)
	if _, err := s.enter("0731-4402"); !errors.Is(err, ErrNoCheckpointFixed) {
		t.Fatalf("code before a file: %v", err)
	}
	// A file in the folder that is not fixed yet does not take a code
	// either: the code is only compared with a fixed file.
	code := s.write(s.honest(nil))
	if _, err := s.enter(code); !errors.Is(err, ErrNoCheckpointFixed) {
		t.Fatalf("code before fixing: %v", err)
	}
	if n := s.attempts(); n != 0 {
		t.Fatalf("attempts %d", n)
	}
	s.fix()
	for _, bad := range []string{"", "1234567", "123456789", "1234-567a", "１２３４５６７８"} {
		if _, err := s.enter(bad); !errors.Is(err, ErrBadCodeFormat) {
			t.Errorf("code %q: %v", bad, err)
		}
	}
	if n := s.attempts(); n != 0 {
		t.Fatalf("malformed input consumed %d attempts", n)
	}
	s.expectPinned(s.enter(code))
}

func TestCheckpointForgedFileWithWrongCode(t *testing.T) {
	// A folder writer places a forged checkpoint before the honest one; the
	// device fixes it. The code the admin reads out is the honest file's
	// and does not match the fixed file.
	s := newPinSetup(t)
	f := newNode(t, "f", s.mem)
	forged := s.honest(func(c *checkpoint.Checkpoint) { c.Author = f.dev.ID })
	writeSignedCheckpoint(t, s.mem, forged, f.dev.Sign, s.b.dev.AgeRecipient(), "")
	s.fix()
	honestCode := checkpoint.Code(mustSign(t, s.honest(nil), s.a.dev.Sign))

	for left := MaxCodeAttempts - 1; left > 0; left-- {
		st, err := s.enter(honestCode)
		if err != nil || st.State != CheckpointFixed || !st.WrongCode || st.AttemptsLeft != left || st.Receipt == "" {
			t.Fatalf("wrong code: %+v, %v", st, err)
		}
		if stored, _ := s.b.club.CheckpointStatus(ctx); stored.AttemptsLeft != left {
			t.Fatalf("stored attempts left %d, want %d", stored.AttemptsLeft, left)
		}
	}
	st, err := s.enter(honestCode)
	s.expectFailed(st, err, JoinFailedWrongCode, true)
}

func mustSign(t *testing.T, c *checkpoint.Checkpoint, priv ed25519.PrivateKey) []byte {
	t.Helper()
	plain, err := checkpoint.Sign(c, priv)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestCheckpointSwappedFileWithItsOwnCode(t *testing.T) {
	for _, tc := range []struct {
		name     string
		samePath bool
	}{{"other bytes at the fixed path", true}, {"second file", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s := newPinSetup(t)
			s.write(s.honest(nil))
			s.fix()
			// The folder writer overheard nothing but swaps in a forgery
			// and somehow gets its correct code typed.
			f := newNode(t, "f", s.mem)
			forged := s.honest(func(c *checkpoint.Checkpoint) { c.Author = f.dev.ID })
			path := ""
			if tc.samePath {
				path = queryString(t, s.b.conn, `SELECT checkpoint_path FROM sync_club`)
				if err := s.mem.Delete(ctx, path); err != nil {
					t.Fatal(err)
				}
			}
			forgedCode := writeSignedCheckpoint(t, s.mem, forged, f.dev.Sign, s.b.dev.AgeRecipient(), path)
			// The code is compared with the fixed file only.
			if st, err := s.enter(forgedCode); err != nil || !st.WrongCode {
				t.Fatalf("forged code: %+v, %v", st, err)
			}
			st, err := s.b.club.JoinStep(ctx)
			s.expectFailed(st, err, JoinFailedSwapped, true)
		})
	}
}

func TestCheckpointThreeWrongCodes(t *testing.T) {
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	for i := 1; i < MaxCodeAttempts; i++ {
		if st, err := s.enter(wrongCode(code)); err != nil || !st.WrongCode {
			t.Fatalf("attempt %d: %+v, %v", i, st, err)
		}
	}
	if n := s.attempts(); n != MaxCodeAttempts-1 {
		t.Fatalf("attempts %d", n)
	}
	st, err := s.enter(wrongCode(code))
	s.expectFailed(st, err, JoinFailedWrongCode, true)
}

func TestCheckpointCodeWithin14Days(t *testing.T) {
	t.Run("no code", func(t *testing.T) {
		s := newPinSetup(t)
		s.write(s.honest(nil))
		s.fix()
		s.now = s.now.Add(CheckpointCodeWait - time.Second)
		if st, err := s.b.club.JoinStep(ctx); err != nil || st.State != CheckpointFixed {
			t.Fatalf("before the limit: %+v, %v", st, err)
		}
		s.now = s.now.Add(time.Second)
		st, err := s.b.club.JoinStep(ctx)
		s.expectFailed(st, err, JoinFailedCodeExpired, false)
	})
	t.Run("correct code too late", func(t *testing.T) {
		s := newPinSetup(t)
		code := s.write(s.honest(nil))
		s.fix()
		s.now = s.now.Add(CheckpointCodeWait)
		st, err := s.enter(code)
		s.expectFailed(st, err, JoinFailedCodeExpired, false)
	})
}

func TestCheckpointOfAnotherClub(t *testing.T) {
	// The folder showed b another club.json at Join than the one the honest
	// admin's checkpoint names (or the other way round): check 4 fails
	// before the ACL chain is even looked at.
	s := newPinSetup(t)
	otherRoot, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	code := s.write(s.honest(func(c *checkpoint.Checkpoint) {
		c.ClubID = "0193f6a0-0000-7000-8000-0000000002ff"
		c.RootSignPub = otherRoot
		c.ACL.Version = 99
	}))
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedOtherClub, true)

	s = newPinSetup(t)
	code = s.write(s.honest(func(c *checkpoint.Checkpoint) { c.RootSignPub = otherRoot }))
	s.fix()
	st, err = s.enter(code)
	s.expectFailed(st, err, JoinFailedOtherClub, true)
}

func TestCheckpointSwappedACLFile(t *testing.T) {
	// The checkpoint names version 2 with other bytes than the version 2
	// the chain holds.
	s := newPinSetup(t)
	code := s.write(s.honest(func(c *checkpoint.Checkpoint) { c.ACL.Hash = sha256.Sum256([]byte("another acl version 2")) }))
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedACL, true)
}

func TestCheckpointACLChainDoesNotVerify(t *testing.T) {
	// The named version 3 is in the folder, but it is signed by a device
	// without admin rights, so it does not extend the chain.
	s := newPinSetup(t)
	forged := s.a.club.Head().Next(s.b.dev.ID, hlc.Timestamp{MS: 1 << 41})
	forged.Devices[0].DeviceName = "forged"
	raw, sig, err := acl.Sign(forged, s.b.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	if err := publish(ctx, s.mem, &acl.Version{ACL: forged, Raw: raw, Sig: sig, Sum: sha256.Sum256(raw)}); err != nil {
		t.Fatal(err)
	}
	code := s.write(s.honest(func(c *checkpoint.Checkpoint) { c.ACL = checkpoint.ACLRef{Version: 3, Hash: sha256.Sum256(raw)} }))
	s.b.refresh()
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedACL, true)
}

func TestCheckpointWaitsForItsACLVersion(t *testing.T) {
	s := newPinSetup(t)
	// The admin writes version 3 after b's last refresh and names it.
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
		t.Fatal(err)
	}
	code := s.write(s.honest(nil))
	s.fix()
	st, err := s.enter(code)
	if err != nil || st.State != CheckpointConfirmed {
		t.Fatalf("code before the ACL version: %+v, %v", st, err)
	}
	if st, err := s.b.club.JoinStep(ctx); err != nil || st.State != CheckpointConfirmed {
		t.Fatalf("join step before the ACL version: %+v, %v", st, err)
	}
	// The code window no longer applies once the code matched.
	s.now = s.now.Add(CheckpointCodeWait)
	if st, err := s.b.club.CheckpointStatus(ctx); err != nil || st.State != CheckpointConfirmed {
		t.Fatalf("stored: %+v, %v", st, err)
	}
	s.b.refresh()
	if s.b.club.Status() != StatusJoining {
		t.Fatalf("status %s before pinning", s.b.club.Status())
	}
	s.expectPinned(s.b.club.JoinStep(ctx))
	s.b.refresh()
	if got := s.b.cachedScopes(); !slices.Contains(got, "finance/1") {
		t.Fatalf("treasurer keys: %v", got)
	}
}

func TestCheckpointAuthorWithoutAdmin(t *testing.T) {
	s := newPinSetup(t)
	c := newNode(t, "c", s.mem)
	s.a.admit(c, acl.RoleCoach)
	s.b.refresh()
	cp := s.a.honestCheckpoint(s.b, s.reqHash)
	cp.Author = c.dev.ID
	code := writeSignedCheckpoint(t, s.mem, cp, c.dev.Sign, s.b.dev.AgeRecipient(), "")
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedNotAdmitted, true)
}

func TestCheckpointSignedByAnotherKey(t *testing.T) {
	s := newPinSetup(t)
	f := newNode(t, "f", s.mem)
	// Author a, but signed with another key.
	code := writeSignedCheckpoint(t, s.mem, s.honest(nil), f.dev.Sign, s.b.dev.AgeRecipient(), "")
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedNotAdmitted, true)
}

func TestCheckpointWrongScopes(t *testing.T) {
	for name, edit := range map[string]func(*checkpoint.Checkpoint){
		"missing scope": func(c *checkpoint.Checkpoint) { delete(c.Scopes, db.ScopeInventory) },
		"extra scope": func(c *checkpoint.Checkpoint) {
			c.Scopes[db.ScopeFinance] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPinSetup(t)
			code := s.write(s.honest(edit))
			s.fix()
			st, err := s.enter(code)
			s.expectFailed(st, err, JoinFailedNotAdmitted, true)
		})
	}
}

func TestCheckpointOtherDeviceKeys(t *testing.T) {
	// The checkpoint names b, but the ACL version it names lists b with
	// other keys: b is not the device the admin approved.
	s := newPinSetup(t)
	code := s.write(s.honest(nil))
	s.fix()
	other, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range s.b.club.chain {
		if d := v.Device(s.b.dev.ID); d != nil {
			d.AgeRecipient = other.AgeRecipient()
		}
	}
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedNotAdmitted, true)
}

func TestCheckpointAdminWithOldApp(t *testing.T) {
	// The admin approved but writes no checkpoint: the device waits, says
	// so, never falls back to trust on first use and fails after 14 days.
	s := newPinSetup(t)
	st, err := s.b.club.JoinStep(ctx)
	if err != nil || st.State != CheckpointWaiting || !st.Approved {
		t.Fatalf("waiting: %+v, %v", st, err)
	}
	s.now = s.now.Add(CheckpointFileWait - time.Second)
	s.b.refresh()
	if s.b.club.Status() != StatusJoining || len(s.b.cachedScopes()) != 0 {
		t.Fatalf("approved device without checkpoint: %s, keys %v", s.b.club.Status(), s.b.cachedScopes())
	}
	s.now = s.now.Add(time.Second)
	st, err = s.b.club.JoinStep(ctx)
	s.expectFailed(st, err, JoinFailedNoCheckpoint, false)
}

func TestCheckpointOutdatedRequest(t *testing.T) {
	// A request sent by an app before the checkpoint has no stored hash:
	// no checkpoint can be checked, so the join fails at once instead of
	// trusting the folder.
	s := newPinSetup(t)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET join_request_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if s.b.club.Status() != StatusJoining {
		t.Fatalf("status %s", s.b.club.Status())
	}
	st, err := s.b.club.JoinStep(ctx)
	s.expectFailed(st, err, JoinFailedOutdatedRequest, false)
}

func TestCheckpointFailureDeletesRequest(t *testing.T) {
	s := newPinSetup(t)
	// The device's request file still exists (approval deleted it; put one
	// back as if the deletion had not synced): leaving removes it like after
	// a rejection.
	s.mem.Put(layout.RequestPath(s.b.dev.ID), []byte("{}"))
	code := s.write(s.honest(func(c *checkpoint.Checkpoint) { c.ACL.Hash = sha256.Sum256([]byte("x")) }))
	s.fix()
	st, err := s.enter(code)
	s.expectFailed(st, err, JoinFailedACL, true)
	if _, err := s.mem.Get(ctx, layout.RequestPath(s.b.dev.ID)); !errors.Is(err, transport.ErrNotExist) {
		t.Fatalf("request left: %v", err)
	}
	if _, err := s.b.club.Refresh(ctx); !errors.Is(err, ErrNoClub) {
		t.Fatalf("refresh after failure: %v", err)
	}
}

func TestRejectionOfAnApprovedJoiningDevice(t *testing.T) {
	// The rejection check keeps running while the device waits for its
	// checkpoint, although an ACL version lists it active.
	s := newPinSetup(t)
	raw, err := encodeRejection(joinRejection{
		Type: rejectionType, ClubID: s.a.club.Genesis().ClubID, DeviceID: s.b.dev.ID,
		InviteID: queryString(t, s.b.conn, `SELECT join_invite_id FROM sync_club`), By: s.a.dev.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := layout.RejectionPath(s.b.dev.ID)
	s.mem.Put(layout.SigPath(path), wire.Sign(s.a.dev.Sign, raw))
	s.mem.Put(path, raw)
	if _, err := s.b.club.Refresh(ctx); !errors.Is(err, ErrJoinRejected) {
		t.Fatalf("refresh: %v", err)
	}
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		t.Fatalf("club state left: %d", n)
	}
}

func TestDevicesThatJoinedBeforeTheCheckpointKeepWorking(t *testing.T) {
	s := newPinSetup(t)
	// b joined with an app before the checkpoint: it became a member at
	// approval, has no pinned checkpoint and no duty to pin one.
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET status = ?, checkpoint_required = 0`, StatusMember); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	s.b.club = c
	r := s.b.refresh()
	if c.Status() != StatusMember || len(r.MissingKeys) != 0 || !slices.Equal(s.b.cachedScopes(), []string{"inventory/1", "members.core/1"}) {
		t.Fatalf("old member: %s, keys %v, missing %v", c.Status(), s.b.cachedScopes(), r.MissingKeys)
	}
	if _, err := c.ReceiveCheckpoint(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("receive on a member: %v", err)
	}
	if _, err := c.JoinStep(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("join step on a member: %v", err)
	}
	// The creating device is a member without any checkpoint.
	if s.a.club.Status() != StatusMember {
		t.Fatalf("creator: %s", s.a.club.Status())
	}
}

// concurrentVersion returns a valid ACL version n signed by a's key that
// competes with the accepted version n and has a smaller hash, so it wins
// the resolution by hash (§8.3).
func concurrentVersion(t *testing.T, a *node, base, rival *acl.Version) *acl.Version {
	t.Helper()
	for i := uint64(1); i < 10_000; i++ {
		next := base.Next(a.dev.ID, hlc.Timestamp{MS: 1<<41 + i})
		raw, sig, err := acl.Sign(next, a.dev.Sign)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(raw)
		if bytes.Compare(sum[:], rival.Sum[:]) < 0 {
			v, err := acl.Verify(a.club.Genesis(), base, raw, sig)
			if err != nil {
				t.Fatal(err)
			}
			return v
		}
	}
	t.Fatal("no smaller hash found")
	return nil
}

func TestPinnedChainRollbackProtection(t *testing.T) {
	s := newPinSetup(t)
	s.b.complete(s.write(s.honest(nil)))
	chain := s.b.club.Chain()
	v1, v2 := chain[0], chain[1]

	// A concurrent version 2 (the pinned version) with a smaller hash that
	// does not list b: a device without a pinned checkpoint follows it as
	// before; the pinned device refuses it.
	rival := concurrentVersion(t, s.a, v1, v2)
	if err := publish(ctx, s.mem, rival); err != nil {
		t.Fatal(err)
	}
	if r := s.a.refresh(); !r.Reorged {
		t.Fatalf("creator did not follow the smaller hash")
	}
	if _, err := s.b.club.Refresh(ctx); !errors.Is(err, acl.ErrRollback) {
		t.Fatalf("other chain after pinning: %v", err)
	}
	if s.b.club.Head().Sum != v2.Sum || s.b.club.Status() != StatusMember {
		t.Fatalf("b moved to v%d", s.b.club.Head().ACL.Version)
	}

	// A root-signed version that extends the other branch resolves the
	// fork: b follows it, and since that branch does not admit b, b is not
	// a member and learns so.
	next := rival.Next(acl.AuthorRoot, hlc.Timestamp{MS: 1 << 42})
	raw, sig, err := acl.Sign(next, s.kit.Root.Sign)
	if err != nil {
		t.Fatal(err)
	}
	root, err := acl.Verify(s.a.club.Genesis(), rival, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	if err := publish(ctx, s.mem, root); err != nil {
		t.Fatal(err)
	}
	r := s.b.refresh()
	if !r.Reorged || s.b.club.Head().Sum != root.Sum || s.b.club.Chain()[1].Sum != rival.Sum || s.b.club.Status() != StatusRevoked {
		t.Fatalf("after the root resolution: head v%d, reorged %v, %s", s.b.club.Head().ACL.Version, r.Reorged, s.b.club.Status())
	}
	// The resolution stays accepted on the next refresh.
	s.b.refresh()

	// A lower chain is refused: the folder and the cache lose version 3.
	if err := s.mem.Delete(ctx, root.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.conn.Exec(`DELETE FROM sync_acl WHERE version = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.club.Refresh(ctx); !errors.Is(err, acl.ErrRollback) {
		t.Fatalf("lower chain after pinning: %v", err)
	}
}

func TestPinnedDeviceFollowsReorgsAbovePinnedVersion(t *testing.T) {
	// Concurrent admin edits after the pinned version resolve by hash as on
	// every other device (TestConcurrentAdmins); here b pinned version 2
	// and follows a smaller-hash version 3.
	s := newPinSetup(t)
	s.b.complete(s.write(s.honest(nil)))
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	chain := s.b.club.Chain()
	rival := concurrentVersion(t, s.a, chain[1], chain[2])
	if err := publish(ctx, s.mem, rival); err != nil {
		t.Fatal(err)
	}
	if r := s.b.refresh(); !r.Reorged || s.b.club.Head().Sum != rival.Sum || s.b.club.Status() != StatusMember {
		t.Fatalf("b after a reorg above the pinned version: v%d, reorged %v", s.b.club.Head().ACL.Version, r.Reorged)
	}
}

func TestCheckPinnedChain(t *testing.T) {
	v := func(n byte, author string) *acl.Version {
		return &acl.Version{ACL: &acl.ACL{Version: uint64(n), Author: author}, Sum: [32]byte{n}}
	}
	other := func(n byte, author string) *acl.Version {
		x := v(n, author)
		x.Sum[1] = 1
		return x
	}
	a1, a2, a3, a4 := v(1, acl.AuthorRoot), v(2, "d"), v(3, "d"), v(4, "d")
	accepted := []*acl.Version{a1, a2, a3, a4}
	for _, tc := range []struct {
		name     string
		accepted []*acl.Version
		chain    []*acl.Version
		ok       bool
	}{
		{"same", accepted, accepted, true},
		{"extended", accepted, []*acl.Version{a1, a2, a3, a4, v(5, "d")}, true},
		{"shorter", accepted, []*acl.Version{a1, a2}, true}, // refused by CheckRollback
		{"other version above the pinned one", accepted, []*acl.Version{a1, a2, a3, other(4, "d")}, true},
		{"other pinned version", accepted, []*acl.Version{a1, a2, other(3, "d")}, false},
		{"other pinned version by root", accepted, []*acl.Version{a1, a2, other(3, acl.AuthorRoot)}, false},
		{"other pinned version, root later", accepted, []*acl.Version{a1, a2, other(3, "d"), v(4, acl.AuthorRoot)}, true},
		{"fork below, root later", accepted, []*acl.Version{a1, other(2, "d"), other(3, "d"), v(4, acl.AuthorRoot)}, true},
		{"fork below, root before", accepted, []*acl.Version{v(1, acl.AuthorRoot), other(2, "d"), other(3, "d"), other(4, "d")}, false},
		{"resolution accepted before", []*acl.Version{a1, other(2, acl.AuthorRoot), other(3, "d")}, []*acl.Version{a1, other(2, acl.AuthorRoot), other(3, "d"), v(4, "d")}, true},
		{"no accepted chain", []*acl.Version{a1}, []*acl.Version{a1, a2, other(3, "d")}, false},
	} {
		err := checkPinnedChain(tc.accepted, tc.chain, 3, a3.Sum)
		if (err == nil) != tc.ok || (err != nil && !errors.Is(err, acl.ErrRollback)) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}
