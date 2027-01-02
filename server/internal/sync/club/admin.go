package club

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

var (
	ErrUnknownDevice = errors.New("club: device is not in the ACL")
	ErrDeviceRevoked = errors.New("club: device is revoked; add a new device instead")
	// ErrCutoffRecorded is returned if the device is revoked already with
	// another cutoff than the one asked for: the recorded one stays (§8.2
	// rule 9), so segments between the two are not discarded.
	ErrCutoffRecorded = errors.New("club: device is already revoked with another cutoff, which cannot be changed")
	// ErrLastAdmin protects against locking the club out by accident. The
	// recovery kit could still restore administration.
	ErrLastAdmin = errors.New("club: change would leave no active admin device")
	// ErrRoleLosesWrite is returned for a role change that removes rw on a
	// scope (§17.3), as a *WriteLossError with the scopes.
	ErrRoleLosesWrite = errors.New("club: role change would remove write access; remove the device and invite it again")
	// ErrRevokeLosesChanges is returned for a revocation that would discard
	// what the device wrote with former rights, or that could discard changes
	// this device does not know (§17.4), unless the person agreed to it, as a
	// *ChangeLossError with the scopes.
	ErrRevokeLosesChanges = errors.New("club: removing the device would or could discard changes it made")
	// ErrKitMismatch is returned for a recovery kit of another club.
	ErrKitMismatch = errors.New("club: recovery kit does not belong to this club")
)

// WriteLossError reports the scopes a refused role change would have taken rw
// on from the device.
type WriteLossError struct{ Scopes []db.Scope }

func (e *WriteLossError) Error() string { return fmt.Sprintf("%v: %v", ErrRoleLosesWrite, e.Scopes) }
func (e *WriteLossError) Unwrap() error { return ErrRoleLosesWrite }

// keyJob is one key file to write before an ACL version is published.
type keyJob struct {
	scope     db.Scope
	epoch     uint64
	recipient string // device id or "root"
	// wrapped is the exact file content for a new current epoch, stored in
	// sync_key_files. Other files are wrapped from key for ageRcpt.
	wrapped []byte
	ageRcpt string
	key     []byte
	// skipped is set if no version has the epoch as its current one: the
	// change goes on without the file if it cannot be written (writeKeys).
	skipped bool
	// noFile is set if the job only stores that the recipient, this device,
	// has the key (recordRecipients): no file is written for it.
	noFile bool
	// noRecord is set if the recipient, this device, only receives the key of a
	// skipped epoch: that is not stored (onlyReceived).
	noRecord bool
}

// mutate creates, signs and publishes the next ACL version. fn edits the
// draft; mutate then derives the key changes of §9 from the difference in
// rights per scope:
//   - a scope where some device lost read access, or an admitted one gained
//     rights (gainsRights, ADR 0011), gets a new epoch, wrapped for all
//     readers of the new version and root (rotate; §9, §17.3, §17.4 step 4);
//   - so does a scope whose current key a device may have that may not read it
//     in the new version (keyHolders, ADR 0012). If nothing else needs that
//     epoch, the change goes on without it where the folder does not allow it
//     (startExtra); KeyHolders then names the devices. A device this version
//     revokes always counts as something else;
//   - devices that gained read access receive the keys of all existing
//     epochs (§9, §17.2 step 5, §17.3), except of a skipped one whose key is
//     that of a lost branch where they could not read (mayHaveSkipped), or may
//     be that of a version this device does not know (withheld).
//
// Key files are written before the ACL, so a device that finds itself in
// the ACL also finds its keys. If root is set, the version is signed by the
// root key (§17.5) and missing keys are taken from the root's key files.
// During an ACL fork only the root key writes a version, following branch
// (baseVersion; "" without a choice), and without it mutate returns a
// *ForkError before anything is written. use, or nil, checks what the root key
// signs: before the refresh changes anything, and again after the last read
// of the folder, directly before signing. c.mu must be held.
//
// If the change fails after it may have written a current key for a new reader,
// the error is a *HeldKeysError with these devices.
func (c *Club) mutate(ctx context.Context, root *identity.KeyPair, branch string, use *recovery, fn func(next *acl.ACL) error) (_ *acl.Version, err error) {
	if c.blocked != "" {
		return nil, ErrSyncBlocked
	}
	res, err := c.refreshOwn(ctx, nil, use)
	if err != nil {
		return nil, err
	}
	head, err := c.baseVersion(root, branch)
	if err != nil {
		return nil, err
	}
	// line is the chain up to head, others the known versions beside it.
	line := c.chain
	if c.fork != nil {
		line = c.fork.Tip(head.Hash()).Line
	}
	// The own accepted chain is one of them where it leaves line: if the fork
	// is open inside another branch, no branch of the fork holds it.
	rivals := competing(res.Rejected, c.fork, line)
	others, known := slices.Clone(rivals), slices.Concat(rivals, line)
	for _, v := range c.chain {
		if !slices.ContainsFunc(known, func(o *acl.Version) bool { return o.Sum == v.Sum }) {
			others = append(others, v)
		}
	}
	if head == nil {
		return nil, ErrNotMember
	}
	author, signer := c.dev.ID, c.dev.Sign
	var rootAge age.Identity
	if root != nil {
		author, signer, rootAge = acl.AuthorRoot, root.Sign, root.Age
	} else if !c.isAdmin(head) {
		return nil, ErrNotAdmin
	}
	ts, err := c.tick(ctx)
	if err != nil {
		return nil, err
	}
	next := head.Next(author, ts)
	if err := fn(next); err != nil {
		return nil, err
	}

	var jobs []keyJob
	var extras []*extraEpoch
	var unchecked []db.Scope
	recorded := false
	defer func() {
		if err != nil && recorded {
			err = c.heldKeysError(err, head, next, jobs)
		}
		wipeJobs(jobs)
		for _, x := range extras {
			wipeJobs(x.jobs)
		}
	}()
	versions, revoked := slices.Concat(line, others), revokedIn(head, next)
	for _, s := range db.Scopes {
		before, after := head.Readers(s), next.Readers(s)
		gained := gainsRights(head, next, s)
		needed := gained || slices.ContainsFunc(before, func(id string) bool { return !slices.Contains(after, id) })
		if !needed {
			holders, folderErr, err := c.keyHolders(ctx, head, next, s, versions)
			if err != nil {
				return nil, err
			}
			if slices.ContainsFunc(holders, func(id string) bool { return slices.Contains(revoked, id) }) ||
				folderErr != nil && len(revoked) > 0 {
				// If the folder could not be looked into, nobody knows whether
				// the device can read on: a new epoch, or no removal.
				needed = true
			} else if len(holders) > 0 {
				x := &extraEpoch{scope: s, holders: holders, unchecked: folderErr != nil}
				extras = append(extras, x)
				if err := c.startExtra(ctx, head, next, x, versions, others); err != nil {
					return nil, err
				}
			} else if folderErr != nil {
				unchecked = append(unchecked, s)
			}
		}
		if needed {
			rotated, err := c.rotate(ctx, head, next, s, after, gained, versions, others)
			if err != nil {
				return nil, keyEntryError(err)
			}
			jobs = append(jobs, rotated...)
		}
		for _, id := range after {
			if slices.Contains(before, id) {
				continue
			}
			for e := uint64(1); e <= head.Epochs[s]; e++ {
				skipped, noRecord := SkippedEpoch(line, s, e), false
				if check := head.KeyChecks[s][e-1]; skipped {
					if !mayHaveSkipped(others, s, e, check, id) {
						continue
					}
					if no, err := c.withheld(ctx, line, others, s, e, check, id); err != nil {
						return nil, err
					} else if no {
						continue
					}
					if id == c.dev.ID {
						if noRecord, err = c.onlyReceived(ctx, line, others, s, e, check); err != nil {
							return nil, err
						}
					}
				}
				k, err := c.scopeKey(ctx, head, s, e, rootAge)
				if skipped && errors.Is(err, ErrMissingKey) {
					// Only the device that skipped the epoch may have its key.
					continue
				}
				if err != nil {
					return nil, keyEntryError(err)
				}
				jobs = append(jobs, keyJob{scope: s, epoch: e, recipient: id, ageRcpt: next.Device(id).AgeRecipient, key: k, skipped: skipped, noRecord: noRecord})
			}
		}
	}

	var v *acl.Version
	for again := true; again; {
		// Signed anew if an extra epoch changed; the version from before never
		// leaves this device.
		if err := use.beforeSigning(ctx, c); err != nil {
			return nil, err
		}
		raw, sig, err := acl.SignShortened(next, signer)
		if err != nil {
			return nil, err
		}
		if v, err = acl.Verify(c.genesis, head, raw, sig); err != nil {
			return nil, fmt.Errorf("club: new ACL version would be invalid: %w", err)
		}
		if err := c.republishBranch(ctx, head); err != nil {
			return nil, err
		}
		all := slices.Clone(jobs)
		for _, x := range extras {
			all = append(all, x.jobs...)
		}
		if err := c.recordRecipients(ctx, next, all); err != nil {
			return nil, err
		}
		recorded = true
		if err := c.writeKeys(ctx, jobs); err != nil {
			return nil, keyEntryError(err)
		}
		if again, err = c.eachExtra(ctx, head, next, extras, versions, others, c.writeKeys); err != nil {
			return nil, err
		} else if again {
			continue
		}
		if err := c.checkKeys(ctx, jobs); err != nil {
			return nil, keyEntryError(err)
		}
		if again, err = c.eachExtra(ctx, head, next, extras, versions, others, c.checkKeys); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := publish(ctx, c.tr, v); err != nil {
		return nil, err
	}
	for _, x := range extras {
		if x.unchecked && x.jobs == nil {
			unchecked = append(unchecked, x.scope)
		}
	}
	c.unchecked = unchecked
	use.resetPublished()
	after, err := c.refreshOwn(ctx, v, nil)
	if err != nil {
		return nil, err
	}
	if n := v.ACL.Version; uint64(len(c.chain)) < n || c.chain[n-1].Sum != v.Sum {
		if root != nil && c.fork != nil {
			// Published on the chosen branch, which another root-signed
			// version still outweighs (mutateRoot).
			return v, nil
		}
		use.resetLost()
		return nil, acl.ErrLostConcurrent
	}
	if root != nil {
		for _, r := range after.Rejected {
			if r.Lost != nil && r.Lost.Author == acl.AuthorRoot &&
				!slices.ContainsFunc(rivals, func(o *acl.Version) bool { return o.Sum == r.Lost.Sum }) {
				c.outvoted = append(c.outvoted, r.Lost)
			}
		}
	}
	// A competing version that arrived meanwhile leaves v accepted here, but
	// contested: Fork reports it.
	return v, nil
}

func countAdmins(a *acl.ACL) int {
	n := 0
	for _, d := range a.Devices {
		if a.IsAdmin(d.DeviceID) {
			n++
		}
	}
	return n
}

// ChangeRole gives an active device another role (§17.3). Scopes it can no
// longer read, and scopes where it gains write rights, get a new epoch
// (mutate); scopes it can now read are wrapped for it.
//
// A change that removes rw on any scope is refused with a *WriteLossError and
// no version is written: segments naming an older ACL version still count
// (§13.2 rule 5), so only a revocation with its cutoffs ends the device's
// former rights. Only ResetRoles may do it, and names the devices.
func (c *Club) ChangeRole(ctx context.Context, deviceID, role string) (*acl.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.mutate(ctx, nil, "", nil, func(next *acl.ACL) error {
		var writable []db.Scope
		for _, s := range db.Scopes {
			if next.Perm(deviceID, s).CanWrite() {
				writable = append(writable, s)
			}
		}
		if err := setRole(deviceID, role)(next); err != nil {
			return err
		}
		lost := slices.DeleteFunc(writable, func(s db.Scope) bool { return next.Perm(deviceID, s).CanWrite() })
		if len(lost) > 0 {
			return &WriteLossError{lost}
		}
		return nil
	})
}

// setRole returns the change that gives an active device another role.
func setRole(deviceID, role string) func(next *acl.ACL) error {
	return func(next *acl.ACL) error {
		d := next.Device(deviceID)
		switch {
		case d == nil:
			return ErrUnknownDevice
		case !d.Active():
			return ErrDeviceRevoked
		}
		if _, ok := next.Roles[role]; !ok {
			return fmt.Errorf("%w: %s", ErrUnknownRole, role)
		}
		d.Role = role
		if countAdmins(next) == 0 {
			return ErrLastAdmin
		}
		return nil
	}
}

// Revoke revokes a device (§17.4). cutoff is the highest accepted stream
// position per scope; if nil, it is taken from sync_streams, and every scope
// the device could write gets an entry ({0, null} if nothing was accepted).
// Every scope the device could read gets a new epoch.
//
// A scope the device could write only formerly gets no cutoff (§8.2 rule 9),
// so nothing it ever wrote there counts any more. In a scope this device has
// not read completely the cutoff may lie before changes others have applied
// (acceptedCutoff); a caller that gives the cutoff knows the position. opts
// name the scopes for which the person accepted either (AcceptLost,
// AcceptUnknown). If another one is affected, Revoke returns a
// *ChangeLossError with all of them, and no version is written.
func (c *Club) Revoke(ctx context.Context, deviceID string, cutoff map[db.Scope]acl.Cutoff, opts ...RevokeOption) (*acl.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.revoke(ctx, nil, deviceID, cutoff, newConsent(opts))
}

func (c *Club) revoke(ctx context.Context, root *identity.KeyPair, deviceID string, given map[db.Scope]acl.Cutoff, agreed revokeConsent) (*acl.Version, error) {
	// Not mutateRoot: it would outweigh a root-signed version on another
	// branch that arrives while this one is written.
	return c.mutate(ctx, root, "", nil, func(next *acl.ACL) error {
		d := next.Device(deviceID)
		switch {
		case d == nil:
			return ErrUnknownDevice
		case !d.Active():
			return ErrDeviceRevoked
		case root != nil && len(c.rootRivals(next)) > 0:
			return &ForkError{c.fork}
		}
		// Of the chain just read, which may differ from what the person saw.
		// Without a named branch next always follows its last version, also
		// during a fork (baseVersion).
		loss := ChangeLossError{Scopes: acl.FormerWrite(c.chain, deviceID)}
		cutoff := given
		if cutoff == nil {
			// next still equals the version it follows here.
			var err error
			if cutoff, loss.UnknownScopes, err = c.acceptedCutoff(ctx, next, deviceID); err != nil {
				return err
			}
		}
		if !covers(agreed.lost, loss.Scopes) || !covers(agreed.unknown, loss.Unknown) {
			return &loss
		}
		d.Status, d.RevokedIn, d.Cutoff = acl.StatusRevoked, next.Version, cutoff
		if root == nil && countAdmins(next) == 0 {
			return ErrLastAdmin
		}
		return nil
	})
}

// Recover makes this device an admin device with the recovery kit (§17.5):
// a version signed by the root key adds the device (or changes its role) to
// an admin role, and the keys it lacks are taken from the root's key files.
// The root key is wiped from memory afterwards.
//
// During an ACL fork this is also how the fork is resolved (§8.3): the new
// version continues the branch whose newest version has the hash branch
// (acl.Tip), or with "" this device's own head, and every device then follows
// it. If this device follows no branch, or its branch goes on beyond its
// head, a *ForkError lists the branches and nothing is written. Without a
// fork branch is "" or the head's hash. A version returned together with an
// error is published; Fork then says that the fork is still open.
//
// With Confirmed only the state the person saw is signed. With ResetRoles the
// same version also resets the roles, so the root key never confirms the ones
// from before. Otherwise they stay as they are, unless none grants rw on admin
// (adminRole).
func (c *Club) Recover(ctx context.Context, kitText, person, deviceName, branch string, opts ...RecoverOption) (*acl.Version, error) {
	return c.recover(ctx, kitText, person, deviceName, branch, newRecovery(opts))
}

func (c *Club) recover(ctx context.Context, kitText, person, deviceName, branch string, use *recovery) (*acl.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kit, err := c.openKit(kitText)
	if err != nil {
		return nil, err
	}
	defer kit.Wipe()
	return c.mutateRoot(ctx, kit.Root, branch, use, func(next *acl.ACL) error {
		d := next.Device(c.dev.ID)
		role := acl.RoleBoard
		if use.reset == nil {
			role = adminRole(next)
		} else if d == nil || d.Active() {
			line := c.chain
			if c.fork != nil {
				line = c.fork.Tip(*next.Prev).Line
			}
			if err := use.reset.apply(next, c.dev.ID, line); err != nil {
				return err
			}
		}
		switch {
		case d == nil:
			if err := acl.CheckNames(person, deviceName); err != nil {
				return err
			}
			next.Devices = append(next.Devices, acl.Device{
				DeviceID: c.dev.ID, SignPub: c.dev.SignPubB64(), AgeRecipient: c.dev.AgeRecipient(),
				Person: person, DeviceName: deviceName, Role: role, Status: acl.StatusActive, AddedIn: next.Version,
			})
		case !d.Active():
			return ErrDeviceRevoked
		default:
			d.Role = role
		}
		return nil
	}, func(*acl.ACL) error { return nil })
}

// RevokeWithRoot revokes a device with the recovery kit, e.g. a compromised
// admin device when no other admin device is left (§21).
//
// The revoked device can still sign a competitor of the version that revokes
// it. So a second root-signed version without changes follows: it decides
// for the revocation, whatever arrives later (§8.3, §17.4). That holds where
// the second version is in the folder or known already: whoever may delete
// files there can hide it, so the person must lose access to the folder too.
//
// A version returned together with an error is published and revokes the
// device on this device's chain. Except with only the two reports below, the
// second one is missing or, with a *ForkError, did not decide: calling
// RevokeWithRoot again adds it, for any revoked device whose revocation no
// root-signed version follows. If nothing is missing it returns
// ErrDeviceRevoked and writes nothing.
//
// It never signs while a version the root key signed on a competing branch
// is known that this device did not know before the call; then it returns a
// *ForkError. It returns one too if this device's head is not the end of a
// branch. Repeating the call decides against the other kit decision only if
// this device knew that decision before and the root key signed the
// revocation, so the caller has to show the fork first. In every other case
// Recover decides, for the branch the person names.
//
// Two reports are joined to the result: ErrCutoffRecorded for a cutoff that
// differs from the recorded one, and an *OutvotedError for a kit decision
// that arrived while a version was written and lost to it.
//
// opts are as for Revoke. Only the revocation itself needs them, not adding
// the missing second version.
func (c *Club) RevokeWithRoot(ctx context.Context, kitText, deviceID string, cutoff map[db.Scope]acl.Cutoff, opts ...RevokeOption) (*acl.Version, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kit, err := c.openKit(kitText)
	if err != nil {
		return nil, err
	}
	defer kit.Wipe()
	c.outvoted = nil
	known := map[[32]byte]bool{}
	if c.fork != nil {
		for _, t := range c.fork.Tips {
			for _, b := range t.Branch {
				known[b.Sum] = true
			}
		}
	}
	v, err := c.revoke(ctx, kit.Root, deviceID, cutoff, newConsent(opts))
	switch {
	case v == nil && (errors.Is(err, ErrDeviceRevoked) || errors.Is(err, ErrACLFork)) && c.revocationFinal(deviceID):
		err = ErrDeviceRevoked
	case errors.Is(err, ErrDeviceRevoked):
		confirm := c.confirmRevocation(deviceID, known)
		v, err = c.mutateRoot(ctx, kit.Root, "", nil, confirm, confirm)
	case err == nil:
		_, err = c.mutate(ctx, kit.Root, "", nil, c.confirmRevocation(deviceID, nil))
	}
	if v != nil && errors.Is(err, ErrDeviceRevoked) {
		err = nil // another root-signed version made it final meanwhile
	}
	if err == nil && c.fork != nil {
		err = &ForkError{c.fork}
	}
	if len(c.outvoted) > 0 {
		err = errors.Join(err, &OutvotedError{c.outvoted})
	}
	var d *acl.Device
	if head := c.head(); head != nil {
		d = head.Device(deviceID)
	}
	revoked := d != nil && !d.Active()
	if errors.Is(err, acl.ErrLostConcurrent) && !revoked {
		return nil, err // the revocation itself lost
	}
	if cutoff != nil && revoked && !maps.EqualFunc(d.Cutoff, cutoff, acl.Cutoff.Equal) {
		err = errors.Join(err, ErrCutoffRecorded)
	}
	return v, err
}

// confirmRevocation returns the change for a root-signed version that only
// confirms the revocation of a device: none. It refuses a chain that does
// not revoke the device, which the version would confirm instead, and
// returns ErrDeviceRevoked if the revocation is final already. If the root
// key signed a version on a competing branch, it returns a *ForkError,
// unless the root key signed the revocation and known, what this device knew
// of the fork before the person repeated it, holds every such version.
func (c *Club) confirmRevocation(deviceID string, known map[[32]byte]bool) func(next *acl.ACL) error {
	return func(next *acl.ACL) error {
		d := next.Device(deviceID)
		if d == nil || d.Active() {
			return acl.ErrLostConcurrent
		}
		if c.revocationFinal(deviceID) {
			return ErrDeviceRevoked
		}
		for _, r := range c.rootRivals(next) {
			if !known[r.Sum] || c.fork.Tip(*next.Prev).Line[d.RevokedIn-1].Author != acl.AuthorRoot {
				return &ForkError{c.fork}
			}
		}
		return nil
	}
}

// revocationFinal reports whether a root-signed version follows the
// revocation of a device, both before the undecided fork if there is one.
func (c *Club) revocationFinal(deviceID string) bool {
	line := c.chain
	if c.fork != nil {
		line = c.fork.Tips[0].Line[:c.fork.Version-1]
	}
	if len(line) == 0 {
		return false
	}
	d := line[len(line)-1].Device(deviceID)
	return d != nil && !d.Active() && slices.ContainsFunc(line, func(v *acl.Version) bool {
		return v.ACL.Version > d.RevokedIn && v.Author == acl.AuthorRoot
	})
}

// rootRivals returns, during a fork, the versions the root key signed that
// are not on the branch the draft next continues.
func (c *Club) rootRivals(next *acl.ACL) []*acl.Version {
	if c.fork == nil {
		return nil
	}
	var out []*acl.Version
	line := c.fork.Tip(*next.Prev).Line
	for _, t := range c.fork.Tips {
		for _, v := range t.Branch {
			if v.Author == acl.AuthorRoot && !slices.ContainsFunc(line, func(l *acl.Version) bool { return l.Sum == v.Sum }) {
				out = append(out, v)
			}
		}
	}
	return out
}

// openKit parses a recovery kit and checks it against the pinned genesis.
func (c *Club) openKit(text string) (*identity.RecoveryKit, error) {
	kit, err := identity.ParseRecoveryKit(text)
	if err != nil {
		return nil, err
	}
	if kit.ClubID != c.genesis.ClubID || kit.Root.SignPubB64() != c.genesis.RootSignPub ||
		kit.Root.AgeRecipient() != c.genesis.RootAgeRecipient {
		kit.Wipe()
		return nil, ErrKitMismatch
	}
	return kit, nil
}

// adminRole returns the role a recovering device gets: board if it still
// grants rw on admin, otherwise the first role (by id) that does. If no role
// does, board is restored with its default permissions.
func adminRole(a *acl.ACL) string {
	if a.Roles[acl.RoleBoard][db.ScopeAdmin].CanWrite() {
		return acl.RoleBoard
	}
	ids := make([]string, 0, len(a.Roles))
	for id := range a.Roles {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	for _, id := range ids {
		if a.Roles[id][db.ScopeAdmin].CanWrite() {
			return id
		}
	}
	a.Roles[acl.RoleBoard] = acl.DefaultRoles()[acl.RoleBoard]
	return acl.RoleBoard
}

// RecoverNew joins a club with the recovery kit on a device that has no club
// yet, e.g. after all admin devices were lost (§17.5 "or a new device").
// During an ACL fork branch names the branch to continue (see Recover); a new
// device follows none, so without it a *ForkError lists them and the device
// is left without a club, to be tried again. Once a version that admits this
// device is in the folder, the club is kept: RecoverNew returns it also when
// a further version to outweigh a competing branch failed (Fork is then set,
// and Recover goes on), and together with the error when an earlier attempt
// admitted the device and only the branch is missing. If it fails before
// anything was signed, the device is otherwise left without a club. What
// MakeRoom clears is then still there, unless the clearing itself succeeded
// and one of the two database steps between it and signing failed; the
// caller's backup holds the data in that case.
//
// If it fails later, or the app ends, the club stays stored without a storage
// location (RecoveryPending), as the folder may name the device already. The
// next RecoverNew goes on with it, with the same device keys: only with the
// folder of the same club (ErrOtherClub), and it does not forget the club,
// whatever fails. The caller records the storage location at the end.
func RecoverNew(ctx context.Context, conn *sql.DB, dev *identity.Device, tr transport.Transport, kitText, person, deviceName, branch string, opts ...RecoverOption) (*Club, *acl.Version, error) {
	if err := acl.CheckNames(person, deviceName); err != nil {
		return nil, nil, err
	}
	use := newRecovery(opts)
	pending, err := RecoveryPending(ctx, conn)
	if err != nil {
		return nil, nil, err
	}
	if !pending {
		if err := RequireNoClub(ctx, conn); err != nil {
			return nil, nil, err
		}
	}
	if use.room == nil {
		if err := requireEmptySyncedData(ctx, conn); err != nil {
			return nil, nil, err
		}
	}
	c := &Club{db: conn, dev: dev, tr: tr, status: StatusJoining, Now: time.Now}
	var gRaw, gSig []byte
	if pending {
		c, err = openInterrupted(ctx, conn, dev, tr)
	} else {
		c.genesis, gRaw, gSig, err = fetchGenesis(ctx, tr)
	}
	if err != nil {
		return nil, nil, err
	}
	kit, err := c.openKit(kitText)
	if err != nil {
		return nil, nil, err
	}
	kit.Wipe()
	signing := false
	use.ready = func(ctx context.Context) error {
		if use.room != nil {
			if err := use.room(ctx); err != nil {
				return err
			}
		}
		if err := requireEmptySyncedData(ctx, conn); err != nil {
			return err
		}
		// Not before clearing: that may be refused, and a device that stays as
		// it is still needs the marks to restore a backup of its former club.
		if err := forgetRestoreMarks(ctx, conn); err != nil {
			return err
		}
		signing = true
		return nil
	}
	if g := c.genesis; !pending {
		if _, err := conn.ExecContext(ctx,
			`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status)
			 VALUES (1, ?, ?, ?, ?, ?, ?, ?)`,
			g.ClubID, g.Name, g.RootSignPub, g.RootAgeRecipient, gRaw, gSig, StatusJoining); err != nil {
			return nil, nil, err
		}
	}
	v, err := c.recover(ctx, kitText, person, deviceName, branch, use)
	if v != nil {
		return c, v, nil
	}
	if !signing {
		// This attempt wrote nothing to the folder.
		if (errors.Is(err, ErrACLFork) || errors.Is(err, ErrUnknownBranch)) && use.room == nil && c.listed() {
			return c, nil, err
		}
		// Forget the club again, so that the person can check or choose again,
		// also when the request that started this is gone. Nobody knows whether
		// an interrupted attempt signed something: then its club and drafts stay.
		if !pending {
			err = errors.Join(err, c.forgetNew(context.WithoutCancel(ctx)))
		}
	}
	return nil, nil, err
}

// listed reports whether the accepted chain or a branch of the fork lists
// this device.
func (c *Club) listed() bool {
	if head := c.head(); head != nil && head.Device(c.dev.ID) != nil {
		return true
	}
	return c.fork != nil && slices.ContainsFunc(c.fork.Tips, func(t *acl.Tip) bool { return t.Device(c.dev.ID) != nil })
}
