package collab

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// failedKeyCopy returns an admin device that owes the folder a key copy it cannot write,
// because there is a directory with that name (blocked).
func failedKeyCopy(t *testing.T) (a *node, blocked string) {
	t.Helper()
	ctx := context.Background()
	shared := t.TempDir()
	a = newNode(t)
	b := newNode(t)
	created, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "Max")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.svc.Join(ctx, shared, inv.Code, "Max", "PC", "pw-b", false); err != nil {
		t.Fatal(err)
	}
	b.confirm(t, a.approve(t, b.svc.dev.ID, exchange(t, a, b)))
	base := a.svc.club.Head()
	if err := a.svc.Revoke(ctx, b.svc.dev.ID); err != nil {
		t.Fatal(err)
	}
	own := a.svc.club.Head()

	// A version beside it starts the same epoch with another key.
	next := base.Next(a.svc.dev.ID, hlc.Timestamp{MS: 1 << 41})
	next.Epochs[db.ScopeMembersCore] = 2
	next.KeyChecks[db.ScopeMembersCore] = append(slices.Clone(next.KeyChecks[db.ScopeMembersCore]),
		keys.Check(db.ScopeMembersCore, 2, make([]byte, keys.Size)))
	raw, sig, err := acl.Sign(next, a.svc.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	rival, err := acl.Verify(a.svc.club.Genesis(), base, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	for p, data := range map[string][]byte{layout.SigPath(rival.Path()): sig, rival.Path(): raw} {
		if err := a.svc.tr.Create(ctx, p, data); err != nil {
			t.Fatal(err)
		}
	}
	// A directory has the name of the copy for the root key.
	check, err := wire.ParseHash(own.KeyChecks[db.ScopeMembersCore][1])
	if err != nil {
		t.Fatal(err)
	}
	blocked = layout.KeyCopyPath(db.ScopeMembersCore, 2, layout.RootRecipient, check)
	if err := os.Mkdir(filepath.Join(a.status(t).StoragePath, filepath.FromSlash(blocked)), 0o700); err != nil {
		t.Fatal(err)
	}
	a.sync(t)
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, own.Hash(), nil); err != nil {
		t.Fatal(err)
	}
	return a, blocked
}

// A key copy that cannot be written is shown as an error, but the sync counts
// as done and the other values of the status are current.
func TestStatusWithFailedKeyCopy(t *testing.T) {
	a, blocked := failedKeyCopy(t)
	now := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	a.svc.Now = func() time.Time { return now }
	st := a.sync(t)
	if !strings.Contains(st.LastError, blocked) {
		t.Errorf("last error %q does not name %s", st.LastError, blocked)
	}
	if st.LastSync == nil || !st.LastSync.Equal(now) || st.LostChanges != 1 || st.Fork != nil {
		t.Errorf("last sync %v, lost changes %d, fork %v", st.LastSync, st.LostChanges, st.Fork)
	}
}
