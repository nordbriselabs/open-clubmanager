package collab

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// A fork of the access list is a lasting state of the status, with the
// branches to choose from, also after a restart and without the competing
// file; the recovery kit ends it.
func TestStatusShowsACLFork(t *testing.T) {
	ctx := context.Background()
	a := newNode(t)
	created, err := a.svc.Create(ctx, t.TempDir(), "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	me := a.status(t).DeviceID
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, ""); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); st.Fork != nil || st.BranchLeftAt != nil || st.LastError != "" {
		t.Fatalf("without a fork: %+v", st)
	}
	chain := a.svc.club.Chain()
	rival := publishCompeting(t, a, chain[0], chain[1])

	check := func(st *Status) {
		t.Helper()
		f := st.Fork
		if f == nil || f.Version != 2 || f.RootConflict || len(f.Branches) != 2 {
			t.Fatalf("fork = %+v", f)
		}
		own, other := f.Branches[0], f.Branches[1]
		if !own.Own || own.ID != chain[1].Hash() || own.AuthorID != acl.AuthorRoot || own.Author != "" {
			t.Errorf("own branch = %+v", own)
		}
		if other.Own || other.ID != rival.Hash() || other.AuthorID != me || other.Author != "Petra" || other.CreatedAt.IsZero() ||
			len(other.Devices) != 1 || !other.Devices[0].Me || !other.Devices[0].Active {
			t.Errorf("other branch = %+v", other)
		}
	}
	st := a.sync(t)
	check(st)
	if st.LastError != club.ErrACLFork.Error() || st.LastSync == nil {
		t.Errorf("last error %q, last sync %v", st.LastError, st.LastSync)
	}
	if err := os.Remove(filepath.Join(st.StoragePath, filepath.FromSlash(layout.SigPath(rival.Path())))); err != nil {
		t.Fatal(err)
	}
	a.svc = New(func() *sql.DB { return a.conn }, func() string { return a.path })
	a.svc.WorkFactor = 10
	if err := a.svc.Unlock(ctx, "pw-a"); err != nil {
		t.Fatal(err)
	}
	check(a.status(t))
	check(a.sync(t))
	if _, err := a.svc.Sync(ctx); worthLogging(err) || worthLogging(club.ErrACLFork) {
		t.Error("the background sync would log the fork every 30 seconds")
	}

	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "sha256:unknown"); !errors.Is(err, club.ErrUnknownBranch) {
		t.Fatalf("unknown branch: %v", err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, ""); err != nil {
		t.Fatal(err)
	}
	if st := a.sync(t); st.Fork != nil || st.LastError != "" || st.BranchLeftAt != nil || st.LostChanges != 1 {
		t.Fatalf("after the decision: %+v", st)
	}
	// The lost version stays known; it is not counted again on every sync.
	if st := a.sync(t); st.LostChanges != 1 {
		t.Errorf("lost changes %d", st.LostChanges)
	}
}
