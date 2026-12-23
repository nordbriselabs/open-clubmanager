package club

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// This file lets the recovery kit replace the roles of the access list with
// the default ones in the version it signs (§17.5). It is the only way to undo
// a change of the roles themselves, and the only change that may take rw away
// from a device without revoking it (§17.3).

var (
	// ErrResetUnconfirmed is returned for ResetRoles without Confirmed.
	ErrResetUnconfirmed = errors.New("club: the roles can only be reset together with a confirmed access list")
	// ErrRolesNeeded is returned if a reset removes the role of an active
	// device and the request names no other one, as a *RolesNeededError.
	ErrRolesNeeded = errors.New("club: devices have a role that is not a default role; choose one for each")
	// ErrRoleNotNeeded is returned if a reset names a role for a device that
	// keeps its own one, for this device or for a revoked one.
	ErrRoleNotNeeded = errors.New("club: a role can only be chosen for another device whose role is not a default role")
)

// RolesNeededError is ErrRolesNeeded with the devices.
type RolesNeededError struct{ Devices []acl.Device }

func (e *RolesNeededError) Error() string {
	ids := make([]string, 0, len(e.Devices))
	for _, d := range e.Devices {
		ids = append(ids, d.DeviceID)
	}
	return fmt.Sprintf("%v: %s", ErrRolesNeeded, strings.Join(ids, ", "))
}
func (e *RolesNeededError) Unwrap() error { return ErrRolesNeeded }

// WriteLoss names an active device that has no rw on some scopes after a reset
// of the roles, but had it in an earlier version of the access list
// (acl.FormerWrite): taken by the reset, by an earlier one or by another
// change. It can still write there with segments that name the older version
// (§13.2 rule 5); only revoking it ends that. Since the chain says so, and not
// what the reset itself changed, a repeated reset names it again.
type WriteLoss struct {
	Device acl.Device // with its role after the reset
	Scopes []db.Scope
}

// ResetRoles lets the version the recovery kit signs have exactly the roles of
// acl.DefaultRoles. This device gets the board role; every other active device
// keeps the id of its role. If that is not one of a default role, roles must
// name one for the device (by device id), else nothing is signed and the error
// is a *RolesNeededError. It works only together with Confirmed.
//
// losses, if not nil, is set once the version is published, also if an error is
// returned, unless the version lost to another one of the root key. Only if
// writing the version itself failed it is not set, although the version may be
// in the folder; the next reset then names the devices.
func ResetRoles(roles map[string]string, losses *[]WriteLoss) RecoverOption {
	return func(r *recovery) { r.reset = &roleReset{roles: roles, losses: losses} }
}

// roleReset is what ResetRoles asks for.
type roleReset struct {
	roles  map[string]string
	losses *[]WriteLoss
	found  []WriteLoss // of the draft
}

// apply resets the roles of the draft next, in which the device self is not
// revoked. The caller gives self the board role. line is the chain next follows.
func (r *roleReset) apply(next *acl.ACL, self string, line []*acl.Version) error {
	next.Roles = acl.DefaultRoles()
	needed := &RolesNeededError{}
	for i := range next.Devices {
		d := &next.Devices[i]
		if !d.Active() || d.DeviceID == self {
			continue
		}
		role, named := r.roles[d.DeviceID]
		_, isDefault := next.Roles[d.Role]
		switch {
		case isDefault && named:
			return fmt.Errorf("%w: %s", ErrRoleNotNeeded, d.DeviceID)
		case isDefault:
		case !named:
			needed.Devices = append(needed.Devices, *d)
		default:
			if _, ok := next.Roles[role]; !ok {
				return fmt.Errorf("%w: %s", ErrUnknownRole, role)
			}
			d.Role = role
		}
	}
	for _, id := range slices.Sorted(maps.Keys(r.roles)) {
		switch d := next.Device(id); {
		case d == nil && id != self:
			return fmt.Errorf("%w: %s", ErrUnknownDevice, id)
		case id == self || !d.Active():
			return fmt.Errorf("%w: %s", ErrRoleNotNeeded, id)
		}
	}
	if len(needed.Devices) > 0 {
		return needed
	}
	r.found = nil
	chain := append(slices.Clone(line), &acl.Version{ACL: next})
	for _, d := range next.Devices {
		if d.DeviceID == self {
			continue
		}
		if lost := acl.FormerWrite(chain, d.DeviceID); lost != nil {
			r.found = append(r.found, WriteLoss{Device: d, Scopes: lost})
		}
	}
	return nil
}

// resetPublished hands out the losses once a version with the reset roles is in the
// folder, whatever fails after that.
func (r *recovery) resetPublished() {
	if r != nil && r.reset != nil && r.reset.losses != nil {
		*r.reset.losses = r.reset.found
	}
}

// resetLost takes the losses back: another decision of the root key won.
func (r *recovery) resetLost() {
	if r != nil && r.reset != nil && r.reset.losses != nil {
		*r.reset.losses = nil
	}
}
