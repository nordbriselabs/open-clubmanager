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
// chain. A missing file alone shows nothing. There are two reasons, for a snapshot
// that names a version at or after the fork (from is lostBranches.from):
//
//   - No version of the chain up to the one the snapshot names lets the device
//     write. That needs no lost version: this device may not know the one that did.
//   - The snapshot may stem from a known lost branch on which the device could write,
//     while on the chain a segment that names the same version does not count. That
//     version may be above the one the snapshot names: a device that left the branch
//     for a shorter one may have kept its data. One above the head has no counterpart
//     yet, and always counts as possible.
func (e *Engine) mayHoldVoid(ctx context.Context, chain []*acl.Version, from uint64, h *segment.SnapshotHeader, unread []string) ([]string, error) {
	if len(unread) == 0 {
		return nil, nil
	}
	versions, err := e.lostACLs(ctx, chain)
	if err != nil {
		return nil, err
	}
	forked := from != 0 && h.ACLVersion >= from
	var out []string
	if forked {
		for _, d := range unread {
			if !couldWrite(chain, d, h.Scope, h.ACLVersion) {
				out = append(out, d)
			}
		}
	}
	for _, lost := range versions {
		selected := versionAt(chain, lost.Version)
		// A snapshot from before the fork holds nothing of the lost branch.
		if (selected != nil && !forked) || !mayStemFrom(lost, chain[len(chain)-1].ACL, h) {
			continue
		}
		for _, d := range unread {
			void := lost.Perm(d, h.Scope).CanWrite()
			if selected != nil {
				void = countsOnlyIn(lost, selected.ACL, d, h.Scope, lost.IsAdmin(d))
			}
			if void && !slices.Contains(out, d) {
				out = append(out, d)
			}
		}
	}
	return out, nil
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
