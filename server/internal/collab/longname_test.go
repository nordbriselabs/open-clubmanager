package collab

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// A name that is too long is refused before anything is made: no folder, no device keys,
// no backup. Spaces around a name do not count, as they are cut off.
func TestLongNameRefusedFirst(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, n := newNode(t), newNode(t)
	made, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	inv, err := a.svc.CreateInvite(ctx, acl.RoleCoach, "Max")
	if err != nil {
		t.Fatal(err)
	}
	long := strings.Repeat("x", acl.MaxName+1)
	other := t.TempDir()
	for _, names := range [][2]string{{long, "PC"}, {"Max", long}} {
		_, err := n.svc.Create(ctx, other, "FC", names[0], names[1], "pw-b")
		if !errors.Is(err, acl.ErrNameTooLong) {
			t.Errorf("create: %v", err)
		}
		if _, err := n.svc.Join(ctx, made.Path, inv.Code, names[0], names[1], "pw-b", true); !errors.Is(err, acl.ErrNameTooLong) {
			t.Errorf("join: %v", err)
		}
		if err := n.svc.Recover(ctx, made.Path, made.RecoveryKit, names[0], names[1], "pw-b", true, "", nil); !errors.Is(err, acl.ErrNameTooLong) {
			t.Errorf("recover: %v", err)
		}
	}
	if left, err := os.ReadDir(other); err != nil || len(left) != 0 {
		t.Errorf("create left %v, %v", left, err)
	}
	if n.svc.dev != nil {
		t.Error("device keys were made")
	}
	if _, err := n.svc.Join(ctx, made.Path, inv.Code, "Max"+strings.Repeat(" ", acl.MaxName), "PC", "pw-b", false); err != nil {
		t.Errorf("join with spaces after the name: %v", err)
	}
}
