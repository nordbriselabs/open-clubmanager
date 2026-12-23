package club

import (
	"context"
	"errors"
	"maps"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover how a recovery that stopped halfway is told apart and what
// it leaves (§17.5, issue #544). Package collab tests going on with it.

// newDevice is a node that never was in a club.
func newDevice(t *testing.T, name string, tr transport.Transport) *node {
	t.Helper()
	n := newNode(t, name, tr)
	if _, err := n.conn.Exec(`DELETE FROM sync_scopes`); err != nil {
		t.Fatal(err)
	}
	return n
}

func (n *node) pending() bool {
	n.t.Helper()
	p, err := RecoveryPending(ctx, n.conn)
	if err != nil {
		n.t.Fatal(err)
	}
	return p
}

// Only a club that a recovery stored and that was never in use counts as an
// interrupted recovery. The rows have only the columns of the first version of
// the table, so rows from before this check are told apart the same way.
func TestRecoveryPending(t *testing.T) {
	mem := transport.NewMemory()
	a := newNode(t, "a", mem)
	kit := a.create("TSV")
	defer kit.Wipe()
	g, gRaw, gSig, err := fetchGenesis(ctx, mem)
	if err != nil {
		t.Fatal(err)
	}
	const scope = `INSERT INTO sync_scopes (scope, snapshot, hash) VALUES ('finance', 'x', 'x')`
	for _, tc := range []struct {
		name, status string
		more         []string
		want         bool
	}{
		{"after the row", StatusJoining, nil, true},
		{"refreshed before signing", StatusRevoked, nil, true},
		{"after the new version", StatusMember, nil, true},
		{"join", StatusJoining, []string{`UPDATE sync_club SET join_invite_id = 'x', checkpoint_required = 1`}, false},
		{"join from before the checkpoint", StatusJoining, []string{`UPDATE sync_club SET join_invite_id = 'x'`}, false},
		{"member", StatusMember, []string{`UPDATE sync_club SET transport = '{"kind":"folder","path":"/gone"}'`}, false},
		{"revoked member", StatusRevoked, []string{`UPDATE sync_club SET transport = '{"kind":"folder","path":"/gone"}'`}, false},
		{"unreadable location", StatusMember, []string{`UPDATE sync_club SET transport = ''`}, false},
		{"creation", StatusMember, []string{scope}, false},
		{"with own changes", StatusMember, []string{`INSERT INTO sync_streams (device_id, scope, seq) VALUES ('x', 'finance', 1)`}, false},
	} {
		n := newDevice(t, "n", mem)
		if n.pending() {
			t.Fatal("pending without a club")
		}
		if _, err := n.conn.Exec(`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status) VALUES (1, ?, ?, ?, ?, ?, ?, ?)`,
			g.ClubID, g.Name, g.RootSignPub, g.RootAgeRecipient, gRaw, gSig, tc.status); err != nil {
			t.Fatal(err)
		}
		for _, q := range tc.more {
			if _, err := n.conn.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if got := n.pending(); got != tc.want {
			t.Errorf("%s: pending %v", tc.name, got)
		}
		_, v, err := RecoverNew(ctx, n.conn, n.dev, mem, kit.Text(), "N", "PC", "")
		if tc.want {
			// Also a row an older app left goes on.
			if err != nil || v == nil || v.Device(n.dev.ID) == nil {
				t.Errorf("%s: %v", tc.name, err)
			}
		} else if !errors.Is(err, ErrAlreadyInClub) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// A recovery that fails before anything was signed leaves no drafts of keys,
// and one with the same or another club works afterwards. Once something was
// signed they stay.
func TestDraftsAfterFailedRecovery(t *testing.T) {
	stop := errors.New("stopped")
	drafts := func(n *node) int {
		return queryInt(t, n.conn, `SELECT (SELECT COUNT(*) FROM sync_key_drafts) + (SELECT COUNT(*) FROM sync_key_files)`)
	}
	reset := func(s *forkSetup, n *node, tr transport.Transport, more ...RecoverOption) (*acl.Version, error) {
		t.Helper()
		st, err := PreviewRecovery(ctx, tr, s.kit)
		if n.pending() {
			st, err = PreviewInterrupted(ctx, n.conn, tr, s.kit)
		}
		if err != nil {
			t.Fatal(err)
		}
		opts := append([]RecoverOption{Confirmed(st.ID), ResetRoles(nil, nil)}, more...)
		_, v, err := RecoverNew(ctx, n.conn, n.dev, tr, s.kit, "D", "PC", "", opts...)
		return v, err
	}
	// The role b has may read finance, so the reset starts a new epoch.
	change := func(next *acl.ACL) {
		next.Roles[acl.RoleCoach] = maps.Clone(next.Roles[acl.RoleCoach])
		next.Roles[acl.RoleCoach][db.ScopeFinance] = acl.Read
	}
	s, other := newForkSetup(t), newForkSetup(t)
	s.manipulated(change)
	other.manipulated(change)
	for _, tc := range []struct {
		name string
		then *forkSetup
	}{{"another club", other}, {"same club", s}} { // the last one resets the roles of s
		d := newDevice(t, "d", s.mem)
		seen := 0
		if _, err := reset(s, d, s.mem, MakeRoom(func(context.Context) error { seen = drafts(d); return stop })); !errors.Is(err, stop) {
			t.Fatal(err)
		}
		if seen == 0 {
			t.Fatal("setup: no draft before signing")
		}
		if n := drafts(d); n != 0 || d.pending() || queryInt(t, d.conn, `SELECT COUNT(*) FROM sync_club`) != 0 {
			t.Fatalf("%d drafts left, pending %v", n, d.pending())
		}
		if v, err := reset(tc.then, d, tc.then.mem); err != nil || v.Device(d.dev.ID) == nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}

	s = newForkSetup(t)
	s.manipulated(change)
	d := newDevice(t, "d", s.mem)
	if _, err := reset(s, d, &failBefore{Transport: s.mem, part: layout.ACLDir, fn: func(string) error { return stop }}); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	left := drafts(d)
	if left == 0 || !d.pending() {
		t.Fatalf("after signing: %d drafts, pending %v", left, d.pending())
	}
	// Nor does a later attempt that signs nothing forget them.
	if _, err := reset(s, d, s.mem, MakeRoom(func(context.Context) error { return stop })); !errors.Is(err, stop) || drafts(d) != left || !d.pending() {
		t.Fatalf("second attempt: %v, %d drafts", err, drafts(d))
	}
	if v, err := reset(s, d, s.mem); err != nil || v.Device(d.dev.ID) == nil {
		t.Fatal(err)
	}
}

// Going on during a fork asks for the branch, like the first attempt.
func TestInterruptedRecoveryDuringFork(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x, y)
	d := newDevice(t, "d", s.mem)
	stop := errors.New("stopped")
	failing := &failBefore{Transport: s.mem, part: "keys/", fn: func(string) error { return stop }}
	if _, _, err := RecoverNew(ctx, d.conn, d.dev, failing, s.kit, "D", "PC", x.Hash()); !errors.Is(err, stop) || !d.pending() {
		t.Fatalf("setup: %v", err)
	}
	st, err := PreviewInterrupted(ctx, d.conn, s.mem, s.kit)
	if err != nil || st.Fork == nil || len(st.Fork.Tips) != 2 {
		t.Fatalf("preview %+v, %v", st, err)
	}
	if err := CheckInterrupted(ctx, d.conn, s.mem, s.kit, "", Confirmed(st.ID)); !errors.Is(err, ErrACLFork) {
		t.Fatalf("without a branch: %v", err)
	}
	if err := CheckInterrupted(ctx, d.conn, s.mem, s.kit, y.Hash(), Confirmed(st.ID)); err != nil {
		t.Fatal(err)
	}
	c, v, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", y.Hash(), Confirmed(st.ID))
	if err != nil || *v.Prev != y.Hash() || c.Fork() != nil || c.Status() != StatusMember {
		t.Fatalf("with a branch: %v", err)
	}
}
