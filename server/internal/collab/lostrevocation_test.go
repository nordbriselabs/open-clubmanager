package collab

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

func revokeIn(id, hlc string) func(*acl.ACL) {
	return func(l *acl.ACL) {
		d := l.Device(id)
		d.Person = "forged"
		d.Status, d.RevokedIn, d.Cutoff = acl.StatusRevoked, l.Version, map[db.Scope]acl.Cutoff{}
		for _, s := range db.Scopes {
			if l.Roles[d.Role][s].CanWrite() {
				d.Cutoff[s] = acl.Cutoff{}
			}
		}
		if hlc != "" {
			l.CreatedHLC = hlc
		}
	}
}

// A revocation released after the kit decided for another branch is refused
// once and then reported on the member and on a new device, for the access
// list and for each branch of a later fork, with the names from before the
// branches parted. The status does not report it.
func TestPreviewReportsLostRevocation(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	created, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	max := newIdentity(t)
	common := publishAfter(t, a, a.svc.club.Chain()[0], func(l *acl.ACL) {
		l.Devices = append(l.Devices, aclEntry(max, "Max", "PC", acl.RoleCoach, 2))
	})
	publishAfter(t, a, common, func(l *acl.ACL) { l.Device(max.ID).Person = "renamed since" })
	a.sync(t)
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", nil); err != nil {
		t.Fatal(err)
	}
	head := a.svc.club.Head()
	previews := func() map[string]*RecoveryPreview {
		t.Helper()
		out := map[string]*RecoveryPreview{}
		for name, n := range map[string]*node{"member": a, "new device": b} {
			folder := map[bool]string{true: shared}[n == b]
			p, err := n.svc.PreviewRecovery(ctx, folder, created.RecoveryKit)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if _, err := json.Marshal(p); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			out[name] = p
		}
		return out
	}
	before := previews()
	if l := before["member"].LostRevocations; l == nil || len(l) != 0 {
		t.Errorf("before: %+v", l)
	}

	// The clock of this version is in a year no JSON date can hold.
	publishAfter(t, a, common, revokeIn(max.ID, "ffffffffffff-ffff"))
	if err := a.svc.Recover(ctx, "", created.RecoveryKit, "", "", "", false, "", &before["member"].StateID); !errors.Is(err, club.ErrStateChanged) {
		t.Errorf("recover: %v", err)
	}
	check := func(name string, list []LostRevocation, dated bool) {
		t.Helper()
		if len(list) != 1 || list[0].DeviceID != max.ID || list[0].Person != "Max" || list[0].DeviceName != "PC" || len(list[0].By) != 1 || list[0].Truncated {
			t.Fatalf("%s: %+v", name, list)
		}
		by := list[0].By[0]
		if by.DeviceID != a.svc.dev.ID || by.Person != "Petra" || by.DeviceName != "Laptop" || by.New || (by.At != nil) != dated {
			t.Errorf("%s: signed by %+v", name, by)
		}
	}
	for name, p := range previews() {
		check(name, p.LostRevocations, false)
		if p.Gaps != (club.Gaps{}) {
			t.Errorf("%s: gaps %+v", name, p.Gaps)
		}
	}

	keeps := publishAfter(t, a, head, func(*acl.ACL) {})
	removes := publishAfter(t, a, head, revokeIn(max.ID, ""))
	for name, p := range previews() {
		if p.Fork == nil {
			t.Fatalf("%s: no fork", name)
		}
		check(name, p.Fork.branch(t, keeps).LostRevocations, false)
		if l := p.Fork.branch(t, removes).LostRevocations; l == nil || len(l) != 0 {
			t.Errorf("%s: branch without the device: %+v", name, l)
		}
	}
	for _, branch := range a.sync(t).Fork.Branches {
		if branch.LostRevocations != nil {
			t.Errorf("status: %+v", branch.LostRevocations)
		}
	}
}

// The authors are capped, and one of the access list is not crowded out by
// devices only the lost branch knows.
func TestLostRevocationAuthorsAreCapped(t *testing.T) {
	c := newACLClub(t)
	lost := c.next(c.v1, c.petra, nil)
	c.next(lost, c.petra, revokeIn(c.erika.ID, ""))
	for range maxAuthors + 5 {
		d := newIdentity(t)
		lost = c.next(lost, c.petra, func(l *acl.ACL) {
			l.Devices = append(l.Devices, aclEntry(d, "Petra", "Laptop", acl.RoleBoard, l.Version))
		})
		c.next(lost, d, revokeIn(c.erika.ID, ""))
	}
	won := c.next(c.v1, c.max, nil)
	for range 2 {
		won = c.next(won, nil, nil)
	}
	var cands []acl.Candidate
	for _, v := range c.all {
		cands = append(cands, acl.Candidate{Path: v.Path(), Raw: v.Raw, Sig: v.Sig})
	}
	res, err := acl.Resolve(c.genesis, cands, nil)
	if err != nil || res.Fork != nil || res.Chain[len(res.Chain)-1].Sum != won.Sum {
		t.Fatalf("setup: %v", err)
	}
	got := lostRevocations(res.Lost().Revocations(res.Chain))
	if len(got) != 1 || len(got[0].By) != maxAuthors || !got[0].Truncated {
		t.Fatalf("%+v", got)
	}
	if by := got[0].By[0]; by.DeviceID != c.petra.ID || by.Person != "Petra" || by.New || by.At == nil {
		t.Errorf("first author %+v", by)
	}
	// Names only the lost branch gives are not passed on.
	if slices.ContainsFunc(got[0].By[1:], func(r Revoker) bool { return !r.New || r.Person != "" || r.DeviceName != "" }) {
		t.Errorf("unknown authors %+v", got[0].By[1:])
	}
}
