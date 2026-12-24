package club

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

var (
	// ErrKeyEntryBlocked says that an entry in the folder stands in the way of
	// key files, and that nothing the club needs is lost by deleting it.
	ErrKeyEntryBlocked = errors.New("club: an entry in the folder is in the way of key files")
	// ErrKeyEntryDenied says that this device may not read or write an entry
	// under keys/ that the club needs. It must not be deleted: the permissions
	// have to be restored.
	ErrKeyEntryDenied = errors.New("club: missing permission for an entry in the folder that key files need")
)

// KeyEntryError names the entry in the folder because of which key files could
// not be written or read (§9, blocked epochs). No ACL version was published: a
// device that was to be removed is still a member. Repeating does not help as
// long as the entry is there, except if it only appeared meanwhile.
type KeyEntryError struct {
	// Kind is ErrKeyEntryBlocked or ErrKeyEntryDenied.
	Kind error
	// Entry is the path relative to the club folder. Its last part may have been
	// chosen by anyone who can write to the folder.
	Entry string
	Err   error
}

// Error leaves Err out: the message goes to the user interface.
func (e *KeyEntryError) Error() string { return fmt.Sprintf("%v: %s", e.Kind, e.Entry) }

func (e *KeyEntryError) Unwrap() []error { return []error{e.Kind, e.Err} }

// keyEntryError turns an error of the folder that names an entry into a
// *KeyEntryError and returns any other error as it is. others are the known
// versions beside the chain up to head.
func keyEntryError(head *acl.Version, others []*acl.Version, err error) error {
	var at *transport.EntryError
	if !errors.As(err, &at) || at.Path == "." {
		return err
	}
	out := &KeyEntryError{Kind: ErrKeyEntryBlocked, Entry: at.Path, Err: err}
	if errors.Is(at, transport.ErrBlocked) {
		return out // no directory, so it holds no key files
	}
	parts := strings.Split(at.Path, "/")
	if len(parts) < 3 || parts[0]+"/" != layout.KeysDir || mayHoldKeys(append(slices.Clone(others), head), db.Scope(parts[1]), parts[2]) {
		out.Kind = ErrKeyEntryDenied
		return out
	}
	out.Entry = strings.Join(parts[:3], "/")
	return out
}

// mayHoldKeys reports whether keys/<s>/<name> is the directory of an epoch that
// one of versions knows, so that it may hold keys somebody needs.
func mayHoldKeys(versions []*acl.Version, s db.Scope, name string) bool {
	e, err := strconv.ParseUint(name, 10, 64)
	if err != nil || strconv.FormatUint(e, 10) != name {
		return false // never a directory of the app
	}
	return slices.ContainsFunc(versions, func(v *acl.Version) bool { return e <= v.Epochs[s] })
}

// tooManyEpochs is the error for a scope with more occupied epochs than can be
// skipped. It names entry, whose removal frees an epoch; without one ("") only
// ErrKeyConflict is left.
func tooManyEpochs(s db.Scope, entry string) error {
	err := fmt.Errorf("%w: more than %d epochs of %s are occupied", ErrKeyConflict, maxSkippedEpochs, s)
	if entry == "" {
		return err
	}
	return &KeyEntryError{Kind: ErrKeyEntryBlocked, Entry: entry, Err: err}
}

// removableEntry returns the entry of keys/<s>/ that files, the paths found for
// one epoch, belong to, or "" if one of versions knows the epoch.
func removableEntry(versions []*acl.Version, s db.Scope, files []string) string {
	if len(files) == 0 {
		return ""
	}
	name, _, _ := strings.Cut(strings.TrimPrefix(files[0], scopeDir(s)+"/"), "/")
	if mayHoldKeys(versions, s, name) {
		return ""
	}
	return scopeDir(s) + "/" + name
}
