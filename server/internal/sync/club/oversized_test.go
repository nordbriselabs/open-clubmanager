package club

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// aclReads fails the test when a file of the access list is read without a limit.
type aclReads struct {
	transport.Transport
	t *testing.T
}

func (r aclReads) Get(ctx context.Context, path string) ([]byte, error) {
	if strings.HasPrefix(path, layout.ACLDir) {
		r.t.Errorf("%s read without a limit", path)
	}
	return r.Transport.Get(ctx, path)
}

// A list or signature in the folder that is too large is an invalid file, as a damaged one
// is: the sync goes on with the other versions, the preview of the recovery kit warns, and
// the kit can still be used.
func TestOversizedACLFile(t *testing.T) {
	for _, file := range []string{"list", "signature"} {
		t.Run(file, func(t *testing.T) {
			s := newForkSetup(t)
			bad := s.signed(s.a, s.base, 100, nil)
			list, sig := bad.Raw, bad.Sig
			if file == "list" {
				list = append(slices.Clone(list), make([]byte, acl.MaxFile+1-len(list))...)
			} else {
				sig = append(slices.Clone(sig), bytes.Repeat([]byte("x"), acl.MaxSigFile+1-len(sig))...)
			}
			s.mem.Put(bad.Path(), list)
			s.mem.Put(layout.SigPath(bad.Path()), sig)
			s.b.club.tr = aclReads{s.mem, t}
			res := s.b.refresh()
			if len(res.Rejected) != 1 || res.Rejected[0].Path != bad.Path() || s.b.club.Head().Sum != s.base.Sum {
				t.Fatalf("rejected %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
			}
			states := s.previews()
			for name, st := range states {
				if st.Gaps != (Gaps{InvalidFile: true}) || st.Head.Sum != s.base.Sum {
					t.Errorf("%s: %+v", name, st)
				}
			}

			// The right file may still arrive.
			s.mem.Put(bad.Path(), bad.Raw)
			s.mem.Put(layout.SigPath(bad.Path()), bad.Sig)
			if res := s.b.refresh(); len(res.Rejected) != 0 || s.b.club.Head().Sum != bad.Sum {
				t.Errorf("with the right files: rejected %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
			}
			// A version this device has stays, whatever is under its name.
			s.mem.Put(bad.Path(), list)
			s.mem.Put(layout.SigPath(bad.Path()), sig)
			if s.b.refresh(); s.b.club.Head().Sum != bad.Sum {
				t.Errorf("head %d after the file was replaced", s.b.club.Head().ACL.Version)
			}
			st, err := s.b.club.PreviewRecovery(ctx, s.kit)
			if err != nil || st.Gaps != (Gaps{}) {
				t.Fatalf("preview %+v, %v", st, err)
			}
			if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); err != nil {
				t.Errorf("recover: %v", err)
			}
		})
	}
}

// White space around a signature is allowed (wire.Verify), and the limit leaves room for it.
func TestSignatureWithWhiteSpace(t *testing.T) {
	s := newForkSetup(t)
	v := s.signed(s.a, s.base, 100, nil)
	s.mem.Put(v.Path(), v.Raw)
	s.mem.Put(layout.SigPath(v.Path()), slices.Concat([]byte("  "), v.Sig, bytes.Repeat([]byte(" "), 1000)))
	if s.b.refresh(); s.b.club.Head().Sum != v.Sum {
		t.Errorf("head %d", s.b.club.Head().ACL.Version)
	}
}

// A change that would make the list too large for the others is refused, and nothing is
// written to the folder.
func TestChangeTooLargeForOthers(t *testing.T) {
	s := newForkSetup(t)
	large := s.signed(s.a, s.base, 100, func(a *acl.ACL) {
		raw, err := a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		a.Device(s.b.dev.ID).Person += strings.Repeat("x", acl.MaxFile-len(raw)-10)
	})
	s.publish(large)
	s.a.refresh()
	if s.a.club.Head().Sum != large.Sum {
		t.Fatalf("setup: head %d", s.a.club.Head().ACL.Version)
	}
	before := s.folderFiles()
	if _, err := s.a.club.ChangeRole(ctx, s.b.dev.ID, acl.RoleTreasurer); !errors.Is(err, acl.ErrTooLarge) {
		t.Errorf("change: %v", err)
	}
	after := s.folderFiles()
	if len(after) != len(before) {
		t.Errorf("%d files before, %d after", len(before), len(after))
	}
}
