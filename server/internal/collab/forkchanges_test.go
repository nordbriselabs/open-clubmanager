package collab

import (
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// aclClub signs access lists that pass the real validation: what the tests
// report is what a manipulated admin device can really do.
type aclClub struct {
	t       *testing.T
	root    *identity.KeyPair
	genesis *acl.Genesis
	// petra and max are admin devices, erika is a coach, all in version 1.
	petra, max, erika *identity.Device
	v1                *acl.Version
	clock             uint64
	all               []*acl.Version
}

func newIdentity(t *testing.T) *identity.Device {
	t.Helper()
	k, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	return identity.NewDevice(k)
}

func aclEntry(d *identity.Device, person, name, role string, added uint64) acl.Device {
	return acl.Device{
		DeviceID: d.ID, SignPub: d.SignPubB64(), AgeRecipient: d.AgeRecipient(), Person: person, DeviceName: name,
		Role: role, Status: acl.StatusActive, AddedIn: added,
	}
}

func newACLClub(t *testing.T) *aclClub {
	t.Helper()
	c := &aclClub{t: t, petra: newIdentity(t), max: newIdentity(t), erika: newIdentity(t)}
	var err error
	if c.root, err = identity.Generate(); err != nil {
		t.Fatal(err)
	}
	raw, sig, err := acl.NewGenesis("0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21", "TSV", time.Unix(1_800_000_000, 0), c.root.Sign, c.root.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	if c.genesis, err = acl.ParseGenesis(raw, sig); err != nil {
		t.Fatal(err)
	}
	c.v1 = c.first(func(*acl.ACL) {})
	return c
}

// first signs a version 1 with the root key.
func (c *aclClub) first(edit func(*acl.ACL)) *acl.Version {
	c.t.Helper()
	c.clock++
	a := &acl.ACL{
		Type: "ocm.acl", ClubID: c.genesis.ClubID, Version: 1, Author: acl.AuthorRoot,
		CreatedHLC: hlc.Timestamp{MS: c.clock}.String(), Roles: acl.DefaultRoles(),
		Devices: []acl.Device{
			aclEntry(c.petra, "Petra", "Laptop", acl.RoleBoard, 1),
			aclEntry(c.max, "Max", "PC", acl.RoleBoard, 1),
			aclEntry(c.erika, "Erika", "", acl.RoleCoach, 1),
		},
		Epochs: map[db.Scope]uint64{}, ClockEpochs: map[db.Scope]uint64{}, KeyChecks: map[db.Scope][]string{}, MinSchema: 1,
	}
	for _, s := range db.Scopes {
		a.Epochs[s], a.ClockEpochs[s], a.KeyChecks[s] = 1, 1, []string{wire.Hash([]byte(s))}
	}
	edit(a)
	return c.sign(nil, a, nil)
}

// next signs the version after prev as author, or with the root key for nil.
func (c *aclClub) next(prev *acl.Version, author *identity.Device, edit func(*acl.ACL)) *acl.Version {
	c.t.Helper()
	c.clock++
	id := acl.AuthorRoot
	if author != nil {
		id = author.ID
	}
	a := prev.Next(id, hlc.Timestamp{MS: c.clock})
	if edit != nil {
		edit(a)
	}
	return c.sign(prev, a, author)
}

func (c *aclClub) sign(prev *acl.Version, a *acl.ACL, author *identity.Device) *acl.Version {
	c.t.Helper()
	key := c.root.Sign
	if author != nil {
		key = author.Sign
	}
	raw, sig, err := acl.Sign(a, key)
	if err != nil {
		c.t.Fatal(err)
	}
	v, err := acl.Verify(c.genesis, prev, raw, sig)
	if err != nil {
		c.t.Fatalf("version %d: %v", a.Version, err)
	}
	c.all = append(c.all, v)
	return v
}

// info is the fork a new device sees in a folder with every version signed
// so far.
func (c *aclClub) info() *ForkInfo {
	c.t.Helper()
	var cands []acl.Candidate
	for _, v := range c.all {
		cands = append(cands, acl.Candidate{Path: v.Path(), Raw: v.Raw, Sig: v.Sig})
	}
	res, err := acl.Resolve(c.genesis, cands, nil)
	if err != nil || len(res.Rejected) != 0 {
		c.t.Fatalf("resolve: %v, rejected %v", err, res.Rejected)
	}
	f := NewForkInfo(res.Fork, "")
	if f == nil {
		c.t.Fatal("no fork")
	}
	return f
}

func (f *ForkInfo) branch(t *testing.T, v *acl.Version) BranchInfo {
	t.Helper()
	for _, b := range f.Branches {
		if b.ID == v.Hash() {
			return b
		}
	}
	t.Fatalf("branch %s is not listed", v.Hash())
	return BranchInfo{}
}

func (b BranchInfo) device(t *testing.T, d *identity.Device) BranchDevice {
	t.Helper()
	for _, x := range b.Devices {
		if x.DeviceID == d.ID {
			return x
		}
	}
	t.Fatalf("device %s is not listed", d.ID)
	return BranchDevice{}
}

func roleIDs(list []RoleChange) []string {
	out := []string{}
	for _, r := range list {
		out = append(out, r.ID)
	}
	return out
}

// A branch that changes nothing reports nothing.
func TestBranchWithoutChanges(t *testing.T) {
	c := newACLClub(t)
	plain := c.next(c.v1, c.petra, nil)
	c.next(c.v1, c.max, nil)
	f := c.info()
	if !f.CommonState {
		t.Error("no common state")
	}
	b := f.branch(t, plain)
	if b.RoleChanges == nil || len(b.RoleChanges) != 0 || b.NonDefaultRoles == nil || len(b.NonDefaultRoles) != 0 || b.AuthorsTruncated {
		t.Errorf("branch %+v", b)
	}
	if want := []BranchAuthor{{DeviceID: c.petra.ID, Person: "Petra", DeviceName: "Laptop"}}; !slices.Equal(b.Authors, want) {
		t.Errorf("authors %+v", b.Authors)
	}
	for _, d := range b.Devices {
		if d.New || d.AddedBy != "" || d.Renamed != nil || d.KeysDiffer || d.Person == "" {
			t.Errorf("device %+v", d)
		}
	}
}

// The names are those from before the fork, whatever the branch calls its
// author or another device.
func TestBranchRenamesDevices(t *testing.T) {
	c := newACLClub(t)
	renamed := c.next(c.v1, c.max, func(a *acl.ACL) {
		d := a.Device(c.max.ID)
		d.Person, d.DeviceName = "Petra", "Laptop"
		d = a.Device(c.petra.ID)
		d.Person, d.DeviceName = "Max", ""
	})
	other := c.next(c.v1, c.petra, nil)
	f := c.info()
	b := f.branch(t, renamed)
	if b.AuthorID != c.max.ID || b.Author != "Max" || !slices.Equal(b.Authors, []BranchAuthor{{DeviceID: c.max.ID, Person: "Max", DeviceName: "PC"}}) {
		t.Errorf("author %s, authors %+v", b.Author, b.Authors)
	}
	if d := b.device(t, c.max); d.Person != "Max" || d.DeviceName != "PC" || d.New || d.Renamed == nil || *d.Renamed != (DeviceNames{"Petra", "Laptop"}) {
		t.Errorf("author's device %+v, renamed %+v", d, d.Renamed)
	}
	if d := b.device(t, c.petra); d.Person != "Petra" || d.DeviceName != "Laptop" || d.Renamed == nil || *d.Renamed != (DeviceNames{"Max", ""}) {
		t.Errorf("other device %+v, renamed %+v", d, d.Renamed)
	}
	if d := b.device(t, c.erika); d.Renamed != nil {
		t.Errorf("untouched device %+v", d)
	}
	for _, d := range f.branch(t, other).Devices {
		if d.Renamed != nil {
			t.Errorf("device of the other branch %+v", d)
		}
	}
}

// Every author of a branch is named once, also one the branch itself added.
// New devices name the one that added them.
func TestBranchAuthorsAndNewDevices(t *testing.T) {
	c := newACLClub(t)
	newcomer := newIdentity(t)
	v2 := c.next(c.v1, c.max, nil)
	v3 := c.next(v2, c.petra, func(a *acl.ACL) {
		a.Devices = append(a.Devices, aclEntry(newcomer, "Erika", "Tablet", acl.RoleBoard, 3))
	})
	v4 := c.next(v3, c.max, nil)
	tip := c.next(v4, newcomer, nil)
	c.next(c.v1, c.petra, nil)
	b := c.info().branch(t, tip)
	want := []BranchAuthor{
		{DeviceID: c.max.ID, Person: "Max", DeviceName: "PC"},
		{DeviceID: c.petra.ID, Person: "Petra", DeviceName: "Laptop"},
		{DeviceID: newcomer.ID, Person: "Erika", DeviceName: "Tablet", New: true},
	}
	if !slices.Equal(b.Authors, want) || b.AuthorsTruncated {
		t.Errorf("authors %+v", b.Authors)
	}
	if d := b.device(t, newcomer); !d.New || d.AddedBy != c.petra.ID || d.Renamed != nil || d.KeysDiffer || d.Person != "Erika" {
		t.Errorf("new device %+v", d)
	}
	if d := b.device(t, c.erika); d.New || d.AddedBy != "" {
		t.Errorf("old device %+v", d)
	}
}

func TestBranchAuthorsAreCapped(t *testing.T) {
	c := newACLClub(t)
	authors := []*identity.Device{c.petra}
	tip := c.next(c.v1, c.petra, func(a *acl.ACL) {
		for range maxAuthors {
			d := newIdentity(t)
			authors = append(authors, d)
			a.Devices = append(a.Devices, aclEntry(d, "Erika", "", acl.RoleBoard, 2))
		}
	})
	c.next(c.v1, c.max, nil)
	for i, d := range authors[1:] {
		tip = c.next(tip, d, nil)
		b := c.info().branch(t, tip)
		if want := min(i+2, maxAuthors); len(b.Authors) != want || b.AuthorsTruncated != (i+2 > maxAuthors) || b.Authors[0].DeviceID != c.petra.ID {
			t.Fatalf("%d authors: %d listed, truncated %v", i+2, len(b.Authors), b.AuthorsTruncated)
		}
	}
}

// Changed, new and missing roles are named with the permissions before and
// after. A role that grants nothing is not a missing one.
func TestBranchChangesRoles(t *testing.T) {
	c := newACLClub(t)
	tip := c.next(c.v1, c.max, func(a *acl.ACL) {
		a.Roles[acl.RoleCoach][db.ScopeAdmin] = acl.ReadWrite
		a.Roles[acl.RoleCoach][db.ScopeMembersBank] = acl.Read
		a.Roles["helper"] = acl.Role{db.ScopeMembersCore: acl.ReadWrite}
		a.Roles["nothing"] = nil
		delete(a.Roles, acl.RoleTreasurer)
	})
	other := c.next(c.v1, c.petra, nil)
	f := c.info()
	b := f.branch(t, tip)
	defaults := acl.DefaultRoles()
	coach := acl.Role{db.ScopeMembersCore: acl.Read, db.ScopeInventory: acl.Read, db.ScopeAdmin: acl.ReadWrite, db.ScopeMembersBank: acl.Read}
	coachBefore, treasurer := defaults[acl.RoleCoach], defaults[acl.RoleTreasurer]
	want := []RoleChange{
		{ID: acl.RoleCoach, Before: &coachBefore, After: &coach},
		{ID: "helper", After: &acl.Role{db.ScopeMembersCore: acl.ReadWrite}},
		{ID: "nothing", After: new(acl.Role)},
		{ID: acl.RoleTreasurer, Before: &treasurer},
	}
	if !reflect.DeepEqual(b.RoleChanges, want) || !reflect.DeepEqual(b.NonDefaultRoles, want) {
		t.Errorf("changes %+v, against the defaults %+v", b.RoleChanges, b.NonDefaultRoles)
	}
	if b := f.branch(t, other); len(b.RoleChanges) != 0 || len(b.NonDefaultRoles) != 0 {
		t.Errorf("other branch %+v", b)
	}
}

// A role changed before the fork is no difference to the common state, but
// still one to the default roles.
func TestRoleChangedBeforeTheFork(t *testing.T) {
	c := newACLClub(t)
	common := c.next(c.v1, c.max, func(a *acl.ACL) { a.Roles[acl.RoleCoach][db.ScopeFinance] = acl.ReadWrite })
	kept := c.next(common, c.max, nil)
	undone := c.next(common, c.petra, func(a *acl.ACL) { a.Roles = acl.DefaultRoles() })
	f := c.info()
	if b := f.branch(t, kept); len(b.RoleChanges) != 0 || !slices.Equal(roleIDs(b.NonDefaultRoles), []string{acl.RoleCoach}) {
		t.Errorf("kept: %+v", b)
	}
	if b := f.branch(t, undone); !slices.Equal(roleIDs(b.RoleChanges), []string{acl.RoleCoach}) || len(b.NonDefaultRoles) != 0 {
		t.Errorf("undone: %+v", b)
	}
}

// The same new device has another key to encrypt for in another branch. That
// is reported also if the other branch is not listed.
func TestKeysDifferBetweenBranches(t *testing.T) {
	for _, hidden := range []bool{false, true} {
		c := newACLClub(t)
		newcomer, plain := newIdentity(t), newIdentity(t)
		add := func(recipient string) func(*acl.ACL) {
			return func(a *acl.ACL) {
				d := aclEntry(newcomer, "Erika", "PC", acl.RoleCoach, 2)
				d.AgeRecipient = recipient
				a.Devices = append(a.Devices, d, aclEntry(plain, "Jan", "", acl.RoleCoach, 2))
			}
		}
		honest := c.next(c.v1, c.petra, add(newcomer.AgeRecipient()))
		swapped := []*acl.Version{c.next(c.v1, c.max, add(c.max.AgeRecipient()))}
		if hidden {
			// The branches are listed by hash, so all but one of Max's have the
			// honest key: the one that differs is left out sooner or later. With
			// one of the smallest hashes it would stay listed, so that one is
			// replaced until about half of the others sort before it.
			for swapped[0].Sum[0] < 0x80 {
				c.all = c.all[:len(c.all)-1]
				swapped[0] = c.next(c.v1, c.max, add(c.max.AgeRecipient()))
			}
			for i := 0; ; i++ {
				if i == 200 {
					t.Fatal("setup: the branch with the other key is always listed")
				}
				c.next(c.v1, c.max, add(newcomer.AgeRecipient()))
				if f := c.info(); f.Truncated && !slices.ContainsFunc(f.Branches, func(b BranchInfo) bool { return b.ID == swapped[0].Hash() }) {
					break
				}
			}
		}
		f := c.info()
		if f.Truncated != hidden {
			t.Fatalf("truncated %v", f.Truncated)
		}
		b := f.branch(t, honest)
		if !b.device(t, newcomer).KeysDiffer || b.device(t, plain).KeysDiffer || b.device(t, c.petra).KeysDiffer {
			t.Errorf("hidden %v: %+v", hidden, b.Devices)
		}
		if !hidden && !f.branch(t, swapped[0]).device(t, newcomer).KeysDiffer {
			t.Error("the other branch does not report it")
		}
	}
}

// If version 1 is contested there is nothing to compare with, and the answer
// says so instead of reporting no changes.
func TestForkWithoutCommonState(t *testing.T) {
	c := newACLClub(t)
	other := c.first(func(a *acl.ACL) {
		a.Device(c.petra.ID).Person = "Mallory"
		a.Roles[acl.RoleCoach][db.ScopeFinance] = acl.Read
	})
	f := c.info()
	b := f.branch(t, other)
	if f.CommonState || f.Version != 1 || b.RoleChanges != nil || !slices.Equal(roleIDs(b.NonDefaultRoles), []string{acl.RoleCoach}) {
		t.Errorf("fork %+v", f)
	}
	if !slices.Equal(b.Authors, []BranchAuthor{{DeviceID: acl.AuthorRoot}}) || b.Author != "" {
		t.Errorf("authors %+v", b.Authors)
	}
	if d := b.device(t, c.petra); !d.New || d.AddedBy != acl.AuthorRoot || d.Person != "Mallory" || d.Renamed != nil {
		t.Errorf("device %+v", d)
	}
}

// publishAfter writes a version that a's device signed after base to the
// folder.
func publishAfter(t *testing.T, a *node, base *acl.Version, edit func(*acl.ACL)) *acl.Version {
	t.Helper()
	ctx := context.Background()
	next := base.Next(a.svc.dev.ID, hlc.Timestamp{MS: 1<<41 + 7})
	edit(next)
	raw, sig, err := acl.Sign(next, a.svc.dev.Sign)
	if err != nil {
		t.Fatal(err)
	}
	v, err := acl.Verify(a.svc.club.Genesis(), base, raw, sig)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.svc.tr.Create(ctx, layout.SigPath(v.Path()), v.Sig); err != nil {
		t.Fatal(err)
	}
	if err := a.svc.tr.Create(ctx, v.Path(), v.Raw); err != nil {
		t.Fatal(err)
	}
	return v
}

// The preview names roles with other permissions than the default ones
// without a fork as well. During a fork the status and the previews of a
// member and of a new device report the same changes.
func TestPreviewAndStatusReportChanges(t *testing.T) {
	ctx := context.Background()
	shared := t.TempDir()
	a, b := newNode(t), newNode(t)
	created, err := a.svc.Create(ctx, shared, "TSV", "Petra", "Laptop", "pw-a")
	if err != nil {
		t.Fatal(err)
	}
	preview := func(n *node, folder string) *RecoveryPreview {
		t.Helper()
		p, err := n.svc.PreviewRecovery(ctx, folder, created.RecoveryKit)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := preview(b, shared); p.NonDefaultRoles == nil || len(p.NonDefaultRoles) != 0 {
		t.Errorf("default roles: %+v", p.NonDefaultRoles)
	}
	raise := func(l *acl.ACL) { l.Roles[acl.RoleCoach][db.ScopeAdmin] = acl.ReadWrite }
	common := publishAfter(t, a, a.svc.club.Chain()[0], raise)
	for name, p := range map[string]*RecoveryPreview{"member": preview(a, ""), "new device": preview(b, shared)} {
		if p.Fork != nil || !slices.Equal(roleIDs(p.NonDefaultRoles), []string{acl.RoleCoach}) ||
			(*p.NonDefaultRoles[0].Before)[db.ScopeAdmin] != "" || (*p.NonDefaultRoles[0].After)[db.ScopeAdmin] != acl.ReadWrite {
			t.Errorf("%s: %+v", name, p)
		}
	}

	a.sync(t)
	publishAfter(t, a, common, func(*acl.ACL) {})
	rival := publishAfter(t, a, common, func(l *acl.ACL) {
		l.Device(a.svc.dev.ID).Person = "Max"
		l.Roles[acl.RoleSecretary][db.ScopeFinance] = acl.Read
	})
	st := a.sync(t)
	member, fresh := preview(a, ""), preview(b, shared)
	if member.StateID != fresh.StateID || !slices.Equal(roleIDs(fresh.NonDefaultRoles), []string{acl.RoleCoach}) {
		t.Errorf("previews %+v and %+v", member, fresh)
	}
	for name, f := range map[string]*ForkInfo{"status": st.Fork, "member": member.Fork, "new device": fresh.Fork} {
		if f == nil || !f.CommonState || len(f.Branches) != 2 {
			t.Fatalf("%s: %+v", name, f)
		}
		x := f.branch(t, rival)
		if x.Author != "Petra" || len(x.Devices) != 1 || x.Devices[0].Person != "Petra" || x.Devices[0].Renamed == nil || x.Devices[0].Renamed.Person != "Max" ||
			!slices.Equal(roleIDs(x.RoleChanges), []string{acl.RoleSecretary}) || !slices.Equal(roleIDs(x.NonDefaultRoles), []string{acl.RoleCoach, acl.RoleSecretary}) {
			t.Errorf("%s: %+v", name, x)
		}
	}
}
