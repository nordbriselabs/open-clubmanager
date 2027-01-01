package engine

import (
	"context"
	"fmt"
	"maps"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
)

// An approval names a start from which the new device reaches every floor (§8.4,
// "Reachable start"): from the pinned snapshot it reads each stream segment by
// segment, so a single missing file holds it for ever, and its scope stays
// incomplete.

// noStart says why no snapshot in the folder can be pinned, so that this device has
// to write one first.
type noStart struct {
	why error
	// after is the HLC the new snapshot has to lie behind, or "": that of the
	// newest valid one, which would be the one to pin again otherwise.
	after string
	// floors are the floors the new device needs at least.
	floors map[string]segment.Frontier
}

// raise lifts every position in pos to the one in to if that is higher.
func raise(pos, to map[string]segment.Frontier) {
	for d, fr := range to {
		if o, ok := pos[d]; !ok || fr.Seq > o.Seq {
			pos[d] = fr
		}
	}
}

// firstMissing returns the path of the first segment file of scope s that is not in
// the folder although a device needs it to get from the positions from to the floors
// to, or "". It lists the folder and reads no file. A stream without a step to take
// needs none: what lies behind its floor, such as void segments at its end, or beyond
// the cutoff of a removed device, does not matter. But a removed device's stream is
// taken only with every file up to its cutoff (§13.2 rule 6), also if the floor lies
// before that.
func (e *Engine) firstMissing(ctx context.Context, head *acl.Version, s db.Scope, from, to map[string]segment.Frontier) (string, error) {
	var files streamFiles
	for _, d := range slices.Sorted(maps.Keys(to)) {
		first, last := from[d].Seq+1, to[d].Seq
		if first > last {
			continue
		}
		if dev := head.Device(d); dev != nil && !dev.Active() {
			last = max(last, dev.Cutoff[s].Seq)
		}
		if files == nil {
			var err error
			if files, err = e.listSegments(ctx); err != nil {
				return "", err
			}
		}
		for q := first; q <= last; q++ {
			if _, ok := files[d][s][q]; !ok {
				return layout.SegmentPath(d, s, q), nil
			}
		}
	}
	return "", nil
}

// gapAt is the ErrSnapshotGap for the missing file at path.
func gapAt(path string) error { return fmt.Errorf("%w: %s", ErrSnapshotGap, path) }
