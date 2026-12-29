package engine

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The tests of this file cover a revocation in a scope that syncing does not
// complete although every file in question is validly signed (§17.4, issue
// #579): the position may still lie on another branch of the stream than the
// one the other devices follow.

func stopped(scopes ...db.Scope) club.ChangeLossError {
	return club.ChangeLossError{UnknownScopes: club.UnknownScopes{Unknown: scopes, Stopped: scopes}}
}

// The signature over a segment proves who wrote it, not that this device
// stands where it has to connect to. In both cases a and r applied both
// segments of w, and x stops at a position they never had.
func TestRevokeAsksAfterWrongPrev(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// setup returns the hash x holds for w's segment 1.
		setup func(c *unknownClub) string
	}{
		{"snapshot with a wrong hash, its segment gone", func(c *unknownClub) string {
			// The older snapshot is gone too, as after a compaction.
			for _, path := range []string{c.path(1), c.a.initialSnapshot(fin)} {
				if err := c.mem.Delete(ctx, path); err != nil {
					c.t.Fatal(err)
				}
			}
			wrong := wire.Hash([]byte("not the first segment"))
			c.r.writeSnapshotAt(fin, 1, func(s *replica.Snapshot) {
				s.Rows = slices.DeleteFunc(s.Rows, func(r replica.Row) bool { return r.PK["id"] == "t2" })
			}, map[string]segment.Frontier{c.w.dev.ID: {Seq: 1, Hash: &wrong}})
			return wrong
		}},
		{"two segments signed at one seq", func(c *unknownClub) string {
			other := c.w.craft(craft{scope: fin, seq: 1, ops: []op.Op{transactionOp("other", "0000019a1b2c-0001", "income")}})
			c.mem.Put(c.path(1), other)
			return wire.Hash(other)
		}},
	} {
		for name, revoke := range revokeWays {
			t.Run(tc.name+", "+name, func(t *testing.T) {
				c := newUnknownClub(t)
				hash := tc.setup(c)
				c.recover()
				c.stop()
				c.refused(revoke, stopped(fin))
				c.refused(revoke, stopped(fin), club.AcceptLost(db.Scopes...))
				v, err := revoke(c, club.AcceptUnknown(fin))
				if err != nil {
					t.Fatal(err)
				}
				if cut := v.Device(c.w.dev.ID).Cutoff[fin]; !cut.Equal(acl.Cutoff{Seq: 1, Hash: &hash}) {
					t.Errorf("cutoff %+v, want 1 with %s", cut, hash)
				}
			})
		}
	}
}

// A fork stored at a floor of the enrollment checkpoint leaves the scope
// unknown for good, whichever device it belongs to.
func TestRevokeSaysSyncDoesNotHelpAfterFork(t *testing.T) {
	t.Parallel()
	forks := map[string]func(t *testing.T) (a, x, j *node){
		"base fork": func(t *testing.T) (a, x, j *node) {
			a, x, j, _, _ = baseForkClub(t, true, signedByA)
			if rep := j.sync(); len(rep.BaseForks) != 1 {
				t.Fatalf("setup: %+v", rep)
			}
			return a, x, j
		},
		"floor fork": func(t *testing.T) (a, x, j *node) {
			a, j = pinnedClub(t)
			x = newNode(t, "x", a.tr)
			a.admit(x, acl.RoleBoard)
			syncAll(a, x)
			fl := segmentFloor(t, a, 1)
			fl.Seq = 2
			a.admitPinned(j, acl.RoleBoard, streamsFloor(a, fl))
			if rep := j.sync(); len(rep.FloorForks) != 1 {
				t.Fatalf("setup: %+v", rep)
			}
			return a, x, j
		},
	}
	for fork, setup := range forks {
		for _, own := range []bool{true, false} {
			for _, kit := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s, of the removed device %v, kit %v", fork, own, kit), func(t *testing.T) {
					a, x, j := setup(t)
					target := x.dev.ID
					if own {
						target = a.dev.ID
					}
					revoke := func(opts ...club.RevokeOption) (*acl.Version, error) {
						if kit {
							return j.club.RevokeWithRoot(ctx, a.kit, target, nil, opts...)
						}
						return j.club.Revoke(ctx, target, nil, opts...)
					}
					want := []db.Scope{core}
					// Syncing again changes nothing.
					for range 2 {
						got, err := j.club.UnknownScopes(ctx, j.club.Head().ACL, target)
						if err != nil || !slices.Equal(got.Unknown, want) || !slices.Equal(got.Stopped, want) || len(got.Unreadable) != 0 {
							t.Errorf("shown before: %+v, %v", got, err)
						}
						var loss *club.ChangeLossError
						if v, err := revoke(); v != nil || !errors.As(err, &loss) || !slices.Equal(loss.Unknown, want) || !slices.Equal(loss.Stopped, want) {
							t.Fatalf("without consent: revoked %v, %v", v != nil, err)
						}
						j.sync()
					}
					if v, err := revoke(club.AcceptUnknown(core)); err != nil || v.Device(target).Active() {
						t.Fatalf("with consent: %v", err)
					}
				})
			}
		}
	}
}
