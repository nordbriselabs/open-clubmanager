package collab

import (
	"context"
	"fmt"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
)

// maxKeyHolders bounds how many devices keyHolderWarning names.
const maxKeyHolders = 10

// keyHolderWarning says which devices may have the current key of a scope their
// role does not let them read (docs/sync-protocol.md §9, ADR 0012), and for
// which scopes nobody could check it. It returns "" if there is nothing to say.
// It stays until a new epoch has begun or the device may read the scope.
func keyHolderWarning(ctx context.Context, c *club.Club) (string, error) {
	holders, unchecked, err := c.KeyHolders(ctx)
	if err != nil {
		return "", err
	}
	var lines []string
	if len(holders) > 0 {
		var names []string
		for _, h := range holders[:min(len(holders), maxKeyHolders)] {
			name := h.DeviceID
			if h.Device != nil {
				name = fmt.Sprintf("%s / %s (%s)", h.Device.Person, h.Device.DeviceName, h.DeviceID)
			}
			names = append(names, fmt.Sprintf("%s: %s", h.Scope, name))
		}
		if n := len(holders) - len(names); n > 0 {
			names = append(names, fmt.Sprintf("and %d more", n))
		}
		lines = append(lines, "collab: a device may still have a key its role does not allow and could read new data ("+
			strings.Join(names, "; ")+"). Any further change of roles or devices replaces the key. Make it on this computer.")
	}
	if len(unchecked) > 0 {
		names := make([]string, 0, len(unchecked))
		for _, s := range unchecked {
			names = append(names, string(s))
		}
		lines = append(lines, "collab: the last change of roles or devices could not check in the folder whether a device has a key its role does not allow ("+
			strings.Join(names, ", ")+").")
	}
	return strings.Join(lines, "\n"), nil
}

// addKeyHolderWarning shows the warning like the error of the last sync, which
// itself may have succeeded.
func (st *Status) addKeyHolderWarning(ctx context.Context, c *club.Club) error {
	w, err := keyHolderWarning(ctx, c)
	if err != nil || w == "" {
		return err
	}
	if st.LastError != "" {
		w = st.LastError + "\n" + w
	}
	st.LastError = w
	return nil
}
