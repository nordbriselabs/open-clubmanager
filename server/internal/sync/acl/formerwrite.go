package acl

import "github.com/nordbriselabs/open-clubmanager/server/internal/db"

// FormerWrite returns the scopes an active device had rw on in an earlier
// version of chain, version 1 first, but no longer has in the last one.
// Revoking the device ends its streams there without a cutoff, so nothing it
// ever wrote in them counts any more (§17.3, §17.4). It is nil for a device
// that is unknown or revoked: then nothing more is lost.
//
// Segments count by the ACL version they name (§13.2 rule 5), so every version
// matters, also one that changed the permissions of a role. A scope is not
// left out because no segment of the device is known: the folder may lag
// behind, its files may be gone, and this device may not be able to read the
// scope, while another device has accepted changes there.
func FormerWrite(chain []*Version, deviceID string) []db.Scope {
	if len(chain) == 0 {
		return nil
	}
	head := chain[len(chain)-1]
	if d := head.Device(deviceID); d == nil || !d.Active() {
		return nil
	}
	var out []db.Scope
	for _, s := range db.Scopes {
		if head.Perm(deviceID, s).CanWrite() {
			continue
		}
		for _, v := range chain {
			if v.Perm(deviceID, s).CanWrite() {
				out = append(out, s)
				break
			}
		}
	}
	return out
}
