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

// WriteLoss names a device that a reset of the roles took rw from, and the
// scopes. It can still write there with segments that name an older version of
// the access list (§13.2 rule 5); only revoking it ends that.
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
// returned with it.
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
// revoked. The caller gives self the board role.
func (r *roleReset) apply(next *acl.ACL, self string) error {
	before := next.Clone()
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
	for _, d := range next.Devices {
		if d.DeviceID == self {
			continue
		}
		var lost []db.Scope
		for _, s := range db.Scopes {
			if before.Perm(d.DeviceID, s).CanWrite() && !next.Perm(d.DeviceID, s).CanWrite() {
				lost = append(lost, s)
			}
		}
		if lost != nil {
			r.found = append(r.found, WriteLoss{Device: d, Scopes: lost})
		}
	}
	return nil
}
