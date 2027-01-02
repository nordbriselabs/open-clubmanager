package collab

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// A new club is in use only once the person has confirmed that they keep the
// recovery kit (§17.1, issue #636).

// unconfirmed is a device with data on which a club was created in shared, but not
// confirmed.
func unconfirmed(t *testing.T, shared string) (*node, *CreateResult) {
	t.Helper()
	n := newNode(t)
	n.member(t, 1, "Erika")
	n.change(t)
	made, err := n.svc.Create(context.Background(), shared, "TSV", "Erika", "PC", "pw-b")
	if err != nil {
		t.Fatal(err)
	}
	return n, made
}

// mustNotConfirm checks that confirming clubID fails with want and changes
// nothing.
func (n *node) mustNotConfirm(t *testing.T, clubID string, want error) {
	t.Helper()
	before := n.tables(t)
	if err := n.svc.ConfirmCreate(context.Background(), clubID); !errors.Is(err, want) {
		t.Errorf("confirm: %v, want %v", err, want)
	}
	mustEqual(t, "database", n.tables(t), before)
}

// The answer of Create with the recovery kit is lost: the club is not in use,
// whether the app goes on or starts again. It exchanges nothing and invites nobody,
// and undoing it keeps all data.
func TestCreateWithLostAnswer(t *testing.T) {
	ctx := context.Background()
	for _, restarted := range []bool{false, true} {
		shared := t.TempDir()
		n, made := unconfirmed(t, shared)
		if restarted {
			n.restart(t, "pw-b")
		}
		folder, data := files(t, shared, ""), n.synced(t)
		n.mustBeCreating(t, made.Path)
		if _, err := n.svc.CreateInvite(ctx, acl.RoleCoach, "Max"); !errors.Is(err, club.ErrCreationPending) {
			t.Errorf("invite: %v", err)
		}
		mustEqual(t, "folder", files(t, shared, ""), folder)
		if err := n.svc.UndoCreate(ctx, false); err != nil {
			t.Fatal(err)
		}
		mustEqual(t, "undone", n.synced(t), data)
		if again, err := n.create(shared); err != nil || again.Path != made.Path+" (2)" {
			t.Fatalf("create: %+v, %v", again, err)
		}
		mustEqual(t, "new club", n.synced(t), data)
	}
}

// Confirming takes the club into use, for good, and can be repeated.
func TestConfirmCreate(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	n, made := unconfirmed(t, shared)
	for _, restarted := range []bool{false, true} {
		if restarted {
			n.restart(t, "pw-b")
		}
		for range 2 {
			if err := n.svc.ConfirmCreate(ctx, made.ClubID); err != nil {
				t.Fatal(err)
			}
		}
		if st := n.status(t); st.Mode != club.StatusMember || !st.IsAdmin || st.StoragePath != made.Path || st.StorageError || st.LastError != "" ||
			st.ClubID != made.ClubID || st.Permissions[db.ScopeMembersBank] != PermWrite {
			t.Fatalf("status %+v", st)
		}
		n.mustNotUndo(t, shared, club.ErrAlreadyInClub)
	}
	if c := n.count(t, `SELECT COUNT(*) FROM sync_unfinished_clubs`); c != 0 {
		t.Errorf("%d notes left", c)
	}
	c := newNode(t)
	c.join(t, made.Path, n.invite(t))
	c.mustNotConfirm(t, made.ClubID, club.ErrAlreadyInClub)
	admitted(t, n, c)
	mustEqual(t, "second device", c.synced(t), n.synced(t))
	c.mustNotConfirm(t, made.ClubID, club.ErrAlreadyInClub)
	// The kit that was shown is the one of the club.
	r := newNode(t)
	if err := r.svc.Recover(ctx, made.Path, made.RecoveryKit, "Max", "PC", "pw-r", false, "", nil); err != nil {
		t.Errorf("recover: %v", err)
	}
}

// An old view never confirms a newer club, and nothing confirms a club whose kit
// was never returned.
func TestConfirmCreateRefused(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	n, first := unconfirmed(t, shared)
	if err := n.svc.UndoCreate(ctx, false); err != nil {
		t.Fatal(err)
	}
	n.mustNotConfirm(t, first.ClubID, club.ErrNoClub)
	second, err := n.svc.Create(ctx, shared, "TSV", "Erika", "PC", "pw-b")
	if err != nil {
		t.Fatal(err)
	}
	n.mustNotConfirm(t, first.ClubID, club.ErrOtherCreation)
	n.mustNotConfirm(t, "", club.ErrOtherCreation)
	n.mustBeCreating(t, second.Path)
	if err := n.svc.ConfirmCreate(ctx, second.ClubID); err != nil {
		t.Fatal(err)
	}
	n.mustNotConfirm(t, first.ClubID, club.ErrOtherCreation)

	for _, p := range creations {
		if p.adopt {
			continue // Create itself ended
		}
		half, left := halfCreated(t, t.TempDir(), p, false)
		half.mustNotConfirm(t, half.status(t).ClubID, club.ErrCreationPending)
		half.mustBeCreating(t, left)
	}
}

// Confirming needs neither the folder nor the device keys.
func TestConfirmCreateWithoutFolderOrKeys(t *testing.T) {
	ctx := context.Background()
	n, made := unconfirmed(t, t.TempDir())
	if err := os.Rename(made.Path, made.Path+" moved"); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := n.svc.ConfirmCreate(ctx, made.ClubID); err != nil {
			t.Fatal(err)
		}
	}
	if st := n.status(t); st.Mode != club.StatusMember || !st.StorageError || st.StoragePath != made.Path {
		t.Fatalf("status %+v", st)
	}
	if err := os.Rename(made.Path+" moved", made.Path); err != nil {
		t.Fatal(err)
	}
	if st := n.sync(t); st.Mode != club.StatusMember || st.StorageError || st.LastError != "" || !st.IsAdmin {
		t.Fatalf("status %+v", st)
	}

	n, made = unconfirmed(t, t.TempDir())
	n.restart(t, "another user")
	if err := n.svc.ConfirmCreate(ctx, made.ClubID); err != nil {
		t.Fatal(err)
	}
	if st := n.status(t); st.Mode != club.StatusMember || !st.Locked {
		t.Fatalf("status %+v", st)
	}
	if err := n.svc.Unlock(ctx, "pw-b"); err != nil {
		t.Fatal(err)
	}
	if st := n.sync(t); st.Mode != club.StatusMember || st.Locked || !st.IsAdmin || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
}

// If the confirmation cannot be stored, the club stays unconfirmed, and the next
// attempt works.
func TestConfirmCreateFails(t *testing.T) {
	n, made := unconfirmed(t, t.TempDir())
	if _, err := n.conn.Exec(`CREATE TRIGGER stop_here BEFORE DELETE ON sync_unfinished_clubs BEGIN SELECT RAISE(ABORT, 'stopped'); END`); err != nil {
		t.Fatal(err)
	}
	before := n.tables(t)
	if err := n.svc.ConfirmCreate(context.Background(), made.ClubID); err == nil {
		t.Fatal("confirmed")
	}
	mustEqual(t, "database", n.tables(t), before)
	n.mustBeCreating(t, made.Path)
	if _, err := n.conn.Exec(`DROP TRIGGER stop_here`); err != nil {
		t.Fatal(err)
	}
	if err := n.svc.ConfirmCreate(context.Background(), made.ClubID); err != nil {
		t.Fatal(err)
	}
}

// A club an earlier version of the app created is in use already: that version
// stored the location at the end of Create.
func TestClubOfEarlierVersionStaysInUse(t *testing.T) {
	shared := t.TempDir()
	n, made := unconfirmed(t, shared)
	if _, err := n.conn.Exec(`UPDATE sync_club SET transport = ?`, club.FolderLocation(made.Path)); err != nil {
		t.Fatal(err)
	}
	if _, err := n.conn.Exec(`DELETE FROM sync_unfinished_clubs`); err != nil {
		t.Fatal(err)
	}
	n.restart(t, "pw-b")
	n.mustNotUndo(t, shared, club.ErrAlreadyInClub)
	before := n.tables(t)
	if err := n.svc.ConfirmCreate(context.Background(), made.ClubID); err != nil {
		t.Fatal(err)
	}
	mustEqual(t, "database", n.tables(t), before)
	if st := n.sync(t); st.Mode != club.StatusMember || !st.IsAdmin || st.LastError != "" {
		t.Fatalf("status %+v", st)
	}
}

// No private part of the recovery kit is in the database, a backup, the key files,
// the folder or the log, at any time.
func TestRecoveryKitIsStoredNowhere(t *testing.T) {
	ctx := context.Background()
	var logged bytes.Buffer
	log.SetOutput(&logged)
	defer log.SetOutput(os.Stderr)

	shared := t.TempDir()
	n, made := unconfirmed(t, shared)
	var secrets [][]byte
	remember := func(text string) {
		kit, err := identity.ParseRecoveryKit(text)
		if err != nil {
			t.Fatal(err)
		}
		seed := kit.Root.Sign.Seed()
		secrets = append(secrets, seed, []byte(hex.EncodeToString(seed)), []byte(kit.Root.Age.String()))
		for _, line := range strings.Split(text, "\n") {
			if _, value, ok := strings.Cut(line, "root-sign-key: "); ok {
				secrets = append(secrets, []byte(value))
			}
		}
		kit.Wipe()
	}
	remember(made.RecoveryKit)
	if len(secrets) != 4 || !bytes.Contains([]byte(made.RecoveryKit), secrets[3]) {
		t.Fatal("the kit has no secrets")
	}
	check := func(when string) {
		t.Helper()
		all := files(t, filepath.Dir(n.path), "")
		if len(all) == 0 || len(files(t, shared, "")) == 0 {
			t.Fatal("no files")
		}
		for name, data := range files(t, shared, "") {
			all[name] = data
		}
		all["log"] = logged.String()
		for name, data := range all {
			for _, s := range secrets {
				if strings.Contains(data, string(s)) {
					t.Errorf("%s: a private part of the kit is in %s", when, name)
				}
			}
		}
	}
	check("created")
	if err := n.svc.UndoCreate(ctx, false); err != nil {
		t.Fatal(err)
	}
	if len(n.undoBackups(t)) != 1 {
		t.Fatal("no backup")
	}
	check("undone")
	made, err := n.svc.Create(ctx, shared, "TSV", "Erika", "PC", "pw-b")
	if err != nil {
		t.Fatal(err)
	}
	remember(made.RecoveryKit)
	if err := n.svc.ConfirmCreate(ctx, made.ClubID); err != nil {
		t.Fatal(err)
	}
	n.sync(t)
	check("confirmed")
}

// Somebody kept the kit of a club that was not confirmed and used it on another
// device: the club is not given up, whatever the person agreed to.
func TestUndoCreateAfterKitWasUsed(t *testing.T) {
	n, made := unconfirmed(t, t.TempDir())
	r := newNode(t)
	if err := r.svc.Recover(context.Background(), made.Path, made.RecoveryKit, "Max", "PC", "pw-r", false, "", nil); err != nil {
		t.Fatal(err)
	}
	n.mustNotUndo(t, made.Path, club.ErrUnfinishedClubInUse)
}

// unreadGenesis is a folder whose club.json exists but cannot be read.
type unreadGenesis struct{ transport.Transport }

func (f unreadGenesis) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if path == layout.Genesis {
		return nil, errGone
	}
	return f.Transport.GetLimited(ctx, path, limit)
}

// Without club.json being readable, visible files of another device still count,
// also if the person agreed.
func TestUndoCreateWithUnreadableGenesis(t *testing.T) {
	n, made := unconfirmed(t, t.TempDir())
	n.svc.createFolder = func(tr transport.Transport) transport.Transport { return unreadGenesis{tr} }
	request := filepath.Join(made.Path, filepath.FromSlash(layout.RequestPath(strings.Repeat("a", 26))))
	if err := os.MkdirAll(filepath.Dir(request), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(request, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.mustNotUndo(t, made.Path, club.ErrUnfinishedClubInUse) // with and without agreement
	if err := os.Remove(request); err != nil {
		t.Fatal(err)
	}
	n.mustNotUndo(t, made.Path, club.ErrUnfinishedUnchecked)
	if err := n.svc.UndoCreate(context.Background(), true); err != nil {
		t.Fatal(err)
	}
}

// If the folder does not show whether another device used the club, it is only
// given up with the person's agreement.
func TestUndoCreateUnchecked(t *testing.T) {
	ctx := context.Background()
	for name, spoil := range map[string]func(t *testing.T, dir string){
		"empty": func(t *testing.T, dir string) { // a drive that is not connected
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(dir, 0o700); err != nil {
				t.Fatal(err)
			}
		},
		"without club.json": func(t *testing.T, dir string) {
			if err := os.Remove(filepath.Join(dir, layout.Genesis)); err != nil {
				t.Fatal(err)
			}
		},
		"another club": func(t *testing.T, dir string) {
			other, err := newNode(t).create(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(other.Path, dir); err != nil {
				t.Fatal(err)
			}
		},
		"directory as club.json": func(t *testing.T, dir string) {
			file := filepath.Join(dir, layout.Genesis)
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(file, 0o700); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			n, made := unconfirmed(t, t.TempDir())
			spoil(t, made.Path)
			data, folder := n.synced(t), files(t, made.Path, "")
			n.mustNotUndo(t, made.Path, club.ErrUnfinishedUnchecked)
			if err := n.svc.UndoCreate(ctx, true); err != nil {
				t.Fatal(err)
			}
			mustEqual(t, "undone", n.synced(t), data)
			mustEqual(t, "folder", files(t, made.Path, ""), folder)
			if st := n.status(t); st.Mode != "local" {
				t.Errorf("mode %s", st.Mode)
			}
		})
	}
}

// Choosing the folder again, the person sees which club was given up.
func TestMarkLeftBehind(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	marks := func(n *node, dir string) (out []bool) {
		t.Helper()
		info, err := CheckFolder(dir)
		if err != nil {
			t.Fatal(err)
		}
		n.svc.MarkLeftBehind(ctx, info)
		if info.Club != nil {
			out = append(out, info.Club.LeftBehind)
		}
		for _, c := range info.ClubsInside {
			out = append(out, c.LeftBehind)
		}
		return out
	}
	n, made := unconfirmed(t, shared)
	if err := n.svc.UndoCreate(ctx, false); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{shared, made.Path} {
		if got := marks(n, dir); len(got) != 1 || !got[0] {
			t.Errorf("%s: %v", dir, got)
		}
		if got := marks(newNode(t), dir); len(got) != 1 || got[0] {
			t.Errorf("%s on another device: %v", dir, got)
		}
	}
	again, err := n.create(shared)
	if err != nil {
		t.Fatal(err)
	}
	if got := marks(n, again.Path); len(got) != 1 || got[0] {
		t.Errorf("club in use: %v", got)
	}
}
