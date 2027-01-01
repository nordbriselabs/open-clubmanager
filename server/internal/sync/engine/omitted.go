package engine

import (
	"context"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// A snapshot derived on a branch of the ACL the root key decided against
// lacks the changes of a segment that was void there, also if the segment
// counts on the selected chain. Its header does not show that: the frontier may
// name a later segment that counts on both. Like one that covers a void
// segment, it is used only with a proof by replay (branchSnapshot).

// namedVersion is what decides about a segment that counts: the ACL version it
// names, and whether it holds a purge.
type namedVersion struct {
	acl   uint64
	purge bool
}

// mayOmit returns, by device, the seq of the lowest segment that the snapshot
// with header h covers and whose changes it may lack: it may stem from a known
// lost branch on which the segment did not count, or had another clock epoch,
// although it counts under chain. cv is what coveredVoids found in all files it
// covers; for a stream not read in full any version its device could write under
// is taken as named, from the first segment on. A segment that names a version
// number of which no lost version is known shows nothing.
func (e *Engine) mayOmit(ctx context.Context, chain []*acl.Version, h *segment.SnapshotHeader, cv voidCover) (map[string]uint64, error) {
	out := map[string]uint64{}
	versions, err := e.lostACLs(ctx, chain)
	if err != nil {
		return nil, err
	}
	for _, lost := range versions {
		selected := versionAt(chain, lost.Version)
		if selected == nil || lost.Version > h.ACLVersion || !mayStemFrom(lost, chain[len(chain)-1].ACL, h) {
			continue
		}
		for d := range h.Streams {
			named := cv.named[d]
			if slices.Contains(cv.unread, d) {
				named = map[namedVersion]uint64{{lost.Version, selected.IsAdmin(d)}: 1}
			}
			for n, seq := range named {
				if n.acl != lost.Version || !countsOnlyIn(selected.ACL, lost, d, h.Scope, n.purge) {
					continue
				}
				if low, ok := out[d]; !ok || seq < low {
					out[d] = seq
				}
			}
		}
	}
	return out, nil
}

// mayHoldVoid is the counterpart of mayOmit: it returns those of the devices
// unread, whose streams the snapshot with header h covers but which cannot be read
// in full, that may have written a segment there that is void or invalid under
// chain. A missing file alone shows nothing. There are two reasons:
//
//   - The snapshot names a version at or after the first fork (from is
//     lostBranches.from), and no version of the chain up to that one lets the device
//     write. That needs no lost version: this device may not know the one that did.
//   - The snapshot may stem from a known lost branch on which the device could write,
//     while on the chain a segment that names the same version does not count. It
//     names a version at or after the fork of that branch (forksOf), but not always
//     the lost one or a later one: a device that left the branch for a shorter one
//     may have kept its data. A lost version above the head has no counterpart yet,
//     and counts as possible for every such snapshot.
func (e *Engine) mayHoldVoid(ctx context.Context, chain []*acl.Version, from uint64, h *segment.SnapshotHeader, unread []string) ([]string, error) {
	if len(unread) == 0 {
		return nil, nil
	}
	versions, err := e.lostVersions(ctx, chain)
	if err != nil {
		return nil, err
	}
	var out []string
	if from != 0 && h.ACLVersion >= from {
		for _, d := range unread {
			if !couldWrite(chain, d, h.Scope, h.ACLVersion) {
				out = append(out, d)
			}
		}
	}
	forks := forksOf(chain, versions, from)
	for _, lost := range versions {
		// A snapshot from before the fork holds nothing of the lost branch.
		if h.ACLVersion < forks[lost.hash] || !mayStemFrom(lost.ACL, chain[len(chain)-1].ACL, h) {
			continue
		}
		selected := versionAt(chain, lost.Version)
		for _, d := range unread {
			void := lost.Perm(d, h.Scope).CanWrite()
			if selected != nil {
				void = countsOnlyIn(lost.ACL, selected.ACL, d, h.Scope, lost.IsAdmin(d))
			}
			if void && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out, nil
}

// mayHoldForged reports whether the snapshot with header h may hold values that a
// device made up in a snapshot of its own on a lost branch, where it was allowed to
// write one but is not under chain: another admin device may have started from that
// one. No segment shows such values, and no file has to be missing. It returns the
// number of the version with which the lowest such branch left the chain, or 0. A state
// that rests on a snapshot from before that version holds nothing of the kind
// (restsBefore). from is lostBranches.from.
//
// The right is compared with the version of the chain with the same number, or with
// its head while there is none. As for mayHoldVoid, h need not name the lost version
// itself or a later one, only one at or after the fork.
func (e *Engine) mayHoldForged(ctx context.Context, chain []*acl.Version, from uint64, h *segment.SnapshotHeader) (uint64, error) {
	if from == 0 || h.ACLVersion < from {
		return 0, nil
	}
	versions, err := e.lostVersions(ctx, chain)
	if err != nil {
		return 0, err
	}
	head := chain[len(chain)-1].ACL
	forks := forksOf(chain, versions, from)
	lowest := uint64(0)
	for _, lost := range versions {
		fork := forks[lost.hash]
		if h.ACLVersion < fork || (lowest != 0 && lowest <= fork) || !mayStemFrom(lost.ACL, head, h) {
			continue
		}
		selected := head
		if v := versionAt(chain, lost.Version); v != nil {
			selected = v.ACL
		}
		if slices.ContainsFunc(lost.Devices, func(d acl.Device) bool {
			return writesSnapshots(lost.ACL, d.DeviceID, h.Scope) && !writesSnapshots(selected, d.DeviceID, h.Scope)
		}) {
			lowest = fork
		}
	}
	return lowest, nil
}

// writesSnapshots reports whether a lets device d write snapshots of scope s (§15.1).
func writesSnapshots(a *acl.ACL, d string, s db.Scope) bool {
	return a.IsAdmin(d) && a.Perm(d, s).CanWrite()
}

// restsBefore reports whether a state that rests on a snapshot naming version rests, 0
// if that is not known, is from before version fork. Without a fork any state is.
func restsBefore(rests, fork uint64) bool {
	return fork == 0 || (rests != 0 && rests < fork)
}

// forksOf returns, by hash, the number of the version with which the branch of each of
// the versions lost left chain. They are in ascending order (lostVersions). Numbers
// alone do not show it, as several branches may use the same ones, so the hashes of
// prev are followed. If a version in between is not known, it is from, the lowest
// number of any fork.
func forksOf(chain []*acl.Version, lost []lostVersion, from uint64) map[string]uint64 {
	selected := make(map[string]bool, len(chain))
	for _, v := range chain {
		selected[v.Hash()] = true
	}
	out := make(map[string]uint64, len(lost))
	for _, v := range lost {
		out[v.hash] = from
		if v.Prev == nil {
			continue
		}
		if selected[*v.Prev] {
			out[v.hash] = v.Version
		} else if fork, ok := out[*v.Prev]; ok {
			out[v.hash] = fork
		}
	}
	return out
}

// couldWrite reports whether any version of chain up to number last lets device d
// write in scope s. Otherwise no segment of d there that names one of them counts.
func couldWrite(chain []*acl.Version, d string, s db.Scope, last uint64) bool {
	return slices.ContainsFunc(chain, func(v *acl.Version) bool {
		return v.ACL.Version <= last && v.Perm(d, s).CanWrite()
	})
}

// mayStemFrom reports whether the snapshot with header h, which opens with the
// key head commits to, may have been written on a branch that holds lost. Every
// later version of that branch keeps the epochs so far and their keys, so it
// may not if one of them is another than in head.
func mayStemFrom(lost, head *acl.ACL, h *segment.SnapshotHeader) bool {
	if lost.Epochs[h.Scope] > h.Epoch {
		return false
	}
	for epoch := uint64(1); epoch <= lost.Epochs[h.Scope]; epoch++ {
		if keyCheck(lost, h.Scope, epoch) != keyCheck(head, h.Scope, epoch) {
			return false
		}
	}
	return true
}

// countsOnlyIn reports whether a segment of device d in scope s that names the
// version selected of the chain and counts there would not count, or with
// another clock epoch, under lost, the version of a lost branch with the same
// number. mayHoldVoid asks the same with the two exchanged.
func countsOnlyIn(selected, lost *acl.ACL, d string, s db.Scope, purge bool) bool {
	if !selected.Perm(d, s).CanWrite() {
		return false // it does not count under selected either
	}
	epoch := selected.Epochs[s]
	return !lost.Perm(d, s).CanWrite() || lost.Epochs[s] != epoch || keyCheck(lost, s, epoch) != keyCheck(selected, s, epoch) ||
		lost.ClockEpochs[s] != selected.ClockEpochs[s] || (purge && !lost.IsAdmin(d))
}
