package club

import (
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// The app advises to delete an entry (ErrKeyEntryBlocked) only if it has
// verified that no keys of the club are lost with it: it is no directory, or
// all files in it were listed and none can be a key file. What it cannot look
// into, or whose name it cannot show as it is, it never advises to delete.

var (
	// ErrKeyEntryBlocked says that an entry in the folder stands in the way of
	// key files, and that nothing the club needs is lost by deleting it.
	ErrKeyEntryBlocked = errors.New("club: an entry in the folder is in the way of key files")
	// ErrKeyEntryDenied says that this device may not read or write an entry
	// under keys/. It must not be deleted, as it may hold keys, also of a
	// version that has not arrived yet: the permissions have to be restored. An
	// epoch nobody uses is then skipped like any other occupied one.
	ErrKeyEntryDenied = errors.New("club: missing permission for an entry in the folder that key files need")
)

// KeyEntryError names the entry in the folder because of which key files could
// not be written or read (§9, blocked epochs). No ACL version was published: a
// device that was to be removed is still a member. Repeating does not help as
// long as the entry is there, except if it only appeared meanwhile.
type KeyEntryError struct {
	// Kind is ErrKeyEntryBlocked or ErrKeyEntryDenied.
	Kind error
	// Entry is the path relative to the club folder, as shownEntry returns it.
	Entry string
	Err   error
}

// Error leaves Err out: the message goes to the user interface.
func (e *KeyEntryError) Error() string { return fmt.Sprintf("%v: %s", e.Kind, e.Entry) }

func (e *KeyEntryError) Unwrap() []error { return []error{e.Kind, e.Err} }

// maxEntryLen is the number of characters shownEntry keeps. Every path of a key
// file is shorter.
const maxEntryLen = 100

// shownEntry returns p for a message. Anyone who can write to the folder may
// have chosen the names in it, so only ASCII letters, digits, '.', '_' and '-'
// are kept, and a long path is cut: nothing invisible or like a sentence can
// lead somebody to another entry. exact is false if anything was changed.
func shownEntry(p string) (shown string, exact bool) {
	var b strings.Builder
	exact = utf8.ValidString(p)
	n := 0
	for _, r := range p {
		if n == maxEntryLen {
			return b.String() + "…", false
		}
		n++
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._-/", r) {
			b.WriteRune(r)
			continue
		}
		b.WriteRune(unicode.ReplacementChar)
		exact = false
	}
	return b.String(), exact
}

// keyEntryError turns an error of the folder that names an entry into a
// *KeyEntryError, or into ErrKeyConflict if the entry would have to be deleted
// but its name cannot be shown as it is. It returns any other error as it is.
func keyEntryError(err error) error {
	var at *transport.EntryError
	if !errors.As(err, &at) || at.Path == "." {
		return err
	}
	entry, exact := shownEntry(at.Path)
	if !errors.Is(at, transport.ErrBlocked) {
		return &KeyEntryError{Kind: ErrKeyEntryDenied, Entry: entry, Err: err}
	}
	if !exact {
		return fmt.Errorf("%w: something is in the way at %s", ErrKeyConflict, entry)
	}
	// No directory, so it holds no key files.
	return &KeyEntryError{Kind: ErrKeyEntryBlocked, Entry: entry, Err: err}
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

// mayBeKeyFile reports whether p is a key file, or a file that a device or a
// sync program left while writing one, e.g. a conflict copy: the key file itself
// may just not have arrived yet.
func mayBeKeyFile(p string) bool {
	if e, ok := layout.Parse(p); ok && (e.Kind == layout.KindKey || e.Kind == layout.KindKeyCopy) {
		return true
	}
	name := strings.ToLower(path.Base(p))
	return strings.Contains(name, ".age") || strings.HasPrefix(name, transport.TempPrefix)
}

// removable collects the entries of occupied epochs that can be deleted without
// losing keys: the first one that is no directory, and the first directory.
type removable struct{ nonDir, dir string }

// add looks at the entries of keys/<s>/ that files, all paths found for one
// epoch, belong to. versions are the known ones outside the chain.
//
// Key files are written before the version they belong to, so a directory with
// key files may be needed even if no known version has its epoch.
func (r *removable) add(versions []*acl.Version, s db.Scope, files []string) {
	prefix := scopeDir(s) + "/"
	keep, dirs := map[string]bool{}, []string{}
	for _, f := range files {
		name, _, below := strings.Cut(strings.TrimPrefix(f, prefix), "/")
		if _, exact := shownEntry(prefix + name); !exact {
			continue
		}
		if !below {
			if r.nonDir == "" {
				r.nonDir = prefix + name
			}
			continue
		}
		dirs = append(dirs, name)
		keep[name] = keep[name] || mayBeKeyFile(f) || mayHoldKeys(versions, s, name)
	}
	for _, name := range dirs {
		if r.dir == "" && !keep[name] {
			r.dir = prefix + name
		}
	}
}

// tooManyEpochs is the error for a scope with more occupied epochs than can be
// skipped. It names one entry that can be deleted; without any only
// ErrKeyConflict is left. An epoch can have several entries ("2" and "02"), so
// deleting one is not always enough: the next attempt then names another.
func (r *removable) tooManyEpochs(s db.Scope) error {
	err := fmt.Errorf("%w: more than %d epochs of %s are occupied", ErrKeyConflict, maxSkippedEpochs, s)
	entry := r.nonDir
	if entry == "" {
		entry = r.dir
	}
	if entry == "" {
		return err
	}
	return &KeyEntryError{Kind: ErrKeyEntryBlocked, Entry: entry, Err: err}
}
