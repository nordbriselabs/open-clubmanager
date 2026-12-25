package collab

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/store"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// tree returns every file and directory under dir with its modification time:
// a file created and removed again changes that of its directory.
func tree(t *testing.T, dir string) map[string]time.Time {
	t.Helper()
	out := map[string]time.Time{}
	if err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err == nil {
			out[p] = info.ModTime()
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	return out
}

func (n *node) count(t *testing.T, query string) int {
	t.Helper()
	var c int
	if err := n.conn.QueryRow(query).Scan(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func (n *node) backups(t *testing.T) []string {
	t.Helper()
	out, err := filepath.Glob(filepath.Join(filepath.Dir(n.path), "clubmanager-vor-beitritt-*.db"))
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// The preview leaves a new device and the folder as they are: no club, no
// device keys, no test file. A state that changes while the recovery already
// runs is refused with the local data in place and no backup left behind.
func TestRecoveryPreviewOnNewDevice(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	created, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.New(b.conn).CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}

	folder, changes := tree(t, shared), b.count(t, `SELECT total_changes()`)
	p, err := b.svc.PreviewRecovery(ctx, shared, created.RecoveryKit)
	if err != nil {
		t.Fatal(err)
	}
	if p.StateID == "" || p.ClubName != "TSV" || p.Version != 2 || p.Fork != nil || len(p.Devices) != 1 ||
		p.Devices[0].Person != "Petra" || !p.Devices[0].Active || p.Devices[0].Me {
		t.Errorf("preview %+v", p)
	}
	own, err := a.svc.PreviewRecovery(ctx, "", created.RecoveryKit)
	if err != nil || own.StateID != p.StateID || !own.Devices[0].Me {
		t.Errorf("preview on the member %+v, %v", own, err)
	}
	if !maps.EqualFunc(folder, tree(t, shared), time.Time.Equal) {
		t.Error("the preview wrote to the folder")
	}
	if b.count(t, `SELECT total_changes()`) != changes {
		t.Error("the preview wrote to the database")
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(b.path), "keys")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the preview created device keys: %v", err)
	}

	// The backup is written after the first check: the competing version
	// arrives in between.
	chain := a.svc.club.Chain()
	arrived := false
	b.svc.Now = func() time.Time {
		if !arrived {
			arrived = true
			publishCompeting(t, a, chain[0], chain[1])
		}
		return time.Now()
	}
	err = b.svc.Recover(ctx, shared, created.RecoveryKit, "Erika", "PC", "pw-b", true, "", &p.StateID)
	if !errors.Is(err, club.ErrStateChanged) || !arrived {
		t.Fatalf("recover: %v", err)
	}
	if b.count(t, `SELECT COUNT(*) FROM members`) != 1 || b.count(t, `SELECT COUNT(*) FROM sync_club`) != 0 || len(b.backups(t)) != 0 {
		t.Fatalf("local data changed, backups %v", b.backups(t))
	}
	if st := b.status(t); st.Mode != "local" {
		t.Errorf("mode %s", st.Mode)
	}

	if p, err = b.svc.PreviewRecovery(ctx, shared, created.RecoveryKit); err != nil || p.Fork == nil || len(p.Fork.Branches) != 2 {
		t.Fatalf("preview of the fork %+v, %v", p, err)
	}
	if err := b.svc.Recover(ctx, shared, created.RecoveryKit, "Erika", "PC", "pw-b", true, chain[1].Hash(), &p.StateID); err != nil {
		t.Fatal(err)
	}
	if st := b.status(t); st.Mode != club.StatusMember || !st.IsAdmin || st.Fork != nil {
		t.Fatalf("after the recovery: %+v", st)
	}
	// The backup is the database from before the club.
	files := b.backups(t)
	if len(files) != 1 {
		t.Fatalf("backups %v", files)
	}
	conn, err := db.Open(ctx, files[0])
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	old := &node{conn: conn}
	if old.count(t, `SELECT COUNT(*) FROM members`) != 1 || old.count(t, `SELECT COUNT(*) FROM sync_club`) != 0 {
		t.Error("the backup is not the state before the recovery")
	}
}

// A change made after the backup is not in it, so nothing is cleared.
func TestClearNeedsACurrentBackup(t *testing.T) {
	ctx := context.Background()
	n := newNode(t)
	st := store.New(n.conn)
	if _, err := st.CreateMember(ctx, store.MemberInput{Number: 1, FirstName: "Erika", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	n.status(t) // opens the database for the service
	_, mark, err := n.svc.backupLocalData(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.CreateMember(ctx, store.MemberInput{Number: 2, FirstName: "Max", LastName: "Muster"}); err != nil {
		t.Fatal(err)
	}
	if err := club.ClearSyncedData(ctx, n.conn, mark); !errors.Is(err, club.ErrLocalData) || n.count(t, `SELECT COUNT(*) FROM members`) != 2 {
		t.Fatalf("clear: %v", err)
	}
}

// A folder that is gone is reported, not replaced by the remembered list.
func TestRecoveryPreviewWithoutFolder(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	created, err := a.newClub(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	p, err := a.svc.PreviewRecovery(ctx, "", created.RecoveryKit)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(created.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := a.svc.PreviewRecovery(ctx, "", created.RecoveryKit); !errors.Is(err, club.ErrFolderUnreadable) {
		t.Errorf("member: %v", err)
	}
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", &p.StateID); !errors.Is(err, club.ErrFolderUnreadable) {
		t.Errorf("recover: %v", err)
	}
	if _, err := b.svc.PreviewRecovery(ctx, created.Path, created.RecoveryKit); !errors.Is(err, ErrFolderMissing) {
		t.Errorf("new device: %v", err)
	}
}
