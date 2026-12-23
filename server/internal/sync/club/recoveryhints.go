package club

import (
	"errors"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
)

// This file holds what the preview of the recovery kit warns about (§17.5):
// signs in the folder that the access list it shows is wrong or incomplete.
// They are warnings only. A state with hints can be confirmed and signed.

// Gaps says why the access list in the folder is recognizably incomplete: a
// file there is not a valid version this device has, so a revocation may be
// missing. Everybody who can write to the folder can cause each of them. A
// file that is gone without a trace causes none.
type Gaps struct {
	// MissingSignature: a list is there without its signature.
	MissingSignature bool
	// MissingList: a signature is there without its list.
	MissingList bool
	// MissingPrevious: the version a signed list follows is not there, or not
	// as a valid version. The list itself could not be checked.
	MissingPrevious bool
	// InvalidFile: a list or its signature is damaged, forged, or from
	// somebody who may not change the access list.
	InvalidFile bool
}

func (s *folderState) gaps(lost *acl.Lost) Gaps {
	have := lost.ValidPaths()
	// A second copy that is broken hides nothing if the version is known.
	unknown := func(p string) bool { return !have[p] }
	g := Gaps{
		MissingSignature: slices.ContainsFunc(s.alone.unsigned, unknown),
		MissingList:      slices.ContainsFunc(s.alone.sigOnly, unknown),
	}
	for _, r := range s.Rejected {
		switch {
		case r.Lost != nil || !unknown(r.Path):
		case errors.Is(r.Err, acl.ErrMissingPrev):
			g.MissingPrevious = true
		default:
			g.InvalidFile = true
		}
	}
	return g
}

// hints returns one key for every hint that makes a person check again: each
// kind of gap, and each device a lost version revoked that is active in the
// access list shown or in a branch. How many files or versions cause a hint
// and who signed them does not matter, or whoever can write to the folder
// could refuse every confirmation with one more file. There are at most four
// gaps, whatever unverified files name, and for a device it takes a version
// signed by an admin device. Somebody who makes a gap come and go in time with
// the previews can still refuse each one; they could delete the access list as
// well (§17.5).
func (s *folderState) hints() []string {
	lost := s.Lost()
	var out []string
	g := s.gaps(lost)
	for key, set := range map[string]bool{
		"missing-signature": g.MissingSignature, "missing-list": g.MissingList,
		"missing-previous": g.MissingPrevious, "invalid-file": g.InvalidFile,
	} {
		if set {
			out = append(out, key)
		}
	}
	if revoked := lost.Devices(); len(revoked) > 0 {
		lists := []*acl.Version{}
		if head := s.head(); head != nil {
			lists = append(lists, head)
		}
		if s.Fork != nil {
			for _, t := range s.Fork.Tips {
				lists = append(lists, t.Version)
			}
		}
		for _, l := range lists {
			for _, d := range l.Devices {
				if d.Active() && revoked[d.DeviceID] {
					out = append(out, "revoked:"+d.DeviceID)
					revoked[d.DeviceID] = false
				}
			}
		}
	}
	slices.Sort(out)
	return out
}

// hintSep separates the hash and the hints in the ID of a state.
const hintSep = ";"

// id names the state together with the hints the person sees.
func (s *folderState) id() string {
	return strings.Join(append([]string{s.versionsID()}, s.hints()...), hintSep)
}

// confirmedBy reports whether a person who saw the state with this id saw the
// versions of s and every hint there is now. A hint that is gone, for example
// because a file arrived completely, needs no new look.
func (s *folderState) confirmedBy(id string) bool {
	seen := strings.Split(id, hintSep)
	return seen[0] == s.versionsID() &&
		!slices.ContainsFunc(s.hints(), func(h string) bool { return !slices.Contains(seen[1:], h) })
}
