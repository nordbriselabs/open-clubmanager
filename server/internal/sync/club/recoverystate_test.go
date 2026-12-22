package club

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover the confirmation of the access list before the recovery
// kit signs it (§17.5).

// onACLList runs fn before the nth listing of acl/, counted from 1.
type onACLList struct {
	transport.Transport
	n  int
	fn func()
}

func (o *onACLList) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	if prefix == layout.ACLDir {
		if o.n--; o.n == 0 {
			o.fn()
		}
	}
	return o.Transport.List(c, prefix)
}

// folderFiles returns every file in the folder with its content.
func (s *forkSetup) folderFiles() map[string]string {
	s.t.Helper()
	files, err := s.mem.List(ctx, "")
	if err != nil {
		s.t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		b, err := s.mem.Get(ctx, f.Path)
		if err != nil {
			s.t.Fatal(err)
		}
		out[f.Path] = string(b)
	}
	return out
}

// changes returns how many rows n's database connection has written so far.
func (n *node) changes() int {
	n.t.Helper()
	return queryInt(n.t, n.conn, `SELECT total_changes()`)
}

func (s *forkSetup) revoke(prev *acl.Version, ms uint64, id string) *acl.Version {
	s.t.Helper()
	return s.signed(s.a, prev, ms, func(a *acl.ACL) {
		d := a.Device(id)
		d.Status, d.RevokedIn, d.Cutoff = acl.StatusRevoked, a.Version, map[db.Scope]acl.Cutoff{}
		for _, sc := range db.Scopes {
			if a.Roles[d.Role][sc].CanWrite() {
				d.Cutoff[sc] = acl.Cutoff{}
			}
		}
	})
}

// A member and a new device see the same access list, with and without a
// fork, and looking changes neither the folder nor the database.
func TestPreviewRecoveryChangesNothing(t *testing.T) {
	for _, fork := range []bool{false, true} {
		t.Run(fmt.Sprintf("fork=%v", fork), func(t *testing.T) {
			s := newForkSetup(t)
			x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
			if fork {
				s.publish(x, y)
			}
			files, before := s.folderFiles(), s.b.changes()
			member, err := s.b.club.PreviewRecovery(ctx, s.kit)
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := PreviewRecovery(ctx, s.mem, s.kit)
			if err != nil {
				t.Fatal(err)
			}
			if s.b.changes() != before || !maps.Equal(files, s.folderFiles()) {
				t.Error("the preview wrote something")
			}
			for name, st := range map[string]*RecoveryState{"member": member, "new": fresh} {
				if st.ID != member.ID || st.ClubName != "TSV" || st.Head.Sum != s.base.Sum || len(st.Head.Devices) != 3 || (st.Fork != nil) != fork {
					t.Errorf("%s: %+v", name, st)
				}
				if fork && (len(st.Fork.Tips) != 2 || st.Fork.Tip(x.Hash()) == nil || st.Fork.Tip(y.Hash()) == nil) {
					t.Errorf("%s: branches %+v", name, st.Fork.Tips)
				}
			}
			branch := ""
			if fork {
				branch = y.Hash()
			}
			d := newNode(t, "d", s.mem)
			c, v, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", branch, Confirmed(fresh.ID))
			if err != nil || !c.Head().IsAdmin(d.dev.ID) {
				t.Fatalf("new device: %v", err)
			}
			// The state the member saw is gone now, also with the choice made then.
			if _, err := s.b.club.Recover(ctx, s.kit, "", "", branch, Confirmed(member.ID)); !errors.Is(err, ErrStateChanged) {
				t.Fatalf("old confirmation: %v", err)
			}
			if member, err = s.b.club.PreviewRecovery(ctx, s.kit); err != nil || member.Head.Sum != v.Sum {
				t.Fatalf("second preview: %+v, %v", member, err)
			}
			if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(member.ID)); err != nil {
				t.Fatalf("member: %v", err)
			}
		})
	}
}

// A member keeps its confirmation when a sync ran in between that found
// nothing new.
func TestConfirmationOutlivesASync(t *testing.T) {
	s := newForkSetup(t)
	x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
	s.publish(x)
	s.a.refresh()
	s.publish(y)
	st, err := s.a.club.PreviewRecovery(ctx, s.kit)
	if err != nil {
		t.Fatal(err)
	}
	s.a.refresh()
	s.a.refresh()
	v, err := s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID))
	if err != nil {
		t.Fatal(err)
	}
	s.a.mustFollow(v)
}

// Whatever arrives between the preview and signing, also while the recovery
// already runs, refuses it: nothing is in the folder but what arrived, and a
// new device has kept its data and no club.
func TestRecoverRefusesAnotherState(t *testing.T) {
	type arrival struct {
		name   string
		fork   bool // a fork is known and shown before
		arrive func(s *forkSetup, x *acl.Version) *acl.Version
	}
	for _, tc := range []arrival{
		{"revocation", false, func(s *forkSetup, _ *acl.Version) *acl.Version { return s.revoke(s.base, 20, s.c.dev.ID) }},
		{"revocation on the chosen branch", true, func(s *forkSetup, x *acl.Version) *acl.Version { return s.revoke(x, 20, s.c.dev.ID) }},
		{"third branch", true, func(s *forkSetup, _ *acl.Version) *acl.Version { return s.signed(s.c, s.base, 21, nil) }},
	} {
		// 0: before the call. 1: before its first look at the folder. 2: right
		// before the last one, when the new version is ready to be signed.
		for _, moment := range []int{0, 1, 2} {
			for _, fresh := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/new=%v", tc.name, moment, fresh), func(t *testing.T) {
					s := newForkSetup(t)
					x, branch := s.signed(s.a, s.base, 7, nil), ""
					if tc.fork {
						s.publish(x, s.signed(s.c, s.base, 8, nil))
						branch = x.Hash()
					}
					s.b.refresh()
					st, err := s.b.club.PreviewRecovery(ctx, s.kit)
					if err != nil {
						t.Fatal(err)
					}
					late := tc.arrive(s, x)
					want := s.folderFiles()
					want[late.Path()], want[layout.SigPath(late.Path())] = string(late.Raw), string(late.Sig)
					tr := &onACLList{Transport: s.mem, n: moment, fn: func() { s.publish(late) }}
					if moment == 0 {
						s.publish(late)
					}

					if fresh {
						d := newNode(t, "d", s.mem)
						if _, err := d.conn.Exec(`INSERT INTO roles (id, name, updated_at) VALUES ('r1', 'Trainer', '2026-01-01T00:00:00.000Z')`); err != nil {
							t.Fatal(err)
						}
						cleared := false
						c, v, err := RecoverNew(ctx, d.conn, d.dev, tr, s.kit, "D", "PC", branch, Confirmed(st.ID),
							MakeRoom(func(context.Context) error { cleared = true; return nil }))
						if !errors.Is(err, ErrStateChanged) || c != nil || v != nil || cleared {
							t.Fatalf("club %v, version %v, cleared %v: %v", c, v, cleared, err)
						}
						if n := queryInt(t, d.conn, `SELECT (SELECT COUNT(*) FROM sync_club) + (SELECT COUNT(*) FROM sync_acl) + (SELECT COUNT(*) FROM sync_acl_branches) + (SELECT COUNT(*) FROM sync_keys)`); n != 0 {
							t.Error("the new device kept state of the club")
						}
						if queryInt(t, d.conn, `SELECT COUNT(*) FROM roles`) != 1 {
							t.Error("local data is gone")
						}
					} else {
						s.b.club.tr = tr
						before := s.b.changes()
						if v, err := s.b.club.Recover(ctx, s.kit, "", "", branch, Confirmed(st.ID)); !errors.Is(err, ErrStateChanged) || v != nil {
							t.Fatalf("version %v: %v", v, err)
						}
						if moment < 2 && s.b.changes() != before {
							t.Error("the member changed its database")
						}
					}
					if tr.n > 0 {
						t.Fatal("setup: nothing arrived")
					}
					if !maps.Equal(s.folderFiles(), want) {
						t.Error("the recovery wrote to the folder")
					}
				})
			}
		}
	}
}

// A refresh also tidies up in the folder: it writes invite markers, and a
// device in the access list deletes the files of its own join. A recovery
// refused by the last comparison has done neither; one that goes through
// has, once it is finished.
func TestRefusedRecoveryLeavesUpkeepUndone(t *testing.T) {
	for _, refused := range []bool{true, false} {
		s := newForkSetup(t)
		s.a.invite(acl.RoleCoach)
		if _, err := s.a.conn.Exec(`UPDATE sync_club SET join_reveal_written = 1`); err != nil {
			t.Fatal(err)
		}
		reveal := layout.RevealPath(s.a.dev.ID)
		s.mem.Put(reveal, []byte("{}"))
		full := s.folderFiles()
		markers := 0
		for p := range full {
			if strings.HasPrefix(p, layout.InvitesDir) {
				markers++
				if err := s.mem.Delete(ctx, p); err != nil {
					t.Fatal(err)
				}
			}
		}
		if markers == 0 {
			t.Fatal("setup: no invite marker")
		}
		st, err := s.a.club.PreviewRecovery(ctx, s.kit)
		if err != nil {
			t.Fatal(err)
		}
		want := s.folderFiles()
		if refused {
			late := s.revoke(s.base, 20, s.c.dev.ID)
			want[late.Path()], want[layout.SigPath(late.Path())] = string(late.Raw), string(late.Sig)
			s.a.club.tr = &onACLList{Transport: s.mem, n: 2, fn: func() { s.publish(late) }}
		}
		_, err = s.a.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID))
		files := s.folderFiles()
		if refused {
			if !errors.Is(err, ErrStateChanged) || !maps.Equal(files, want) {
				t.Errorf("refused: %v, %d files, want %d", err, len(files), len(want))
			}
			// The next sync catches up.
			s.a.refresh()
			files = s.folderFiles()
		} else if err != nil {
			t.Fatal(err)
		}
		if _, there := files[reveal]; there {
			t.Errorf("refused %v: the reveal is still there", refused)
		}
		for p := range full {
			if _, there := files[p]; !there && p != reveal {
				t.Errorf("refused %v: %s is missing", refused, p)
			}
		}
	}
}

// A device whose join is still pending reveals nothing for a recovery that is
// refused.
func TestRefusedRecoveryDoesNotContinueAJoin(t *testing.T) {
	s := newForkSetup(t)
	d := newNode(t, "d", s.mem)
	d.join(s.a.invite(acl.RoleCoach))
	s.a.requests() // writes the challenge
	st, err := d.club.PreviewRecovery(ctx, s.kit)
	if err != nil {
		t.Fatal(err)
	}
	late := s.revoke(st.Head, 1<<42, s.c.dev.ID)
	want := s.folderFiles()
	want[late.Path()], want[layout.SigPath(late.Path())] = string(late.Raw), string(late.Sig)
	d.club.tr = &onACLList{Transport: s.mem, n: 2, fn: func() { s.publish(late) }}
	if _, err := d.club.Recover(ctx, s.kit, "D", "PC", "", Confirmed(st.ID)); !errors.Is(err, ErrStateChanged) {
		t.Fatal(err)
	}
	if !maps.Equal(s.folderFiles(), want) {
		t.Error("the refused recovery changed the folder")
	}
	d.refresh()
	if _, err := s.mem.Get(ctx, layout.RevealPath(d.dev.ID)); err != nil {
		t.Errorf("the next sync does not continue the join: %v", err)
	}
}

// While the kit outweighs competing branches with several versions, a version
// nobody saw stops it: the fork stays open instead of being decided unseen.
func TestConfirmedRecoveryStopsAtAnUnseenVersion(t *testing.T) {
	for _, arrives := range []bool{false, true} {
		s := newForkSetup(t)
		x, y := s.signed(s.a, s.base, 7, nil), s.signed(s.c, s.base, 8, nil)
		low := s.signed(s.c, y, 22, nil)
		s.publish(x, y, low)
		for i := range uint64(2) {
			v := s.signed(s.c, y, 20+i, nil)
			s.publish(v)
			for j := range uint64(3) {
				v = s.rootSigned(v, 30+j)
				s.publish(v)
			}
		}
		st, err := s.a.club.PreviewRecovery(ctx, s.kit)
		if err != nil {
			t.Fatal(err)
		}
		unseen := s.signed(s.c, low, 40, nil)
		s.a.club.tr = &onACLCreate{Transport: s.mem, fn: func() {
			if arrives {
				arrives = false
				s.publish(unseen)
				unseen = nil
			}
		}}
		first, err := s.a.club.Recover(ctx, s.kit, "", "", low.Hash(), Confirmed(st.ID))
		if err != nil || first == nil || *first.Prev != low.Hash() {
			t.Fatalf("first version %v: %v", first, err)
		}
		if unseen != nil {
			if s.a.club.Fork() != nil || s.a.club.Head().ACL.Version != 9 {
				t.Fatalf("without an arrival: head v%d, fork %+v", s.a.club.Head().ACL.Version, s.a.club.Fork())
			}
			continue
		}
		s.a.refresh()
		f := s.a.club.Fork()
		if f == nil || f.Tip(first.Hash()) == nil {
			t.Fatalf("the unseen version was decided: %+v", f)
		}
	}
}

// Only what the folder holds now is shown or confirmed, never what the
// device remembers.
func TestRecoveryStateNeedsTheFolder(t *testing.T) {
	s := newForkSetup(t)
	st, err := s.b.club.PreviewRecovery(ctx, s.kit)
	if err != nil {
		t.Fatal(err)
	}
	offline := errors.New("offline")
	acls := transport.NewMemory()
	for p, b := range s.folderFiles() {
		if !strings.HasPrefix(p, layout.ACLDir) {
			acls.Put(p, []byte(b))
		}
	}
	for name, tr := range map[string]transport.Transport{
		"empty":       transport.NewMemory(),
		"without ACL": acls,
		"error":       &failingFolder{Transport: s.mem, err: offline},
	} {
		s.b.club.tr = tr
		before := s.b.changes()
		if _, err := s.b.club.PreviewRecovery(ctx, s.kit); !errors.Is(err, ErrFolderUnreadable) {
			t.Errorf("%s: preview on a member: %v", name, err)
		}
		if _, err := PreviewRecovery(ctx, tr, s.kit); !errors.Is(err, ErrFolderUnreadable) {
			t.Errorf("%s: preview on a new device: %v", name, err)
		}
		if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); !errors.Is(err, ErrFolderUnreadable) {
			t.Errorf("%s: recover: %v", name, err)
		}
		if s.b.changes() != before {
			t.Errorf("%s: the database changed", name)
		}
	}
}

// failingFolder fails every read.
type failingFolder struct {
	transport.Transport
	err error
}

func (f *failingFolder) List(context.Context, string) ([]transport.FileInfo, error) {
	return nil, f.err
}
func (f *failingFolder) Get(context.Context, string) ([]byte, error) { return nil, f.err }

// A wrong kit sees nothing, and an empty confirmation confirms nothing.
func TestRecoveryStateNeedsTheKit(t *testing.T) {
	s := newForkSetup(t)
	other := newNode(t, "other", transport.NewMemory())
	kit := other.create("FC")
	foreign := kit.Text()
	kit.Wipe()
	for text, want := range map[string]error{foreign: ErrKitMismatch, "no kit": identity.ErrBadRecoveryKit} {
		if st, err := s.b.club.PreviewRecovery(ctx, text); !errors.Is(err, want) || st != nil {
			t.Errorf("member: %+v, %v", st, err)
		}
		if st, err := PreviewRecovery(ctx, s.mem, text); !errors.Is(err, want) || st != nil {
			t.Errorf("new device: %+v, %v", st, err)
		}
	}
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed("")); !errors.Is(err, ErrStateChanged) {
		t.Errorf("empty confirmation: %v", err)
	}
}

// A recovery that fails before anything is signed leaves the device without
// a club, so that it can be repeated.
func TestRecoverNewCanBeRepeated(t *testing.T) {
	s := newForkSetup(t)
	d := newNode(t, "d", s.mem)
	full := errors.New("disk full")
	if _, _, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", "", MakeRoom(func(context.Context) error { return full })); !errors.Is(err, full) {
		t.Fatal(err)
	}
	if queryInt(t, d.conn, `SELECT COUNT(*) FROM sync_club`) != 0 {
		t.Fatal("the club was kept")
	}
	if _, _, err := RecoverNew(ctx, d.conn, d.dev, s.mem, s.kit, "D", "PC", ""); err != nil {
		t.Fatal(err)
	}
}
