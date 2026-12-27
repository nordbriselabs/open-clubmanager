package engine

import (
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// Both branches started epoch 2, with different keys. b wrote with the key of
// the lost one, and only its backup still has that key. After the restore b
// reads its own segment again, so its change is not lost (§8.4, ADR 0010).
func TestRestoredKeyReadsOwnSegment(t *testing.T) {
	s := newBranchClub(t, acl.RoleCoach)
	before := s.b.club.Head().ACL.Version
	if _, err := s.b.club.Revoke(ctx, s.c.dev.ID, nil); err != nil {
		t.Fatal(err)
	}
	s.b.sync()
	backup := s.b.backupOf()
	member := s.b.member(2, "Only", "There").ID
	s.b.sync()
	s.choose(s.b.club.Chain()[before:], func() (*acl.Version, error) {
		// a does not see b's key files; the cloud client then keeps a's.
		for _, sc := range db.Scopes {
			files, err := s.mem.List(ctx, layout.KeysDir+string(sc)+"/2/")
			if err != nil {
				return nil, err
			}
			for _, f := range files {
				if err := s.mem.Delete(ctx, f.Path); err != nil {
					return nil, err
				}
			}
		}
		return s.a.club.Revoke(ctx, s.c.dev.ID, nil)
	})
	s.b.refresh()
	if e := s.b.club.Head().Epochs[core]; e != 2 {
		t.Fatalf("setup: epoch %d on the chosen branch", e)
	}
	// The replaced database never had the key of the lost branch, as after its
	// file was replaced by an older copy.
	s.b.exec(`DELETE FROM sync_key_drafts`)

	s.b.mustRestore(backup)
	if s.b.has(member) {
		t.Fatal("setup: the backup holds the change")
	}
	rep := s.b.sync()
	if len(rep.MissingKeys)+len(rep.Incomplete) != 0 || !s.b.settled() || !s.b.has(member) {
		t.Fatalf("keys %v, incomplete %v, settled %v, member %v", rep.MissingKeys, rep.Incomplete, s.b.settled(), s.b.has(member))
	}
	syncAll(s.a, s.b, s.d)
	for _, n := range []*node{s.a, s.d} {
		if !n.has(member) {
			t.Errorf("%s lacks the change", n.name)
		}
	}
	converged(t, nil, s.a, s.b, s.d)
}
