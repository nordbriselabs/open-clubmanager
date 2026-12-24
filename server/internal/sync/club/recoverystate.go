package club

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file lets a person see and confirm the access list the recovery kit is
// about to sign (§17.5): PreviewRecovery reads it without changing anything,
// and Recover with Confirmed signs nothing else.

var (
	// ErrFolderUnreadable is returned when the storage location could not be
	// read, or holds no club, where only its current content counts.
	ErrFolderUnreadable = errors.New("club: the storage location cannot be read")
	// ErrStateChanged is returned when the access list or its competing
	// branches are no longer the ones the person confirmed, or there is a
	// hint they did not see. Nothing was signed; the folder holds at most a
	// new copy of this device's own key (parkKey).
	ErrStateChanged = errors.New("club: the access list has changed since it was shown; check it again")
)

func unreadable(err error) error { return fmt.Errorf("%w: %w", ErrFolderUnreadable, err) }

// folderState is what the ACL files in the folder and the ones this device
// remembers come to. Reading it changes nothing.
type folderState struct {
	*acl.Resolution
	cands []acl.Candidate
	alone unpaired
	// read is set if the folder itself held the club and ACL files. Without
	// it the state rests on what this device remembers alone.
	read bool
	// required and pinned describe the enrollment checkpoint (sync_club).
	required, pinned bool
}

func (s *folderState) head() *acl.Version {
	if len(s.Chain) == 0 {
		return nil
	}
	return s.Chain[len(s.Chain)-1]
}

// ends returns the hashes of the versions the recovery kit could continue:
// the ends of the branches during a fork, else the head.
func (s *folderState) ends() []string {
	var out []string
	if s.Fork != nil {
		for _, t := range s.Fork.Tips {
			out = append(out, t.Hash())
		}
	} else if head := s.head(); head != nil {
		out = append(out, head.Hash())
	}
	slices.Sort(out)
	return out
}

// versionsID names the versions of the state: the one this device follows and
// every branch of an undecided fork, also those a list for the person leaves
// out. Each hash covers all versions before it. Versions the root key already
// decided against are not part of it: they change neither the access list nor
// what can be chosen. If one revoked a device, that is a hint (see id).
func (s *folderState) versionsID() string {
	head := ""
	if h := s.head(); h != nil {
		head = h.Hash()
	}
	return wire.FormatHash(sha256.Sum256([]byte("ocm.recovery-state.v1\n" + head + "\n" + strings.Join(s.ends(), "\n"))))
}

// RecoveryState is what a person checks before the recovery kit is used.
type RecoveryState struct {
	// ID names exactly this state and its hints for Confirmed.
	ID       string
	ClubName string
	// Head is the version this device follows; during a fork that may be the
	// one before the competing versions, or nil if version 1 is contested.
	Head *acl.Version
	// Fork is the undecided fork, or nil.
	Fork *acl.Fork
	// Gaps says whether the access list in the folder is recognizably
	// incomplete.
	Gaps Gaps

	chain []*acl.Version
	lost  *acl.Lost
}

// LostRevocations returns the devices that are active in Head, or in the
// given branch of the fork, although a version the root key decided against
// revoked them.
func (st *RecoveryState) LostRevocations(branch *acl.Tip) []acl.LostRevocation {
	if branch != nil {
		return st.lost.Revocations(branch.Line)
	}
	return st.lost.Revocations(st.chain)
}

func (s *folderState) recovery(g *acl.Genesis) (*RecoveryState, error) {
	switch {
	case !s.read:
		return nil, ErrFolderUnreadable
	case s.head() == nil && s.Fork == nil:
		return nil, ErrNotMember
	}
	lost := s.Lost()
	return &RecoveryState{
		ID: s.id(), ClubName: g.Name, Head: s.head(), Fork: s.Fork, Gaps: s.gaps(lost), chain: s.Chain, lost: lost,
	}, nil
}

// PreviewRecovery reads the folder anew and returns the access list Recover
// would continue now. It checks the kit first, and it changes neither the
// folder nor anything on this device. If the folder cannot be read it fails
// with ErrFolderUnreadable instead of returning what the device remembers.
func (c *Club) PreviewRecovery(ctx context.Context, kitText string) (*RecoveryState, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.status == "" {
		return nil, ErrNoClub
	}
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	kit, err := c.openKit(kitText)
	if err != nil {
		return nil, err
	}
	kit.Wipe()
	s, err := c.resolve(ctx, nil)
	if err != nil {
		return nil, err
	}
	return s.recovery(c.genesis)
}

// PreviewRecovery is Club.PreviewRecovery for a device without a club: the
// access list RecoverNew would continue in the folder tr.
func PreviewRecovery(ctx context.Context, tr transport.Transport, kitText string) (*RecoveryState, error) {
	c, s, kit, err := openFolder(ctx, tr, kitText)
	if err != nil {
		return nil, err
	}
	kit.Wipe()
	return s.recovery(c.genesis)
}

// openFolder checks a recovery kit against the club in tr and reads its ACL,
// without a local database. The caller wipes the kit.
func openFolder(ctx context.Context, tr transport.Transport, kitText string) (*Club, *folderState, *identity.RecoveryKit, error) {
	g, _, _, err := fetchGenesis(ctx, tr)
	if err != nil {
		return nil, nil, nil, err
	}
	c := &Club{tr: tr, genesis: g}
	kit, err := c.openKit(kitText)
	if err != nil {
		return nil, nil, nil, err
	}
	s := &folderState{}
	if s.cands, s.alone, err = c.remoteCandidates(ctx); err == nil {
		s.read = len(s.cands) > 0
		s.Resolution, err = acl.Resolve(g, s.cands, nil)
	}
	if err != nil {
		kit.Wipe()
		return nil, nil, nil, err
	}
	return c, s, kit, nil
}

// RecoverOption changes how Recover, RecoverNew and CheckRecovery work.
type RecoverOption func(*recovery)

// Confirmed lets the root key sign only the state with the ID a preview
// returned (RecoveryState.ID). The folder is read again directly before
// signing; if the state differs by then, or there is a hint the person did not
// see (RecoveryState.Gaps and LostRevocations), the recovery fails with
// ErrStateChanged, and with ErrFolderUnreadable if the folder cannot be read.
//
// If further versions are needed to outweigh competing branches, none is
// signed once a version is known that was not part of the confirmed state.
// The fork then stays open and Fork reports it. A version that arrives after
// the last look before a further one is signed can still lose unseen.
func Confirmed(id string) RecoverOption {
	return func(r *recovery) { r.confirmed, r.state = true, id }
}

// MakeRoom lets RecoverNew run on a device that still holds synced data.
// clear removes it, once nothing but signing and writing the new version is
// left to do. If RecoverNew fails before that, clear was not called.
func MakeRoom(clear func(ctx context.Context) error) RecoverOption {
	return func(r *recovery) { r.room = clear }
}

// recovery is one use of the recovery kit. A nil *recovery checks nothing.
type recovery struct {
	confirmed bool
	state     string
	room      func(ctx context.Context) error
	reset     *roleReset // nil leaves the roles as they are
	// ready runs once, directly before the first version is signed.
	ready func(ctx context.Context) error
	// last are the ends the last check accepted. After the first version was
	// published known holds them and the own versions.
	last  []string
	known map[string]bool
}

func newRecovery(opts []RecoverOption) *recovery {
	r := &recovery{}
	for _, o := range opts {
		o(r)
	}
	return r
}

// check fails unless s is the state the person confirmed or, after a version
// was published, that state with only this device's versions added. Hints
// count only until then: the first version decided what they are about, and a
// file that anybody with access to the folder can write must not leave the
// fork open halfway.
func (r *recovery) check(s *folderState) error {
	switch {
	case r == nil:
		return nil
	case !r.confirmed && r.reset != nil:
		return ErrResetUnconfirmed
	case !r.confirmed:
		return nil
	case !s.read:
		return ErrFolderUnreadable
	}
	ends := s.ends()
	if r.known == nil && !s.confirmedBy(r.state) ||
		r.known != nil && slices.ContainsFunc(ends, func(h string) bool { return !r.known[h] }) {
		return ErrStateChanged
	}
	r.last = ends
	return nil
}

// published records that v was signed after the last check.
func (r *recovery) published(v *acl.Version) {
	r.known, r.ready = map[string]bool{v.Hash(): true}, nil
	for _, h := range r.last {
		r.known[h] = true
	}
}

// beforeSigning runs when everything the new version needs is at hand: it
// reads the ACL files a last time, checks them, and makes room. The caller
// signs next.
func (r *recovery) beforeSigning(ctx context.Context, c *Club) error {
	if r == nil {
		return nil
	}
	if r.confirmed {
		s, err := c.resolve(ctx, nil)
		if err != nil {
			return err
		}
		if err := r.check(s); err != nil {
			return err
		}
	}
	if r.ready == nil {
		return nil
	}
	if err := r.ready(ctx); err != nil {
		return err
	}
	// The same change may be signed a second time (mutate).
	r.ready = nil
	return nil
}
