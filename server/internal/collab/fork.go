package collab

import (
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

// maxBranches bounds the branches in the status: an admin device could sign
// any number of them. More are shown only so that each author has one.
const maxBranches = 20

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
	// RootConflict is set when the recovery kit was used for several branches.
	RootConflict bool
	Branches     []BranchInfo
	// Truncated is set when there are more branches than listed.
	Truncated bool
}

// BranchInfo is one branch of a fork.
type BranchInfo struct {
	// ID names the branch for Recover: the hash of its newest version.
	ID string
	// Version is the number of its newest version.
	Version uint64
	// Own is set for the branch this device follows.
	Own bool
	// AuthorID is the device that signed the competing version, or
	// acl.AuthorRoot; Author is the person of that device.
	AuthorID, Author string
	// CreatedAt is the time the author's clock gave the competing version. It
	// is not verified.
	CreatedAt time.Time
	// Devices is the device list of the newest version.
	Devices []DeviceInfo
}

// NewForkInfo describes f for the device me; nil for no fork.
func NewForkInfo(f *acl.Fork, me string) *ForkInfo {
	if f == nil {
		return nil
	}
	tips := shownTips(f.Tips)
	out := &ForkInfo{Version: f.Version, RootConflict: f.RootConflict, Truncated: len(tips) < len(f.Tips)}
	for _, t := range tips {
		first := t.Branch[0]
		b := BranchInfo{ID: t.Hash(), Version: t.ACL.Version, Own: t.Accepted, AuthorID: first.Author, Devices: deviceInfos(t.ACL, me)}
		// The author was an admin device in the version before the fork, and
		// devices are never removed.
		if d := first.Device(first.Author); d != nil {
			b.Author = d.Person
		}
		if ts, err := hlc.Parse(first.CreatedHLC); err == nil {
			b.CreatedAt = time.UnixMilli(int64(ts.MS)).UTC()
		}
		out.Branches = append(out.Branches, b)
	}
	return out
}
