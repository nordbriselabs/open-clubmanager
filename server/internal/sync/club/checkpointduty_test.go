package club

import (
	"errors"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The duty to pin an enrollment checkpoint is stored when a device joins
// (sync_club.checkpoint_required) and does not depend on the status: no
// revocation or reorg ends it without a pinned checkpoint, and a device
// without it never runs a join step that could remove its club state.

func TestUnpinnedDeviceRevokedThenActiveAgainStaysJoining(t *testing.T) {
	// b was approved (version 2) but never pinned its checkpoint; an admin
	// revokes it (version 3).
	s := newPinSetup(t)
	if _, err := s.a.club.Revoke(ctx, s.b.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if s.b.club.Status() != StatusRevoked || !s.b.club.AwaitsCheckpoint() || len(s.b.cachedScopes()) != 0 {
		t.Fatalf("revoked before pinning: %s, awaits %v, keys %v", s.b.club.Status(), s.b.club.AwaitsCheckpoint(), s.b.cachedScopes())
	}

	// The root key selects a competing version 3 that lists b active: b must
	// not become a member without a checkpoint.
	chain := s.b.club.Chain()
	rival := concurrentVersion(t, s.a, chain[1], chain[2])
	if err := publish(ctx, s.mem, rival); err != nil {
		t.Fatal(err)
	}
	root := s.rootAfter(rival)
	r := s.b.refresh()
	if !r.Reorged || s.b.club.Head().Sum != root.Sum || !s.b.club.Head().Device(s.b.dev.ID).Active() {
		t.Fatalf("setup: reorged %v, head v%d", r.Reorged, s.b.club.Head().ACL.Version)
	}
	s.expectWaiting(s.b.club)

	// Reopened from local state, the duty is still there.
	re, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := re.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	s.expectWaiting(re)

	// The join goes on only through a checkpoint for the new head.
	s.a.refresh()
	code := s.write(s.honest(nil))
	s.fix()
	s.expectPinned(s.enter(code))
	if s.b.club.AwaitsCheckpoint() {
		t.Fatal("still awaiting a checkpoint after pinning")
	}
}

// expectWaiting checks that c is joining, waits for its checkpoint and
// holds no scope key, so the engine (which needs the status member)
// exchanges nothing.
func (s *pinSetup) expectWaiting(c *Club) {
	s.t.Helper()
	if c.Status() != StatusJoining || !c.AwaitsCheckpoint() {
		s.t.Fatalf("status %s, awaits %v; want joining and awaiting the checkpoint", c.Status(), c.AwaitsCheckpoint())
	}
	if got := queryString(s.t, s.b.conn, `SELECT status FROM sync_club`); got != StatusJoining {
		s.t.Fatalf("stored status %s", got)
	}
	if n := queryInt(s.t, s.b.conn, `SELECT COUNT(*) FROM sync_keys`); n != 0 {
		s.t.Fatalf("%d scope keys before pinning", n)
	}
	if _, err := c.ScopeKey(ctx, db.ScopeMembersCore, 1); !errors.Is(err, ErrMissingKey) {
		s.t.Fatalf("scope key before pinning: %v", err)
	}
}

func TestOldMemberMissingFromCompetingVersionIsRevoked(t *testing.T) {
	// b joined with an app before the checkpoint: a member without a pinned
	// checkpoint, without the duty and without a stored request hash.
	s := newPinSetup(t)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET status = ?, checkpoint_required = 0, join_request_hash = NULL`, StatusMember); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	s.b.club = c
	s.b.refresh()
	if c.Status() != StatusMember || c.AwaitsCheckpoint() || len(s.b.cachedScopes()) == 0 {
		t.Fatalf("setup: %s, awaits %v, keys %v", c.Status(), c.AwaitsCheckpoint(), s.b.cachedScopes())
	}
	// An unsent change.
	if _, err := s.b.conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, '0000019a1b2c-0009', '{}')`, db.ScopeMembersCore); err != nil {
		t.Fatal(err)
	}

	// The root key selects a competing version 2 without b.
	chain := c.Chain()
	rival := concurrentVersion(t, s.a, chain[0], chain[1])
	if err := publish(ctx, s.mem, rival); err != nil {
		t.Fatal(err)
	}
	root := s.rootAfter(rival)
	if r := s.b.refresh(); !r.Reorged || c.Head().Device(s.b.dev.ID) != nil {
		t.Fatalf("setup: reorged %v", r.Reorged)
	}
	if c.Status() != StatusRevoked || queryString(t, s.b.conn, `SELECT status FROM sync_club`) != StatusRevoked {
		t.Fatalf("old member missing from the head: %s", c.Status())
	}
	// No join step runs, so nothing removes the club state.
	if _, err := c.JoinStep(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("join step: %v", err)
	}
	if _, err := c.EnterCheckpointCode(ctx, "12345678"); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("code: %v", err)
	}
	if err := c.CancelJoin(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("cancel: %v", err)
	}
	s.b.refresh()
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_club`); n != 1 {
		t.Fatalf("club state removed: %d rows", n)
	}
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_outbox`); n != 1 {
		t.Fatalf("unsent changes lost: %d", n)
	}

	// A later version that lists b active again makes it a member again.
	next := root.Next(s.a.dev.ID, hlc.Timestamp{MS: 1 << 42})
	d := *chain[1].Device(s.b.dev.ID)
	d.AddedIn = next.Version
	next.Devices = append(next.Devices, d)
	raw, sig, err := acl.Sign(next, s.a.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	v, err := acl.Verify(c.Genesis(), root, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	if err := publish(ctx, s.mem, v); err != nil {
		t.Fatal(err)
	}
	s.b.refresh()
	if c.Status() != StatusMember {
		t.Fatalf("re-admitted old member: %s", c.Status())
	}
}

func TestJoiningDeviceWithoutCheckpointDutyNeverFailsItsJoin(t *testing.T) {
	// An older app set a member missing from a competing version back to
	// "joining"; migration 34 gave it no duty since it holds scope keys.
	// Without the duty no join step runs, so its data stays.
	s := newPinSetup(t)
	if _, err := s.b.conn.Exec(`UPDATE sync_club SET checkpoint_required = 0, join_request_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	c, err := Open(ctx, s.b.conn, s.b.dev, s.mem)
	if err != nil {
		t.Fatal(err)
	}
	if c.Status() != StatusJoining || c.AwaitsCheckpoint() {
		t.Fatalf("setup: %s, awaits %v", c.Status(), c.AwaitsCheckpoint())
	}
	if _, err := c.JoinStep(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("join step: %v", err)
	}
	if _, err := c.ReceiveCheckpoint(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("receive: %v", err)
	}
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_club`); n != 1 {
		t.Fatalf("club state removed: %d rows", n)
	}
	// Neither cancelling nor abandoning removes its state.
	if _, err := s.b.conn.Exec(`INSERT INTO sync_outbox (scope, hlc, op) VALUES (?, '0000019a1b2c-0009', '{}')`, db.ScopeMembersCore); err != nil {
		t.Fatal(err)
	}
	if err := AbandonJoin(ctx, s.b.conn); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("abandon: %v", err)
	}
	if err := c.CancelJoin(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("cancel while joining: %v", err)
	}

	// Missing from a competing version (and rejected): it is revoked, not a
	// pending join, and keeps its data.
	chain := c.Chain()
	if len(chain) < 2 {
		if _, err := c.Refresh(ctx); err != nil {
			t.Fatal(err)
		}
		chain = c.Chain()
	}
	rival := concurrentVersion(t, s.a, chain[0], chain[1])
	if err := publish(ctx, s.mem, rival); err != nil {
		t.Fatal(err)
	}
	s.rootAfter(rival)
	// A valid rejection of its old request, signed by the admin.
	rej, err := encodeRejection(joinRejection{
		Type: rejectionType, ClubID: c.Genesis().ClubID, DeviceID: s.b.dev.ID,
		InviteID: queryString(t, s.b.conn, `SELECT join_invite_id FROM sync_club`), By: s.a.dev.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := layout.RejectionPath(s.b.dev.ID)
	if err := s.mem.Create(ctx, layout.SigPath(path), wire.Sign(s.a.dev.Sign, rej)); err != nil {
		t.Fatal(err)
	}
	if err := s.mem.Create(ctx, path, rej); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if c.Head().Device(s.b.dev.ID) != nil || c.Status() != StatusRevoked || c.AwaitsCheckpoint() {
		t.Fatalf("missing from the head: %s, awaits %v", c.Status(), c.AwaitsCheckpoint())
	}
	if got := queryString(t, s.b.conn, `SELECT status FROM sync_club`); got != StatusRevoked {
		t.Fatalf("stored status %s", got)
	}
	if err := c.CancelJoin(ctx); !errors.Is(err, ErrNotJoining) {
		t.Fatalf("cancel: %v", err)
	}
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_club`); n != 1 {
		t.Fatalf("club state removed: %d rows", n)
	}
	if n := queryInt(t, s.b.conn, `SELECT COUNT(*) FROM sync_outbox`); n != 1 {
		t.Fatalf("unsent changes lost: %d", n)
	}
}
