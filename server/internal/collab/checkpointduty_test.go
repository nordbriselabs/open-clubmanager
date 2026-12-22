package collab

import (
	"bytes"
	"context"
	"database/sql"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// publishCompeting writes a version that competes with rival on top of base,
// signed by admin a, whose hash is smaller, so app versions that decided
// forks by hash would follow it (§8.3).
func publishCompeting(t *testing.T, a *node, base, rival *acl.Version) *acl.Version {
	t.Helper()
	ctx := context.Background()
	for i := uint64(1); i < 10_000; i++ {
		next := base.Next(a.svc.dev.ID, hlc.Timestamp{MS: 1<<41 + i})
		raw, sig, err := acl.Sign(next, a.svc.dev.Sign)
		if err != nil {
			t.Fatal(err)
		}
		v, err := acl.Verify(a.svc.club.Genesis(), base, raw, sig)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Compare(v.Sum[:], rival.Sum[:]) >= 0 {
			continue
		}
		if err := a.svc.tr.Create(ctx, layout.SigPath(v.Path()), v.Sig); err != nil {
			t.Fatal(err)
		}
		if err := a.svc.tr.Create(ctx, v.Path(), v.Raw); err != nil {
			t.Fatal(err)
		}
		return v
	}
	t.Fatal("no smaller hash found")
	return nil
}

func TestOldMemberMissingFromCompetingVersionKeepsItsData(t *testing.T) {
	// b joined with an app before the enrollment checkpoint: a member
	// without a pinned checkpoint, without the duty to pin one and without
	// a stored request hash. A competing version without b must not make it
	// "joining", or the join step would remove its club state and unsent
	// changes.
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	created, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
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
	if st := b.confirm(t, a.approve(t, a.svc.Requests()[0].DeviceID, safety)); st.Mode != club.StatusMember {
		t.Fatalf("b: %+v", st)
	}
	if _, err := b.conn.Exec(`UPDATE sync_club SET checkpoint_required = 0, join_request_hash = NULL, checkpoint_path = NULL,
		checkpoint_file_hash = NULL, checkpoint_plaintext = NULL, checkpoint_receipt = NULL, checkpoint_fixed_at = NULL,
		checkpoint_code_ok_at = NULL, checkpoint_pinned_at = NULL, checkpoint_body = NULL, checkpoint_author = NULL`); err != nil {
		t.Fatal(err)
	}
	b.svc = New(func() *sql.DB { return b.conn }, func() string { return b.path })
	b.svc.WorkFactor = 10
	if err := b.svc.Unlock(ctx, "pw-b"); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != club.StatusMember {
		t.Fatalf("old member: %+v", st)
	}
	if _, err := store.New(b.conn).CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	pending := b.status(t).PendingChanges
	if pending == 0 {
		t.Fatal("no unsent change")
	}

	chain := a.svc.club.Chain()
	rival := publishCompeting(t, a, chain[0], chain[1])
	if st := b.sync(t); st.Mode != club.StatusMember || st.Fork == nil || st.PendingChanges != pending {
		t.Fatalf("during the fork: %+v", st)
	}
	// The recovery kit chooses the version without b.
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, rival.Hash(), nil); err != nil {
		t.Fatal(err)
	}
	st := b.sync(t)
	if st.Fork != nil || st.BranchLeftAt == nil {
		t.Fatalf("after the decision: fork %+v, left %v", st.Fork, st.BranchLeftAt)
	}
	if st.Mode != club.StatusRevoked || st.JoinFailed != "" || st.PendingChanges != pending || st.Permissions[db.ScopeMembersCore] != PermNone {
		t.Fatalf("after the competing version: %+v", st)
	}
	var n int
	if err := b.conn.QueryRow(`SELECT COUNT(*) FROM sync_club`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("club state: %d rows, %v", n, err)
	}
	if err := b.conn.QueryRow(`SELECT COUNT(*) FROM sync_outbox`).Scan(&n); err != nil || n != pending {
		t.Fatalf("outbox: %d rows, %v", n, err)
	}
	if st := b.sync(t); st.Mode != club.StatusRevoked || st.JoinFailed != "" {
		t.Fatalf("second sync: %+v", st)
	}
}
