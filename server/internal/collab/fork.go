package collab

import (
	"maps"
	"slices"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

// maxBranches bounds the branches in the status: an admin device could sign
// any number of them. More are shown only so that each author has one.
const maxBranches = 20

// maxAuthors bounds the authors listed per branch: an admin device could add
// any number of devices that each sign a version.
const maxAuthors = 20

// shownTips returns the tips to show, in their order: the own branch, one of
// each author of a competing version, so that nobody can crowd out another
// admin's branch, and others up to maxBranches.
func shownTips(tips []*acl.Tip) []*acl.Tip {
	show, seen, n := make([]bool, len(tips)), map[string]bool{}, 0
	for i, t := range tips {
		if a := t.Branch[0].Author; i == 0 || !seen[a] {
			show[i], seen[a] = true, true
			n++
		}
	}
	var out []*acl.Tip
	for i, t := range tips {
		if !show[i] && n < maxBranches {
			show[i] = true
			n++
		}
		if show[i] {
			out = append(out, t)
		}
	}
	return out
}

// ForkInfo is an undecided fork of the access list as the UI shows it
// (docs/sync-protocol.md §8.3). Someone with the recovery kit chooses one of
// the branches; Recover then continues it.
type ForkInfo struct {
	// Version is the number of the competing versions.
	Version uint64
	// CommonState is set if there is a version before the competing ones that
	// the branches can be compared with. Without it nothing is known about
	// what a branch changed.
	CommonState bool
	// RootConflict is set when the recovery kit was used for several branches.
	RootConflict bool
	Branches     []BranchInfo
	// Truncated is set when there are more branches than listed.
	Truncated bool
}

// BranchInfo is one branch of a fork. What it reports about changes are hints
// for the person who chooses: they block nothing.
type BranchInfo struct {
	// ID names the branch for Recover: the hash of its newest version.
	ID string
	// Version is the number of its newest version.
	Version uint64
	// Own is set for the branch this device follows.
	Own bool
	// AuthorID is the device that signed the competing version, or
	// acl.AuthorRoot; Author is the person of that device, see BranchDevice.
	AuthorID, Author string
	// Authors are the devices that signed the versions of the branch, in the
	// order they first did, at most maxAuthors; AuthorsTruncated is set if
	// there are more.
	Authors          []BranchAuthor
	AuthorsTruncated bool
	// CreatedAt is the time the author's clock gave the competing version. It
	// is not verified.
	CreatedAt time.Time
	// Devices is the device list of the newest version.
	Devices []BranchDevice
	// RoleChanges are the roles of the newest version that differ from the
	// common state; nil without one.
	RoleChanges []RoleChange
	// NonDefaultRoles are those that differ from acl.DefaultRoles. The common
	// state may have been manipulated before the fork already.
	NonDefaultRoles []RoleChange
	// LostRevocations are set by PreviewRecovery only, else nil.
	LostRevocations []LostRevocation
}

// BranchAuthor is a device that signed versions of a branch, or
// acl.AuthorRoot without names. The names are those of BranchDevice.
type BranchAuthor struct {
	DeviceID, Person, DeviceName string
	New                          bool
}

// DeviceNames are the names an access list gives a device.
type DeviceNames struct{ Person, DeviceName string }

// BranchDevice is a device in the newest version of a branch. A branch can
// rename any device, so the names are those of the common state if the device
// is part of it.
type BranchDevice struct {
	DeviceInfo
	// Renamed are the names the branch gives the device, if they differ.
	Renamed *DeviceNames
	// New is set if the device is not part of the common state. AddedBy is
	// then the device that added it, or acl.AuthorRoot.
	New     bool
	AddedBy string
	// KeysDiffer is set if the device has other keys in another branch, also
	// in one that is not listed.
	KeysDiffer bool
}

// RoleChange is a role with other permissions than in the list it is compared
// with. Before is nil if the role is missing there, After if it is missing now.
type RoleChange struct {
	ID            string
	Before, After *acl.Role
}

// NewForkInfo describes f for the device me; nil for no fork.
func NewForkInfo(f *acl.Fork, me string) *ForkInfo {
	if f == nil {
		return nil
	}
	tips := shownTips(f.Tips)
	out := &ForkInfo{Version: f.Version, CommonState: f.Base != nil, RootConflict: f.RootConflict, Truncated: len(tips) < len(f.Tips)}
	differ := differingKeys(f.Tips)
	for _, t := range tips {
		first := t.Branch[0]
		b := BranchInfo{
			ID: t.Hash(), Version: t.ACL.Version, Own: t.Accepted, AuthorID: first.Author,
			Devices: branchDevices(t, f.Base, me, differ), NonDefaultRoles: nonDefaultRoles(t.ACL),
		}
		b.Authors, b.AuthorsTruncated = branchAuthors(t, f.Base)
		b.Author = b.Authors[0].Person
		if f.Base != nil {
			b.RoleChanges = roleChanges(f.Base.Roles, t.Roles)
		}
		if ts, err := hlc.Parse(first.CreatedHLC); err == nil {
			b.CreatedAt = time.UnixMilli(int64(ts.MS)).UTC()
		}
		out.Branches = append(out.Branches, b)
	}
	return out
}

// named returns the entry of a device to take its names from: that of the
// common state base, or, for a device that is new since then, of the branch.
func named(t *acl.Tip, base *acl.Version, id string) (d *acl.Device, isNew bool) {
	if base != nil {
		if d := base.Device(id); d != nil {
			return d, false
		}
	}
	return t.Device(id), true
}

func branchDevices(t *acl.Tip, base *acl.Version, me string, differ map[string]bool) []BranchDevice {
	infos := deviceInfos(t.ACL, me)
	out := make([]BranchDevice, 0, len(infos))
	for _, info := range infos {
		d := BranchDevice{DeviceInfo: info, KeysDiffer: differ[info.DeviceID]}
		entry, isNew := named(t, base, info.DeviceID)
		if isNew {
			d.New = true
			// Valid versions add a device only with their own number.
			if i := slices.IndexFunc(t.Branch, func(v *acl.Version) bool { return v.ACL.Version == info.AddedIn }); i >= 0 {
				d.AddedBy = t.Branch[i].Author
			}
		} else if entry.Person != info.Person || entry.DeviceName != info.DeviceName {
			d.Renamed = &DeviceNames{info.Person, info.DeviceName}
			d.Person, d.DeviceName = entry.Person, entry.DeviceName
		}
		out = append(out, d)
	}
	slices.SortStableFunc(out, func(a, b BranchDevice) int { return compareDevices(a.DeviceInfo, b.DeviceInfo) })
	return out
}

// branchAuthors returns the authors of the versions of t's branch, the one of
// the competing version first, and whether there are more than maxAuthors.
func branchAuthors(t *acl.Tip, base *acl.Version) (out []BranchAuthor, truncated bool) {
	seen := map[string]bool{}
	for _, v := range t.Branch {
		if seen[v.Author] {
			continue
		}
		if len(out) == maxAuthors {
			return out, true
		}
		seen[v.Author] = true
		a := BranchAuthor{DeviceID: v.Author}
		if v.Author != acl.AuthorRoot {
			// An author was an admin device in the version before its own, and
			// devices are never removed.
			if d, isNew := named(t, base, v.Author); d != nil {
				a.Person, a.DeviceName, a.New = d.Person, d.DeviceName, isNew
			}
		}
		out = append(out, a)
	}
	return out, false
}

// differingKeys returns the devices that do not have the same keys in all
// branches that list them. The device id only depends on the signing key.
func differingKeys(tips []*acl.Tip) map[string]bool {
	type keys struct{ sign, age string }
	first, differ := map[string]keys{}, map[string]bool{}
	for _, t := range tips {
		for _, d := range t.Devices {
			k := keys{d.SignPub, d.AgeRecipient}
			if have, ok := first[d.DeviceID]; !ok {
				first[d.DeviceID] = k
			} else if have != k {
				differ[d.DeviceID] = true
			}
		}
	}
	return differ
}

func nonDefaultRoles(a *acl.ACL) []RoleChange { return roleChanges(acl.DefaultRoles(), a.Roles) }

// roleChanges returns the roles that differ between two access lists, by id.
// It is never nil.
func roleChanges(before, after map[string]acl.Role) []RoleChange {
	ids := slices.AppendSeq(slices.Collect(maps.Keys(before)), maps.Keys(after))
	slices.Sort(ids)
	out := []RoleChange{}
	for _, id := range slices.Compact(ids) {
		b, had := before[id]
		a, has := after[id]
		if had && has && maps.Equal(a, b) {
			continue
		}
		c := RoleChange{ID: id}
		if had {
			c.Before = &b
		}
		if has {
			c.After = &a
		}
		out = append(out, c)
	}
	return out
}
