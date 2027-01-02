package engine

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club/clubtest"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover a revocation by a device that does not know
// how far the other one's streams go (§17.4, issue #566): its cutoff would
// discard, on every device, changes that others have applied.

const bank, fin = db.ScopeMembersBank, db.ScopeFinance

// unknownClub is a club of a and r (board), which applied the two finance
// segments of w (treasurer). A further device x revokes w.
type unknownClub struct {
	t          *testing.T
	mem        *transport.Memory
	a, r, w, x *node
	hashes     []string // of w's finance segments
	// blocked is the file x cannot read.
	blocked string
}

func newUnknownClub(t *testing.T) *unknownClub {
	t.Helper()
	v := newVoidClub(t, acl.RoleTreasurer)
	mem := v.mem
	c := &unknownClub{t: t, mem: mem, a: v.a, r: v.r, w: v.w}
	c.x = newNode(t, "x", &blockedTransport{mem, &c.blocked})
	for i := range 2 {
		cr := craft{scope: fin, seq: uint64(i + 1), ops: []op.Op{transactionOp(fmt.Sprintf("t%d", i+1), fmt.Sprintf("0000019a1b2c-%04x", i+1), "income")}}
		if i > 0 {
			cr.prev = &c.hashes[i-1]
		}
		raw := c.w.craft(cr)
		mem.Put(c.path(i+1), raw)
		c.hashes = append(c.hashes, wire.Hash(raw))
	}
	c.a.sync()
	c.wantKept(2)
	return c
}

// blockedTransport cannot read one file, as while the folder is offline.
type blockedTransport struct {
	transport.Transport
	path *string
}

var errBlocked = errors.New("folder offline")

func (b *blockedTransport) Get(ctx context.Context, path string) ([]byte, error) {
	if *b.path != "" && strings.HasPrefix(path, *b.path) {
		return nil, errBlocked
	}
	return b.Transport.Get(ctx, path)
}

func (b *blockedTransport) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if *b.path != "" && strings.HasPrefix(path, *b.path) {
		return nil, errBlocked
	}
	return b.Transport.GetLimited(ctx, path, limit)
}

func (c *unknownClub) path(seq int) string { return layout.SegmentPath(c.w.dev.ID, fin, uint64(seq)) }

// wantKept checks that exactly the first n transactions of w are left on r.
func (c *unknownClub) wantKept(n int) {
	c.t.Helper()
	c.r.sync()
	c.r.sync()
	want := ""
	for i := range n {
		want += fmt.Sprintf("id=t%d \n", i+1)
	}
	if got := c.r.rows(`SELECT id FROM finance_transactions ORDER BY id`); got != want {
		c.t.Errorf("transactions on r:\n%swant\n%s", got, want)
	}
}

// recover admits x with the recovery kit.
func (c *unknownClub) recover() {
	c.t.Helper()
	v, _, err := club.RecoverNew(ctx, c.x.conn, c.x.dev, c.x.tr, c.a.kit, "Person x", "Laptop", "")
	if err != nil {
		c.t.Fatal(err)
	}
	c.x.attach(v)
}

// stop lets x sync until w's finance stream is quarantined.
func (c *unknownClub) stop() {
	c.t.Helper()
	for range DefaultMaxAttempts {
		c.x.sync()
	}
	if st, seq := c.x.stream(c.w.dev.ID, fin); st != StatusQuarantined || seq != 1 {
		c.t.Fatalf("setup: stream %s at %d", st, seq)
	}
}

// restoreOld lets x restore a backup from before w's second finance segment,
// although it had read that one since (issue #578).
func (c *unknownClub) restoreOld() {
	c.t.Helper()
	second, err := c.mem.Get(ctx, c.path(2))
	if err != nil {
		c.t.Fatal(err)
	}
	if err := c.mem.Delete(ctx, c.path(2)); err != nil {
		c.t.Fatal(err)
	}
	c.recover()
	c.x.sync()
	backup := filepath.Join(c.t.TempDir(), "backup.db")
	c.x.exec(`VACUUM INTO ?`, backup)
	c.mem.Put(c.path(2), second)
	syncAll(c.a, c.x)
	if _, seq := c.x.stream(c.w.dev.ID, fin); seq != 2 {
		c.t.Fatalf("setup: x read up to %d before the restore", seq)
	}
	if reason := c.x.restoreBackup(backup); reason != "" {
		c.t.Fatalf("setup: restore blocked: %s", reason)
	}
	if st, seq := c.x.stream(c.w.dev.ID, fin); st != StatusOK || seq != 1 {
		c.t.Fatalf("setup: stream %s at %d after the restore", st, seq)
	}
}

func (c *unknownClub) state() (files map[string]string, rows string, head [32]byte) {
	c.t.Helper()
	list, err := c.mem.List(ctx, "")
	if err != nil {
		c.t.Fatal(err)
	}
	files = map[string]string{}
	for _, f := range list {
		raw, err := c.mem.Get(ctx, f.Path)
		if err != nil {
			c.t.Fatal(err)
		}
		files[f.Path] = string(raw)
	}
	for _, q := range []string{
		`SELECT * FROM sync_keys ORDER BY scope, epoch`,
		`SELECT scope, epoch, recipient FROM sync_key_files ORDER BY scope, epoch, recipient`,
		`SELECT COUNT(*) FROM sync_key_drafts`, `SELECT version, hash FROM sync_acl ORDER BY version`,
	} {
		rows += c.x.rows(q)
	}
	return files, rows, c.x.club.Head().Sum
}

// revokeWays are the two calls the check applies to.
var revokeWays = map[string]func(c *unknownClub, opts ...club.RevokeOption) (*acl.Version, error){
	"Revoke": func(c *unknownClub, opts ...club.RevokeOption) (*acl.Version, error) {
		return c.x.club.Revoke(ctx, c.w.dev.ID, nil, opts...)
	},
	"RevokeWithRoot": func(c *unknownClub, opts ...club.RevokeOption) (*acl.Version, error) {
		return c.x.club.RevokeWithRoot(ctx, c.a.kit, c.w.dev.ID, nil, opts...)
	},
}

// refused checks that x refuses the revocation of w for exactly want and that
// nothing changed.
func (c *unknownClub) refused(revoke func(c *unknownClub, opts ...club.RevokeOption) (*acl.Version, error), want club.ChangeLossError, opts ...club.RevokeOption) {
	c.t.Helper()
	c.x.refresh()
	files, rows, head := c.state()
	v, err := revoke(c, opts...)
	var loss *club.ChangeLossError
	if v != nil || !errors.As(err, &loss) || !slices.Equal(loss.Scopes, want.Scopes) || !slices.Equal(loss.Unknown, want.Unknown) ||
		!slices.Equal(loss.Unreadable, want.Unreadable) || !slices.Equal(loss.Stopped, want.Stopped) {
		c.t.Fatalf("revoked %v, %v; want %v", v != nil, err, &want)
	}
	files2, rows2, head2 := c.state()
	if !maps.Equal(files, files2) || rows != rows2 || head != head2 {
		c.t.Error("the refused revocation changed something")
	}
}

func unknown(scopes ...db.Scope) club.ChangeLossError {
	return club.ChangeLossError{UnknownScopes: club.UnknownScopes{Unknown: scopes}}
}

func TestRevokeAsksWhenPositionUnknown(t *testing.T) {
	t.Parallel()
	const keeper = "keeper"
	for _, tc := range []struct {
		name  string
		setup func(c *unknownClub)
		want  club.ChangeLossError
		// cutoff in finance, which is also what is left of w's changes.
		cutoff int
	}{
		{name: "complete, with changes", setup: func(c *unknownClub) {
			c.recover()
			c.x.sync()
		}, cutoff: 2},
		{name: "no read access", setup: func(c *unknownClub) {
			if _, err := clubtest.AddRole(ctx, c.a.club, c.mem, keeper, acl.Role{core: acl.Read, db.ScopeAdmin: acl.ReadWrite}); err != nil {
				c.t.Fatal(err)
			}
			c.a.admit(c.x, keeper)
			c.x.sync()
		}, want: club.ChangeLossError{UnknownScopes: club.UnknownScopes{Unknown: []db.Scope{bank, fin}, Unreadable: []db.Scope{bank, fin}}}},
		{name: "recovered before the first sync", setup: (*unknownClub).recover, want: unknown(bank, fin)},
		{name: "invited before the first sync", setup: func(c *unknownClub) { c.a.admit(c.x, acl.RoleBoard) }, want: unknown(bank, fin)},
		{name: "larger role with more to read", setup: func(c *unknownClub) {
			c.a.admit(c.x, acl.RoleCoach)
			c.x.sync()
			if _, err := c.a.club.ChangeRole(ctx, c.x.dev.ID, acl.RoleBoard); err != nil {
				c.t.Fatal(err)
			}
		}, want: unknown(bank, fin)},
		{name: "rebuild pending", setup: func(c *unknownClub) {
			c.recover()
			c.x.sync()
			c.x.exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('finance', 'dev-x', 'finance', 'no_base')`)
		}, want: unknown(fin), cutoff: 2},
		// The positions of a marked scope prove nothing (ADR 0014, section 5), and no
		// sync changes that. With consent the position is the cutoff all the same.
		{name: "scope marked as not verified", setup: func(c *unknownClub) {
			c.recover()
			c.x.sync()
			c.x.setMark(fin, MarkOtherBase)
			c.x.sync()
		}, want: stopped(fin), cutoff: 2},
		{name: "floor of the checkpoint not reached", setup: func(c *unknownClub) {
			sum, err := wire.ParseHash(c.hashes[1])
			if err != nil {
				c.t.Fatal(err)
			}
			c.a.admitPinned(c.x, acl.RoleBoard, func(cp *checkpoint.Checkpoint) {
				cp.Scopes[fin] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{c.w.dev.ID: {Seq: 2, Hash: &sum}}}
			})
			if err := c.mem.Delete(ctx, c.path(2)); err != nil {
				c.t.Fatal(err)
			}
			c.x.sync()
		}, want: unknown(fin), cutoff: 1},
		{name: "stream waiting", setup: func(c *unknownClub) {
			c.recover()
			c.mem.Put(c.path(2), []byte("still syncing"))
			c.x.sync()
		}, want: unknown(fin), cutoff: 1},
		// A file that arrived only in part stops the stream after some syncs,
		// but says nothing about how far it goes.
		{name: "stream quarantined at half a file", setup: func(c *unknownClub) {
			c.recover()
			raw, err := c.mem.Get(ctx, c.path(2))
			if err != nil {
				c.t.Fatal(err)
			}
			c.mem.Put(c.path(2), raw[:len(raw)/2])
			c.stop()
		}, want: club.ChangeLossError{UnknownScopes: club.UnknownScopes{Unknown: []db.Scope{fin}, Stopped: []db.Scope{fin}}}, cutoff: 1},
		// It read the scope once, but not what was written while it could not.
		{name: "read access lost and given back", setup: func(c *unknownClub) {
			second, err := c.mem.Get(ctx, c.path(2))
			if err != nil {
				c.t.Fatal(err)
			}
			if err := c.mem.Delete(ctx, c.path(2)); err != nil {
				c.t.Fatal(err)
			}
			c.recover()
			c.x.sync()
			c.a.refresh()
			c.a.lowerRole(c.x, acl.RoleCoach)
			c.x.sync()
			c.mem.Put(c.path(2), second)
			if _, err := c.a.club.ChangeRole(ctx, c.x.dev.ID, acl.RoleBoard); err != nil {
				c.t.Fatal(err)
			}
		}, want: unknown(bank, fin), cutoff: 1},
		// The device signed an invalid segment: nobody goes on behind it, and its
		// last valid segment is where the stream is to end.
		{name: "stream quarantined at a signed fault", setup: func(c *unknownClub) {
			c.recover()
			c.mem.Put(c.path(2), c.w.craft(craft{scope: fin, seq: 2, prev: &c.hashes[0], plain: []byte("no ops"),
				ops: []op.Op{transactionOp("t2", "0000019a1b2c-0002", "income")}}))
			c.stop()
		}, cutoff: 1},
		{name: "stream quarantined at a signed value the tables refuse", setup: func(c *unknownClub) {
			c.recover()
			c.mem.Put(c.path(2), c.w.craft(craft{scope: fin, seq: 2, prev: &c.hashes[0],
				ops: []op.Op{transactionOp("t2", "0000019a1b2c-0002", "neither")}}))
			c.stop()
		}, cutoff: 1},
		// The base is loaded and the first segment applied, and no stream shows
		// that the sync stopped there. It goes on failing.
		{name: "first sync interrupted", setup: func(c *unknownClub) {
			c.recover()
			c.blocked = c.path(2)
			for range 2 {
				if _, err := c.x.eng.Sync(ctx); !errors.Is(err, errBlocked) {
					c.t.Fatalf("setup: %v", err)
				}
			}
			if st, seq := c.x.stream(c.w.dev.ID, fin); st != StatusOK || seq != 1 {
				c.t.Fatalf("setup: stream %s at %d", st, seq)
			}
		}, want: unknown(fin), cutoff: 1},
		{name: "first sync fails at once", setup: func(c *unknownClub) {
			c.recover()
			c.blocked = "snapshots/"
			for range 2 {
				if _, err := c.x.eng.Sync(ctx); !errors.Is(err, errBlocked) {
					c.t.Fatalf("setup: %v", err)
				}
			}
		}, want: unknown(bank, fin)},
		// The position fell back to the backup, and no stream shows it. With
		// consent it is the cutoff, not 0.
		{name: "backup restored", setup: (*unknownClub).restoreOld, want: unknown(bank, fin), cutoff: 1},
		// Only the scopes the sync went through since are known again.
		{name: "backup restored, next sync interrupted", setup: func(c *unknownClub) {
			c.restoreOld()
			c.blocked = c.path(2)
			if _, err := c.x.eng.Sync(ctx); !errors.Is(err, errBlocked) {
				c.t.Fatalf("setup: %v", err)
			}
		}, want: unknown(fin), cutoff: 1},
	} {
		for name, revoke := range revokeWays {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				c := newUnknownClub(t)
				tc.setup(c)
				if len(tc.want.Unknown) > 0 {
					c.refused(revoke, tc.want)
					// Neither part of the areas nor consent to the other kind of loss.
					c.refused(revoke, tc.want, club.AcceptUnknown(tc.want.Unknown[1:]...), club.AcceptLost(db.Scopes...))
					// The state is stored: a restart changes nothing.
					again, err := club.Open(ctx, c.x.conn, c.x.dev, c.x.tr)
					if err != nil {
						t.Fatal(err)
					}
					c.x.attach(again)
					c.refused(revoke, tc.want)
					got, err := c.x.club.UnknownScopes(ctx, c.x.club.Head().ACL, c.w.dev.ID)
					if err != nil || !slices.Equal(got.Unknown, tc.want.Unknown) || !slices.Equal(got.Unreadable, tc.want.Unreadable) {
						t.Errorf("shown before: %+v, %v", got, err)
					}
				}
				v, err := revoke(c, club.AcceptUnknown(tc.want.Unknown...))
				if err != nil {
					t.Fatal(err)
				}
				cut := v.Device(c.w.dev.ID).Cutoff
				want := acl.Cutoff{Seq: uint64(tc.cutoff)}
				if tc.cutoff > 0 {
					want.Hash = &c.hashes[tc.cutoff-1]
				}
				if len(cut) != 2 || !cut[fin].Equal(want) || !cut[bank].Equal(acl.Cutoff{}) {
					t.Errorf("cutoffs %+v, want %+v for finance and 0 for the bank details", cut, want)
				}
				c.wantKept(tc.cutoff)
			})
		}
	}
}

// The safe way: after a sync nobody has to agree to anything, and the others
// keep the changes.
func TestRevokeAfterSyncKeepsChanges(t *testing.T) {
	t.Parallel()
	for before, setup := range map[string]func(c *unknownClub){
		"recovered":       (*unknownClub).recover,
		"backup restored": (*unknownClub).restoreOld,
	} {
		for name, revoke := range revokeWays {
			t.Run(before+", "+name, func(t *testing.T) {
				c := newUnknownClub(t)
				setup(c)
				c.refused(revoke, unknown(bank, fin))
				c.x.sync()
				v, err := revoke(c)
				if err != nil {
					t.Fatal(err)
				}
				if cut := v.Device(c.w.dev.ID).Cutoff[fin]; cut.Seq != 2 {
					t.Errorf("cutoff %+v", cut)
				}
				c.wantKept(2)
			})
		}
	}
}

// A club with one device has nobody to remove: a restore changes nothing for
// it, and the next sync goes through.
func TestRestoreOfSingleDeviceClub(t *testing.T) {
	a := newNode(t, "a", transport.NewMemory())
	a.create()
	a.member(1, "Anna", "A")
	a.sync()
	backup := filepath.Join(t.TempDir(), "backup.db")
	a.exec(`VACUUM INTO ?`, backup)
	if reason := a.restoreBackup(backup); reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	if rep := a.sync(); len(rep.Incomplete) != 0 {
		t.Errorf("incomplete %v", rep.Incomplete)
	}
	a.member(2, "Bert", "B")
	a.sync()
	if n := a.count(`SELECT COUNT(*) FROM sync_scopes WHERE unread = 1`); n != 0 {
		t.Errorf("%d scopes unread after a sync", n)
	}
}

// Consent covers what the person saw. A larger role of w since then adds
// scopes, and a rebuild that has become due as well.
func TestRevokeRefusesStaleUnknownConsent(t *testing.T) {
	t.Parallel()
	for name, revoke := range revokeWays {
		t.Run(name, func(t *testing.T) {
			c := newUnknownClub(t)
			c.recover()
			shown := club.AcceptUnknown(bank, fin)
			if _, err := c.a.club.ChangeRole(ctx, c.w.dev.ID, acl.RoleBoard); err != nil {
				t.Fatal(err)
			}
			c.refused(revoke, unknown(db.Scopes...), shown)
			c.x.sync()
			c.x.exec(`INSERT INTO sync_rebuild_pending (scope, device_id, cause_scope, reason) VALUES ('inventory', 'dev-x', 'inventory', 'no_base')`)
			c.refused(revoke, unknown(db.ScopeInventory), shown)
			if _, err := revoke(c, club.AcceptUnknown(db.ScopeInventory)); err != nil {
				t.Fatal(err)
			}
			c.wantKept(2)
		})
	}
}

// Together with former rights (issue #557) one refusal names both, and each
// needs its own consent.
func TestRevokeUnknownAndFormerRights(t *testing.T) {
	t.Parallel()
	for name, revoke := range revokeWays {
		t.Run(name, func(t *testing.T) {
			c := newUnknownClub(t)
			c.a.lowerRole(c.w, acl.RoleSecretary)
			c.recover()
			want := unknown(core, db.ScopeMembersContact)
			want.Scopes = []db.Scope{bank, fin}
			c.refused(revoke, want)
			c.refused(revoke, want, club.AcceptLost(want.Scopes...))
			c.refused(revoke, want, club.AcceptUnknown(want.Unknown...))
			c.refused(revoke, want, club.AcceptLost(want.Unknown...), club.AcceptUnknown(want.Scopes...))
			if _, err := revoke(c, club.AcceptLost(want.Scopes...), club.AcceptUnknown(want.Unknown...)); err != nil {
				t.Fatal(err)
			}
			c.wantKept(0)
		})
	}
}

// After a branch of the ACL was left (§8.3) the positions are still those of
// that branch: here a segment that was void there counts now. Until the next
// sync has checked that, the app asks, also if the revocation itself is what
// takes over the other branch.
func TestRevokeAsksAfterBranchLeft(t *testing.T) {
	t.Parallel()
	for name, revoke := range map[string]func(d *node, kit, device string, opts ...club.RevokeOption) (*acl.Version, error){
		"Revoke": func(d *node, _, device string, opts ...club.RevokeOption) (*acl.Version, error) {
			return d.club.Revoke(ctx, device, nil, opts...)
		},
		"RevokeWithRoot": func(d *node, kit, device string, opts ...club.RevokeOption) (*acl.Version, error) {
			return d.club.RevokeWithRoot(ctx, kit, device, nil, opts...)
		},
	} {
		for _, refresh := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s, refresh before %v", name, refresh), func(t *testing.T) {
				s, member := voidThenCounts(t)
				if refresh {
					s.d.refresh()
				}
				v, err := revoke(s.d, s.a.kit, s.c.dev.ID)
				var loss *club.ChangeLossError
				if v != nil || !errors.As(err, &loss) || !slices.Equal(loss.Unknown, db.Scopes) || !s.d.club.Head().Device(s.c.dev.ID).Active() {
					t.Fatalf("while the check is due: revoked %v, %v", v != nil, err)
				}
				s.d.sync()
				if v, err = revoke(s.d, s.a.kit, s.c.dev.ID); err != nil {
					t.Fatal(err)
				}
				if cut := v.Device(s.c.dev.ID).Cutoff[core]; cut.Seq != 1 {
					t.Errorf("cutoff %+v, want 1", cut)
				}
				syncAll(s.a, s.d)
				if !s.a.has(member) || !s.d.has(member) {
					t.Error("the member is gone")
				}
			})
		}
	}
}

// Making a revocation final with the recovery kit asks nothing, also on a
// device that knows no position.
func TestConfirmRevocationWithoutPositions(t *testing.T) {
	c := newUnknownClub(t)
	if _, err := c.a.club.Revoke(ctx, c.w.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	c.a.admit(c.x, acl.RoleBoard)
	if v, err := c.x.club.RevokeWithRoot(ctx, c.a.kit, c.w.dev.ID, nil); err != nil || v.Author != acl.AuthorRoot {
		t.Fatalf("%+v, %v", v, err)
	}
	c.wantKept(2)
}
