package engine

import (
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

func (n *node) income(text string) string {
	n.t.Helper()
	tx, err := n.store.CreateTransaction(ctx, store.TransactionInput{
		Date: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), Description: text, Amount: 12, Type: "income"})
	if err != nil {
		n.t.Fatal(err)
	}
	return tx.ID
}

func (n *node) hasTransaction(id string) bool {
	n.t.Helper()
	return n.count(`SELECT COUNT(*) FROM finance_transactions WHERE id = ?`, id) == 1
}

// A reset of the roles with the recovery kit (§17.5) loses no data: what a
// device had not sent when it lost its rights stays on it and is reported,
// what others applied before stays, and a device that may read again gets what
// it missed. All of them sync afterwards.
func TestRoleResetKeepsData(t *testing.T) {
	t.Parallel()
	mem := transport.NewMemory()
	a, o, w := newNode(t, "a", mem), newNode(t, "o", mem), newNode(t, "w", mem)
	a.create()
	a.admit(o, acl.RoleCoach)
	a.admit(w, acl.RoleCoach)
	office := maps.Clone(acl.DefaultRoles()[acl.RoleBoard])
	delete(office, db.ScopeFinance)
	for id, role := range map[string]acl.Role{"office": office, "guest": {core: acl.ReadWrite, db.ScopeFinance: acl.ReadWrite}} {
		if _, err := clubtest.AddRole(ctx, a.club, mem, id, role); err != nil {
			t.Fatal(err)
		}
	}
	for n, role := range map[*node]string{o: "office", w: "guest"} {
		if _, err := a.club.ChangeRole(ctx, n.dev.ID, role); err != nil {
			t.Fatal(err)
		}
	}
	syncAll(a, o, w)
	sentM, sentT := w.member(1, "Sent", "Before").ID, w.income("sent")
	syncAll(w, a, o)
	if !a.has(sentM) || !a.hasTransaction(sentT) || !o.has(sentM) || o.hasTransaction(sentT) {
		t.Fatal("setup: w's changes did not arrive as expected")
	}

	keptM, keptT := w.member(2, "Not", "Sent").ID, w.income("not sent")
	unsent := w.count(`SELECT COUNT(*) FROM sync_outbox`)
	st, err := a.club.PreviewRecovery(ctx, a.kit)
	if err != nil || unsent == 0 {
		t.Fatalf("setup: %d changes, %v", unsent, err)
	}
	var losses []club.WriteLoss
	if _, err := a.club.Recover(ctx, a.kit, "", "", "", club.Confirmed(st.ID),
		club.ResetRoles(map[string]string{o.dev.ID: acl.RoleBoard, w.dev.ID: acl.RoleCoach}, &losses)); err != nil {
		t.Fatal(err)
	}
	if len(losses) != 1 || losses[0].Device.DeviceID != w.dev.ID || !slices.Equal(losses[0].Scopes, []db.Scope{core, db.ScopeFinance}) {
		t.Errorf("losses %+v", losses)
	}
	syncAll(a, o, w)
	later := a.member(3, "After", "Reset").ID
	syncAll(a, o, w)

	if rep := w.sync(); rep.Unwritten != unsent || w.count(`SELECT COUNT(*) FROM sync_outbox`) != unsent {
		t.Errorf("w reports %d unsent changes, want %d", rep.Unwritten, unsent)
	}
	if !w.has(keptM) || !w.hasTransaction(keptT) || !w.has(later) {
		t.Error("w lost its own changes or does not sync any more")
	}
	for _, n := range []*node{a, o} {
		if n.has(keptM) || n.hasTransaction(keptT) || !n.has(sentM) || !n.hasTransaction(sentT) || !n.has(later) {
			t.Errorf("%s holds other changes than expected", n.name)
		}
	}
	converged(t, nil, a, o)

	// With a role that may write again, the changes arrive.
	if _, err := a.club.ChangeRole(ctx, w.dev.ID, acl.RoleBoard); err != nil {
		t.Fatal(err)
	}
	syncAll(w, a, o)
	if !a.has(keptM) || !a.hasTransaction(keptT) || w.count(`SELECT COUNT(*) FROM sync_outbox`) != 0 {
		t.Error("the changes did not arrive")
	}
	converged(t, nil, a, o, w)
}
