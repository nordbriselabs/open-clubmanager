package collab

import (
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
)

// LostRevocation is a device that is active in the access list shown although
// a version on a branch the recovery kit decided against revoked it
// (docs/sync-protocol.md §17.5). That may be intended; a person decides
// whether the device has to be revoked again.
type LostRevocation struct {
	// DeviceID is the device. The names are those of the last version before
	// the branches parted (acl.LostRevocation), never of the lost one.
	DeviceID, Person, DeviceName string
	// By are the devices that signed such a version, at most maxAuthors;
	// Truncated is set if there are more.
	By        []Revoker
	Truncated bool
}

// Revoker is the author of a lost revocation, or acl.AuthorRoot without
// names. New is set if it was not in the access list before the branches
// parted; without a person only the lost branch knows it.
type Revoker struct {
	BranchAuthor
	// At is the time the author's clock gave the version. It is not verified,
	// and nil if it is no date the API can express.
	At *time.Time
}

// lostRevocations is never nil.
func lostRevocations(list []acl.LostRevocation) []LostRevocation {
	out := make([]LostRevocation, 0, len(list))
	for _, l := range list {
		x := LostRevocation{DeviceID: l.Device.DeviceID, Person: l.Device.Person, DeviceName: l.Device.DeviceName}
		x.Truncated = len(l.By) > maxAuthors
		for _, r := range l.By[:min(len(l.By), maxAuthors)] {
			by := Revoker{BranchAuthor: BranchAuthor{DeviceID: r.Author, New: r.New}, At: claimedTime(r.Version)}
			if r.Device != nil {
				by.Person, by.DeviceName = r.Device.Person, r.Device.DeviceName
			}
			x.By = append(x.By, by)
		}
		out = append(out, x)
	}
	return out
}

// claimedTime returns the time v's author claims. The clock of a version
// reaches beyond the year 9999, which no JSON date can hold: such a version
// must not make the whole answer fail.
func claimedTime(v *acl.Version) *time.Time {
	ts, err := hlc.Parse(v.CreatedHLC)
	if err != nil {
		return nil
	}
	t := time.UnixMilli(int64(ts.MS)).UTC()
	if t.Year() > 9999 {
		return nil
	}
	return &t
}
