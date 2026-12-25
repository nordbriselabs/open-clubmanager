package collab

import (
	"context"
	"slices"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// KeyWarning says which devices may have the current key of a scope their role
// does not let them read (docs/sync-protocol.md §9, ADR 0012), and for which
// scopes the last change could not check it. A device stays named until a new
// epoch has begun or it may read the scope.
type KeyWarning struct {
	Holders   []KeyHolder
	Unchecked []db.Scope
}

// KeyHolder is a device with the scopes whose current key it may have.
type KeyHolder struct {
	DeviceID string
	// Person and DeviceName are empty if the access list does not name the device.
	Person, DeviceName string
	Scopes             []db.Scope
}

// GroupKeyHolders groups holders by device. Devices no access list names come
// last: anybody who can write to the folder can invent them, and they must not
// push the others out of a shortened list.
func GroupKeyHolders(holders []club.KeyHolder) []KeyHolder {
	var listed, unlisted []KeyHolder
	for _, h := range holders {
		list, k := &unlisted, KeyHolder{DeviceID: h.DeviceID}
		if h.Device != nil {
			list, k.Person, k.DeviceName = &listed, h.Device.Person, h.Device.DeviceName
		}
		i := slices.IndexFunc(*list, func(o KeyHolder) bool { return o.DeviceID == h.DeviceID })
		if i < 0 {
			i = len(*list)
			*list = append(*list, k)
		}
		(*list)[i].Scopes = append((*list)[i].Scopes, h.Scope)
	}
	return append(listed, unlisted...)
}

// keyWarning returns the warning of c, or nil if there is nothing to say.
func keyWarning(ctx context.Context, c *club.Club) (*KeyWarning, error) {
	holders, unchecked, err := c.KeyHolders(ctx)
	if err != nil || len(holders) == 0 && len(unchecked) == 0 {
		return nil, err
	}
	return &KeyWarning{Holders: GroupKeyHolders(holders), Unchecked: unchecked}, nil
}
