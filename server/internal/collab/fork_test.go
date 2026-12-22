package collab

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// A wrong kit or a missing choice of the branch is found before local data
// is cleared to make room for the club.
func TestRecoverChecksBeforeClearingData(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b, other := newNode(t), newNode(t), newNode(t)
	created, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := other.svc.Create(ctx, t.TempDir(), "FC", "Max", "PC", "pw-o")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	chain := a.svc.club.Chain()
	publishCompeting(t, a, chain[0], chain[1])
	if _, err := store.New(b.conn).CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		kit, branch string
		want        error
	}{
		{created.RecoveryKit, "", club.ErrACLFork},
		{created.RecoveryKit, "sha256:x", club.ErrUnknownBranch},
		{foreign.RecoveryKit, "", club.ErrKitMismatch},
	} {
		if err := b.svc.Recover(ctx, shared, tc.kit, "Erika", "PC", "pw-b", true, tc.branch, nil); !errors.Is(err, tc.want) {
			t.Fatalf("got %v, want %v", err, tc.want)
		}
		var n int
		if err := b.conn.QueryRow(`SELECT COUNT(*) FROM members`).Scan(&n); err != nil || n != 1 {
			t.Fatalf("%v: %d members left, %v", tc.want, n, err)
		}
		files, err := os.ReadDir(filepath.Dir(b.path))
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if strings.Contains(f.Name(), "vor-beitritt") {
				t.Errorf("%v: %s written", tc.want, f.Name())
			}
		}
	}
	if err := b.svc.Recover(ctx, shared, created.RecoveryKit, "Erika", "PC", "pw-b", true, chain[1].Hash(), nil); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != club.StatusMember || !st.IsAdmin || st.Fork != nil {
		t.Fatalf("after the choice: %+v", st)
	}
}

// Many branches of one admin do not hide another admin's.
func TestForkInfoShowsEveryAuthor(t *testing.T) {
	f := &acl.Fork{Version: 2}
	add := func(author string) {
		v := &acl.Version{ACL: &acl.ACL{Version: 2, Author: author}, Sum: [32]byte{byte(len(f.Tips))}}
		f.Tips = append(f.Tips, &acl.Tip{Version: v, Branch: []*acl.Version{v}})
	}
	add("me")
	for range 3 * maxBranches {
		add("spam")
	}
	add("late")
	info := NewForkInfo(f, "me")
	if len(info.Branches) != maxBranches || !info.Truncated || info.Branches[0].AuthorID != "me" || info.Branches[maxBranches-1].AuthorID != "late" {
		t.Fatalf("%d branches, truncated %v, last %+v", len(info.Branches), info.Truncated, info.Branches[len(info.Branches)-1])
	}
	f.Tips = f.Tips[:maxBranches]
	if info := NewForkInfo(f, "me"); len(info.Branches) != maxBranches || info.Truncated {
		t.Fatalf("%d of %d branches, truncated %v", len(info.Branches), maxBranches, info.Truncated)
	}
}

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
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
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

	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "sha256:unknown", nil); !errors.Is(err, club.ErrUnknownBranch) {
		t.Fatalf("unknown branch: %v", err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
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
