package acl

import "slices"

// LostRevocation is a device that is active in an access list although a
// valid version the root key decided against revoked it (§17.5). That can be
// intended: whoever used the recovery kit may have chosen the other branch
// knowingly.
type LostRevocation struct {
	// Device names the device: its entry in the newest version that the
	// access list and one of the lost revocations both follow, or in the
	// access list itself if it was added on both sides later. It is never the
	// entry of a lost version, whose author could have renamed the device.
	Device *Device
	// By are the versions that revoked it, one per author: the root key and
	// authors of the common version first, so that nobody can crowd them out
	// with new devices, then by version, highest first.
	By []Revoker
}

// Revoker is a lost version that revoked a device.
type Revoker struct {
	*Version
	// Device names its author by the same rule. It is nil for the root key,
	// and for a device that only versions beside the access list know.
	Device *Device
	// New is set if the author is not part of the common version.
	New bool
}

// Lost are the versions Resolve found on branches the root key decided
// against, to compare access lists with.
type Lost struct {
	// all are the valid versions, revoking the lost ones that revoke a device.
	// Both are ordered by version, lowest first.
	all, revoking []*Version
}

// Lost returns the lost versions. Those of an undecided fork are not among
// them. If this device accepted a version beside the branches of the fork,
// one of these wins in any case, so what it accepted there is lost for them.
func (r *Resolution) Lost() *Lost {
	l := &Lost{}
	lost := map[[32]byte]bool{} // of every version added
	add := func(v *Version, isLost bool) {
		if _, seen := lost[v.Sum]; !seen {
			lost[v.Sum] = isLost
			l.all = append(l.all, v)
		}
	}
	if r.Fork != nil {
		for _, t := range r.Fork.Tips {
			for _, v := range t.Line {
				add(v, false)
			}
		}
	}
	for _, v := range r.Chain {
		add(v, r.Fork != nil)
	}
	for _, x := range r.Rejected {
		if x.Lost != nil {
			add(x.Lost, true)
		}
	}
	slices.SortFunc(l.all, func(a, b *Version) int { return compare(b, a) })
	for _, v := range l.all {
		if lost[v.Sum] && slices.ContainsFunc(v.Devices, v.revokes) {
			l.revoking = append(l.revoking, v)
		}
	}
	return l
}

// revokes reports whether v is the version that revoked d.
func (v *Version) revokes(d Device) bool { return !d.Active() && d.RevokedIn == v.ACL.Version }

// ValidPaths returns the file names of all valid versions, lost or not.
func (l *Lost) ValidPaths() map[string]bool {
	out := make(map[string]bool, len(l.all))
	for _, v := range l.all {
		out[v.Path()] = true
	}
	return out
}

// Devices returns the ids of all devices a lost version revoked.
func (l *Lost) Devices() map[string]bool {
	out := map[string]bool{}
	for _, v := range l.revoking {
		for _, d := range v.Devices {
			if v.revokes(d) {
				out[d.DeviceID] = true
			}
		}
	}
	return out
}

// Revocations returns the devices that are active in the last version of
// line, version 1 first, although a lost version revoked them, in the order
// of that version.
func (l *Lost) Revocations(line []*Version) []LostRevocation {
	if len(line) == 0 || len(l.revoking) == 0 {
		return nil
	}
	list := line[len(line)-1]
	on := map[[32]byte]bool{}
	for _, v := range line {
		on[v.Sum] = true
	}
	// common maps every version to the newest one it shares with line. Version
	// numbers ascend, so the previous version is always done before.
	common := map[string]*Version{}
	for _, v := range l.all {
		c := v
		if !on[v.Sum] {
			c = nil
			if v.Prev != nil {
				c = common[*v.Prev]
			}
		}
		common[v.Hash()] = c
	}
	named := func(at *Version, id string) (d *Device, isNew bool) {
		if at != nil {
			if d := at.Device(id); d != nil {
				return d, false
			}
		}
		return list.Device(id), true
	}

	revoking := map[string][]*Version{}
	for _, v := range l.revoking {
		if on[v.Sum] {
			continue
		}
		for _, d := range v.Devices {
			if v.revokes(d) {
				revoking[d.DeviceID] = append(revoking[d.DeviceID], v)
			}
		}
	}
	var out []LostRevocation
	for i := range list.Devices {
		d := &list.Devices[i]
		vs := revoking[d.DeviceID]
		if !d.Active() || len(vs) == 0 {
			continue
		}
		var newest *Version
		seen := map[string]bool{}
		x := LostRevocation{}
		for _, v := range slices.Backward(vs) {
			c := common[v.Hash()]
			if c != nil && (newest == nil || c.ACL.Version > newest.ACL.Version) {
				newest = c
			}
			if seen[v.Author] {
				continue
			}
			seen[v.Author] = true
			by := Revoker{Version: v}
			if v.Author != AuthorRoot {
				by.Device, by.New = named(c, v.Author)
			}
			x.By = append(x.By, by)
		}
		slices.SortStableFunc(x.By, func(a, b Revoker) int {
			switch {
			case a.New == b.New:
				return 0
			case b.New:
				return -1
			}
			return 1
		})
		x.Device, _ = named(newest, d.DeviceID)
		out = append(out, x)
	}
	return out
}
