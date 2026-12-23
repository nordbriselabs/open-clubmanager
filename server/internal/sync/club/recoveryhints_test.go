package club

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// These tests cover what the preview of the recovery kit warns about
// (§17.5): revocations that lost, and an access list that is recognizably
// incomplete.

// heldBack makes a's revocation of c lose: it stays out of the folder until
// the recovery kit signed the branch with c's own change.
func (s *forkSetup) heldBack() (revocation *acl.Version) {
	s.t.Helper()
	revocation = s.revoke(s.base, 10, s.c.dev.ID)
	s.publish(s.signed(s.c, s.base, 11, nil))
	s.b.refresh()
	s.b.recover(s.kit, "")
	return revocation
}

// previews returns what a member (b) and a new device see, and checks that
// looking wrote nothing.
func (s *forkSetup) previews() map[string]*RecoveryState {
	s.t.Helper()
	files, before := s.folderFiles(), s.b.changes()
	member, err := s.b.club.PreviewRecovery(ctx, s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	fresh, err := PreviewRecovery(ctx, s.mem, s.kit)
	if err != nil {
		s.t.Fatal(err)
	}
	if s.b.changes() != before || !maps.Equal(files, s.folderFiles()) {
		s.t.Error("the preview wrote something")
	}
	return map[string]*RecoveryState{"member": member, "new device": fresh}
}

// lostIDs returns the devices of the hints about a branch, or the head.
func lostIDs(st *RecoveryState, branch *acl.Tip) []string {
	out := []string{}
	for _, l := range st.LostRevocations(branch) {
		out = append(out, l.Device.DeviceID)
	}
	return out
}

// A revocation that was held back until the kit had signed another branch
// loses. The preview says so, on a member and on a new device, before and
// after a sync, until the device is removed after all.
func TestPreviewReportsLateRevocation(t *testing.T) {
	s := newForkSetup(t)
	late := s.heldBack()
	before := s.previews()
	for name, st := range before {
		if len(st.LostRevocations(nil)) != 0 || st.Gaps != (Gaps{}) {
			t.Errorf("%s: hints without a reason: %+v", name, st)
		}
	}
	s.publish(late)
	for range 2 {
		for name, st := range s.previews() {
			if st.Fork != nil || !st.Head.Device(s.c.dev.ID).Active() {
				t.Fatalf("%s: setup: the revocation did not lose", name)
			}
			if st.ID == before[name].ID {
				t.Errorf("%s: the same ID with the hint", name)
			}
			hints := st.LostRevocations(nil)
			if !slices.Equal(lostIDs(st, nil), []string{s.c.dev.ID}) || len(hints[0].By) != 1 {
				t.Fatalf("%s: %+v", name, hints)
			}
			if by := hints[0].By[0]; by.Sum != late.Sum || by.New || by.Device.DeviceID != s.a.dev.ID {
				t.Errorf("%s: signed by %+v", name, by)
			}
			if st.Gaps != (Gaps{}) {
				t.Errorf("%s: gaps %+v", name, st.Gaps)
			}
		}
		s.b.refresh()
	}
	s.publish(s.revoke(s.b.club.Head(), 1<<42, s.c.dev.ID))
	for name, st := range s.previews() {
		if len(st.LostRevocations(nil)) != 0 {
			t.Errorf("%s: a removed device is still reported", name)
		}
	}
}

// During a fork the hint belongs to the branches in which the device is
// active.
func TestLateRevocationPerBranch(t *testing.T) {
	s := newForkSetup(t)
	s.publish(s.heldBack())
	head := s.b.club.Head()
	keeps, removes := s.signed(s.a, head, 1<<42, nil), s.revoke(head, 1<<42+1, s.c.dev.ID)
	s.publish(keeps, removes)
	for name, st := range s.previews() {
		if st.Fork == nil {
			t.Fatalf("%s: setup: no fork", name)
		}
		if got := lostIDs(st, st.Fork.Tip(keeps.Hash())); !slices.Equal(got, []string{s.c.dev.ID}) {
			t.Errorf("%s: branch that keeps the device: %v", name, got)
		}
		if got := lostIDs(st, st.Fork.Tip(removes.Hash())); len(got) != 0 {
			t.Errorf("%s: branch that removes the device: %v", name, got)
		}
	}
}

// A revocation in a branch nobody decided against has not lost: the fork
// shows it.
func TestOpenRevocationIsNoHint(t *testing.T) {
	s := newForkSetup(t)
	s.publish(s.revoke(s.base, 10, s.c.dev.ID), s.signed(s.c, s.base, 11, nil))
	for name, st := range s.previews() {
		if st.Fork == nil {
			t.Fatalf("%s: setup: no fork", name)
		}
		for _, tip := range append(st.Fork.Tips, nil) {
			if got := lostIDs(st, tip); len(got) != 0 {
				t.Errorf("%s: %v", name, got)
			}
		}
	}
}

// damage is a way to make the access list in the folder incomplete. n makes
// the file another one.
type damage struct {
	name  string
	want  Gaps
	cause func(s *forkSetup, n uint64)
}

var damages = []damage{
	{"missing signature", Gaps{MissingSignature: true}, func(s *forkSetup, n uint64) {
		v := s.revoke(s.base, n, s.c.dev.ID)
		s.mem.Put(v.Path(), v.Raw)
	}},
	{"missing list", Gaps{MissingList: true}, func(s *forkSetup, n uint64) {
		v := s.revoke(s.base, n, s.c.dev.ID)
		s.mem.Put(layout.SigPath(v.Path()), v.Sig)
	}},
	{"missing previous version", Gaps{MissingPrevious: true}, func(s *forkSetup, n uint64) {
		s.publish(s.signed(s.a, s.revoke(s.base, n, s.c.dev.ID), n+1, nil))
	}},
	{"wrong signature", Gaps{InvalidFile: true}, func(s *forkSetup, n uint64) {
		v := s.revoke(s.base, n, s.c.dev.ID)
		s.mem.Put(v.Path(), v.Raw)
		s.mem.Put(layout.SigPath(v.Path()), s.base.Sig)
	}},
	{"cut off", Gaps{InvalidFile: true}, func(s *forkSetup, n uint64) {
		v := s.revoke(s.base, n, s.c.dev.ID)
		s.mem.Put(v.Path(), v.Raw[:len(v.Raw)/2])
		s.mem.Put(layout.SigPath(v.Path()), v.Sig)
	}},
	{"no access list", Gaps{InvalidFile: true}, func(s *forkSetup, n uint64) {
		raw := fmt.Appendf(nil, "file %d", n)
		p := layout.ACLPath(4, sha256.Sum256(raw))
		s.mem.Put(p, raw)
		s.mem.Put(layout.SigPath(p), []byte("x"))
	}},
}

// Each kind of damage is reported on its own, and a state with it can be
// confirmed: whoever can only write to the folder does not prevent a
// recovery. Neither do any number of files.
func TestPreviewReportsGaps(t *testing.T) {
	for _, d := range damages {
		for _, files := range []uint64{1, 50} {
			t.Run(fmt.Sprintf("%s/%d", d.name, files), func(t *testing.T) {
				s := newForkSetup(t)
				for i := range files {
					d.cause(s, 100+2*i)
				}
				states := s.previews()
				for name, st := range states {
					if st.Gaps != d.want || len(st.LostRevocations(nil)) != 0 || st.Head.Sum != s.base.Sum || st.Fork != nil {
						t.Errorf("%s: %+v", name, st)
					}
				}
				n := newNode(t, "d", s.mem)
				if _, _, err := RecoverNew(ctx, n.conn, n.dev, s.mem, s.kit, "D", "PC", "", Confirmed(states["new device"].ID)); err != nil {
					t.Fatalf("new device: %v", err)
				}
				st, err := s.b.club.PreviewRecovery(ctx, s.kit)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); err != nil {
					t.Fatalf("member: %v", err)
				}
			})
		}
	}
}

// A broken copy of a version this device has hides nothing from it. A new
// device cannot know what is in it.
func TestNoGapForAKnownVersion(t *testing.T) {
	for _, file := range []string{"list", "signature", "damaged"} {
		s := newForkSetup(t)
		p := s.base.Path()
		switch file {
		case "list":
		case "signature":
			p = layout.SigPath(p)
		case "damaged":
			s.mem.Put(p, []byte("x"))
		}
		if file != "damaged" {
			if err := s.mem.Delete(ctx, p); err != nil {
				t.Fatal(err)
			}
		}
		states := s.previews()
		if g := states["member"].Gaps; g != (Gaps{}) {
			t.Errorf("%s: member %+v", file, g)
		}
		want := map[string]Gaps{"list": {MissingList: true}, "signature": {MissingSignature: true}, "damaged": {InvalidFile: true}}[file]
		if g := states["new device"].Gaps; g != want {
			t.Errorf("%s: new device %+v", file, g)
		}
	}
}

// A hint that arrives after the preview, also right before signing, refuses
// the confirmation, and nothing is signed. After another look the same
// recovery goes through.
func TestRecoverRefusesUnseenHint(t *testing.T) {
	arrivals := append([]damage{{name: "lost revocation", cause: nil}}, damages...)
	for _, d := range arrivals {
		for _, moment := range []int{0, 1, 2} {
			for _, fresh := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/%d/new=%v", d.name, moment, fresh), func(t *testing.T) {
					s := newForkSetup(t)
					arrive := func() { d.cause(s, 100) }
					if d.cause == nil {
						late := s.heldBack()
						arrive = func() { s.publish(late) }
					}
					n := newNode(t, "d", s.mem)
					use := func(tr transport.Transport, id string) error {
						if fresh {
							_, _, err := RecoverNew(ctx, n.conn, n.dev, tr, s.kit, "D", "PC", "", Confirmed(id))
							return err
						}
						s.b.club.tr = tr
						_, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(id))
						return err
					}
					look := func() *RecoveryState {
						return s.previews()[map[bool]string{false: "member", true: "new device"}[fresh]]
					}

					seen := look()
					var want map[string]string
					tr := &onACLList{Transport: s.mem, n: moment, fn: func() { arrive(); want = s.folderFiles() }}
					if moment == 0 {
						tr.fn()
					}
					if err := use(tr, seen.ID); !errors.Is(err, ErrStateChanged) || tr.n > 0 {
						t.Fatalf("recover: %v", err)
					}
					if !maps.Equal(s.folderFiles(), want) {
						t.Error("the refused recovery wrote to the folder")
					}
					if err := use(s.mem, look().ID); err != nil {
						t.Fatalf("after another look: %v", err)
					}
				})
			}
		}
	}
}

// More files of a kind the person saw, whatever devices they are about, and
// more revocations of a device they saw refuse nothing. So does a hint that
// is gone again.
func TestSeenHintsRefuseNothing(t *testing.T) {
	s := newForkSetup(t)
	s.publish(s.heldBack())
	for i, d := range damages {
		d.cause(s, uint64(100+10*i))
	}
	st := s.previews()["member"]
	if st.Gaps != (Gaps{true, true, true, true}) {
		t.Fatalf("setup: %+v", st.Gaps)
	}
	more := func() {
		for i, d := range damages {
			d.cause(s, uint64(1000+10*i))
		}
		other := s.revoke(s.base, 2000, s.b.dev.ID)
		s.mem.Put(other.Path(), other.Raw) // names another device, unsigned
		s.publish(s.revoke(s.base, 2001, s.c.dev.ID))
	}
	s.b.club.tr = &onACLList{Transport: s.mem, n: 2, fn: more}
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); err != nil {
		t.Fatalf("more of the same: %v", err)
	}

	s = newForkSetup(t)
	damages[0].cause(s, 100)
	st = s.previews()["member"]
	v := s.revoke(s.base, 100, s.c.dev.ID)
	if err := s.mem.Delete(ctx, v.Path()); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); err != nil {
		t.Fatalf("a hint that is gone: %v", err)
	}
}

// A valid lost revocation of a second device is a new hint: there are at
// most as many as devices with access.
func TestLostRevocationOfAnotherDeviceIsNew(t *testing.T) {
	s := newForkSetup(t)
	s.publish(s.heldBack())
	st := s.previews()["member"]
	s.publish(s.revoke(s.base, 30, s.b.dev.ID))
	if _, err := s.b.club.Recover(ctx, s.kit, "", "", "", Confirmed(st.ID)); !errors.Is(err, ErrStateChanged) {
		t.Fatal(err)
	}
	st = s.previews()["member"]
	if got := lostIDs(st, nil); len(got) != 2 {
		t.Errorf("devices %v", got)
	}
}

// A broken file that arrives between two versions the kit signs to outweigh
// other branches does not stop it halfway.
func TestHintDoesNotStopAStartedDecision(t *testing.T) {
	s := newForkSetup(t)
	chosen := s.signed(s.c, s.base, 9, nil)
	s.publish(chosen)
	for i := range uint64(2) {
		v := s.signed(s.c, s.base, 7+i, nil)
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
	arrived := false
	s.a.club.tr = &onACLCreate{Transport: s.mem, fn: func() {
		if !arrived {
			arrived = true
			damages[0].cause(s, 100)
		}
	}}
	if _, err := s.a.club.Recover(ctx, s.kit, "", "", chosen.Hash(), Confirmed(st.ID)); err != nil || !arrived {
		t.Fatalf("arrived %v: %v", arrived, err)
	}
	if s.a.club.Fork() != nil {
		t.Error("the fork is still open")
	}
}
