package club

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// The way out the user guide names after removing a board device in the app
// (docs/user/zusammenarbeit/notfallschluessel.md): the removal is signed by an
// admin device only, so the recovery kit is used once more on that device.
// The root-signed version then follows the revocation, and a competing version
// of the removed device stops nobody. Without the kit the same competitor
// stops the club.
func TestKitAfterRemovalStopsCompetitor(t *testing.T) {
	for _, tc := range []struct {
		name string
		// kit: the recovery kit is used after the removal.
		kit bool
		// seen: b knew the access list before the competitor arrived.
		seen bool
	}{
		{"kit used, b up to date", true, true},
		{"kit used, b was offline", true, false},
		{"kit not used, b up to date", false, true},
		{"kit not used, b was offline", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := newForkSetup(t)
			head, err := s.a.club.Revoke(ctx, s.c.dev.ID, nil)
			if err != nil {
				t.Fatal(err)
			}
			if tc.kit {
				head = s.a.recover(s.kit, "")
				if head.Author != acl.AuthorRoot || head.ACL.Version != s.base.ACL.Version+2 {
					t.Fatalf("the kit wrote v%d by %s", head.ACL.Version, head.Author)
				}
			}
			if tc.seen {
				s.b.refresh()
				s.b.mustFollow(head)
			}

			// c goes on from the version before its removal, on a longer branch.
			rival := s.signed(s.c, s.base, 7, nil)
			next := s.signed(s.c, rival, 8, nil)
			s.publish(rival, next, s.signed(s.c, next, 9, nil))

			for _, n := range []*node{s.a, s.b} {
				n.refresh()
				if !tc.kit {
					if n.club.Fork() == nil {
						t.Errorf("%s does not stop without the kit", n.name)
					}
					continue
				}
				n.mustFollow(head)
				n.reopen()
				n.refresh()
				n.mustFollow(head)
				if n.club.Head().Device(s.c.dev.ID).Active() {
					t.Errorf("%s: the removed device is active again", n.name)
				}
			}
			if !tc.kit {
				return
			}
			s.c.refresh()
			if s.c.club.Fork() != nil || s.c.club.Status() != StatusRevoked {
				t.Errorf("c: %s, fork %+v", s.c.club.Status(), s.c.club.Fork())
			}
			if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); err != nil {
				t.Errorf("the club cannot go on: %v", err)
			}
			s.currentKey([]*node{s.a, s.b}, s.c)
		})
	}
}

// A device that lost the board role can compete the same way, because it was
// an admin device in the version before (acl.Verify, rule 3). The guide names
// the same way out for it.
func TestKitAfterDemotionStopsCompetitor(t *testing.T) {
	for _, kit := range []bool{true, false} {
		s := newForkSetup(t)
		head, err := s.a.club.ChangeRole(ctx, s.c.dev.ID, acl.RoleCoach)
		if err != nil {
			t.Fatal(err)
		}
		if kit {
			head = s.a.recover(s.kit, "")
		}
		s.publish(s.signed(s.c, s.base, 7, nil))
		for _, n := range []*node{s.a, s.b} {
			n.refresh()
			if !kit {
				if n.club.Fork() == nil {
					t.Errorf("%s does not stop without the kit", n.name)
				}
				continue
			}
			n.mustFollow(head)
			if n.club.Head().IsAdmin(s.c.dev.ID) {
				t.Errorf("%s: c is an admin device again", n.name)
			}
		}
	}
}
