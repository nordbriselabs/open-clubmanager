// Package clubtest helps tests let a device join a club now that a joining
// device needs an enrollment checkpoint (ADR 0005). It writes checkpoints
// whose content a test chooses, built with the encoding functions of package
// checkpoint; the app writes them with engine.Engine.Approve. It is for
// tests only.
package clubtest

import (
	"context"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// CreatedHLC is the created_hlc of the checkpoints written here.
const CreatedHLC = "0000019a1b2c-0005"

// Checkpoint returns the honest checkpoint content for deviceID from the
// admin's current head: its ACL version and hash, and every scope the
// device can read there with kind "streams" and no floors.
func Checkpoint(admin *club.Club, deviceID string, requestHash [32]byte) (*checkpoint.Checkpoint, error) {
	head := admin.Head()
	if head == nil || head.Device(deviceID) == nil {
		return nil, fmt.Errorf("clubtest: device %s is not in the admin's ACL", deviceID)
	}
	nonce, err := checkpoint.NewNonce()
	if err != nil {
		return nil, err
	}
	g := admin.Genesis()
	c := &checkpoint.Checkpoint{
		ClubID: g.ClubID, RootSignPub: g.RootPub(), DeviceID: deviceID, RequestHash: requestHash,
		Author: admin.Device().ID, CreatedHLC: CreatedHLC, Nonce: nonce,
		ACL:    checkpoint.ACLRef{Version: head.ACL.Version, Hash: head.Sum},
		Scopes: map[db.Scope]checkpoint.Scope{},
	}
	for _, s := range db.Scopes {
		if head.Perm(deviceID, s).CanRead() {
			c.Scopes[s] = checkpoint.Scope{Kind: checkpoint.KindStreams, Frontiers: map[string]checkpoint.Floor{}}
		}
	}
	return c, nil
}

// Write signs c with the admin's key, encrypts it to the device's
// age_recipient in the admin's head and creates it under a new checkpoint
// id. It returns the confirmation code.
func Write(ctx context.Context, admin *club.Club, tr transport.Transport, c *checkpoint.Checkpoint) (string, error) {
	d := admin.Head().Device(c.DeviceID)
	if d == nil {
		return "", errors.New("clubtest: device not in the admin's ACL")
	}
	plain, err := checkpoint.Sign(c, admin.Device().Sign)
	if err != nil {
		return "", err
	}
	ct, err := checkpoint.Encrypt(plain, d.AgeRecipient)
	if err != nil {
		return "", err
	}
	id, err := checkpoint.NewID()
	if err != nil {
		return "", err
	}
	if err := tr.Create(ctx, layout.CheckpointPath(c.DeviceID, id), ct); err != nil {
		return "", err
	}
	return checkpoint.Code(plain), nil
}

// Exchange runs the safety code exchange of ADR 0006 between admin and the
// joining device: the admin pins the request and writes its challenge, the
// joiner fixes the challenge and writes its reveal, the admin verifies the
// reveal. It returns the safety code the joiner shows.
func Exchange(ctx context.Context, admin, joiner *club.Club) (string, error) {
	if _, err := admin.JoinRequests(ctx); err != nil {
		return "", err
	}
	if _, err := joiner.Refresh(ctx); err != nil {
		return "", err
	}
	if _, err := admin.JoinRequests(ctx); err != nil {
		return "", err
	}
	st, err := joiner.JoinState(ctx)
	if err != nil {
		return "", err
	}
	if st.Code == "" {
		return "", fmt.Errorf("clubtest: no safety code after the exchange: %+v", st)
	}
	return st.Code, nil
}

// Approve approves the join request of deviceID on admin with the safety
// code the joining device shows and writes its checkpoint with the pinned
// request hash that Approve returns, as the app does: never a
// hash read from the folder. It returns the confirmation code.
func Approve(ctx context.Context, admin *club.Club, tr transport.Transport, deviceID, safetyCode string) (string, error) {
	ap, err := admin.Approve(ctx, deviceID, safetyCode)
	if err != nil {
		return "", err
	}
	c, err := Checkpoint(admin, deviceID, ap.RequestHash)
	if err != nil {
		return "", err
	}
	return Write(ctx, admin, tr, c)
}

// LowerRole gives deviceID another role without the check of Club.ChangeRole,
// as earlier app versions did when the device lost rw (issue #550): a version
// signed by admin, with a new epoch for every scope a device can no longer
// read. Clubs have such versions in their chains, and every device goes on
// accepting them. The device may not gain read access.
func LowerRole(ctx context.Context, admin *club.Club, tr transport.Transport, deviceID, role string) (*acl.Version, error) {
	if _, err := admin.Refresh(ctx); err != nil {
		return nil, err
	}
	head := admin.Head()
	last, err := hlc.Parse(head.CreatedHLC)
	if err != nil {
		return nil, err
	}
	next := head.Next(admin.Device().ID, hlc.Timestamp{MS: last.MS + 1})
	next.Device(deviceID).Role = role
	for _, s := range db.Scopes {
		before, after := head.Perm(deviceID, s), next.Perm(deviceID, s)
		if after.CanRead() && !before.CanRead() {
			return nil, fmt.Errorf("clubtest: role %s adds read on %s", role, s)
		}
		if after.CanRead() || !before.CanRead() {
			continue
		}
		k, err := keys.New()
		if err != nil {
			return nil, err
		}
		next.Epochs[s]++
		next.KeyChecks[s] = append(next.KeyChecks[s], keys.Check(s, next.Epochs[s], k))
		recipients := map[string]string{layout.RootRecipient: admin.Genesis().RootAgeRecipient}
		for _, id := range next.Readers(s) {
			recipients[id] = next.Device(id).AgeRecipient
		}
		for id, r := range recipients {
			w, err := keys.Wrap(k, r)
			if err != nil {
				return nil, err
			}
			if err := tr.Create(ctx, layout.KeyPath(s, next.Epochs[s], id), w); err != nil {
				return nil, err
			}
		}
	}
	return publish(ctx, admin, tr, head, next)
}

// RaiseRole gives deviceID a role with more rights as app versions from before
// ADR 0011 did: the device gets the keys of the scopes it can now read, but no
// scope gets a new epoch. Clubs have such versions in their chains, and an
// admin device that is not updated goes on writing them. The device may not
// lose read access.
func RaiseRole(ctx context.Context, admin *club.Club, tr transport.Transport, deviceID, role string) (*acl.Version, error) {
	if _, err := admin.Refresh(ctx); err != nil {
		return nil, err
	}
	head := admin.Head()
	last, err := hlc.Parse(head.CreatedHLC)
	if err != nil {
		return nil, err
	}
	next := head.Next(admin.Device().ID, hlc.Timestamp{MS: last.MS + 1})
	next.Device(deviceID).Role = role
	for _, s := range db.Scopes {
		before, after := head.Perm(deviceID, s), next.Perm(deviceID, s)
		if before.CanRead() && !after.CanRead() {
			return nil, fmt.Errorf("clubtest: role %s removes read on %s", role, s)
		}
		if before.CanRead() || !after.CanRead() {
			continue
		}
		for e := uint64(1); e <= head.Epochs[s]; e++ {
			k, err := admin.ScopeKey(ctx, s, e)
			if err != nil {
				return nil, err
			}
			w, err := keys.Wrap(k, next.Device(deviceID).AgeRecipient)
			if err != nil {
				return nil, err
			}
			if err := tr.Create(ctx, layout.KeyPath(s, e, deviceID), w); err != nil && !errors.Is(err, transport.ErrExists) {
				return nil, err
			}
		}
	}
	return publish(ctx, admin, tr, head, next)
}

// AddRole adds a role no device has yet with permissions the app does not
// offer, but which every device accepts.
func AddRole(ctx context.Context, admin *club.Club, tr transport.Transport, id string, r acl.Role) (*acl.Version, error) {
	if _, err := admin.Refresh(ctx); err != nil {
		return nil, err
	}
	head := admin.Head()
	if _, ok := head.Roles[id]; ok {
		return nil, fmt.Errorf("clubtest: there is a role %s", id)
	}
	last, err := hlc.Parse(head.CreatedHLC)
	if err != nil {
		return nil, err
	}
	next := head.Next(admin.Device().ID, hlc.Timestamp{MS: last.MS + 1})
	next.Roles[id] = r
	return publish(ctx, admin, tr, head, next)
}

// publish signs next as the version after head with the admin's key and lets
// the admin follow it.
func publish(ctx context.Context, admin *club.Club, tr transport.Transport, head *acl.Version, next *acl.ACL) (*acl.Version, error) {
	raw, sig, err := acl.Sign(next, admin.Device().Sign)
	if err != nil {
		return nil, err
	}
	v, err := acl.Verify(admin.Genesis(), head, raw, sig)
	if err != nil {
		return nil, err
	}
	if err := tr.Create(ctx, layout.SigPath(v.Path()), sig); err != nil {
		return nil, err
	}
	if err := tr.Create(ctx, v.Path(), raw); err != nil {
		return nil, err
	}
	if _, err := admin.Refresh(ctx); err != nil {
		return nil, err
	}
	if admin.Head().Sum != v.Sum {
		return nil, errors.New("clubtest: the admin does not follow the new version")
	}
	return v, nil
}

// Complete finishes the join of an approved device: it refreshes, fixes the
// checkpoint file, types the code and refreshes again, so the device holds
// its scope keys.
func Complete(ctx context.Context, joiner *club.Club, code string) (*club.RefreshResult, error) {
	if _, err := joiner.Refresh(ctx); err != nil {
		return nil, err
	}
	st, err := joiner.JoinStep(ctx)
	if err != nil {
		return nil, err
	}
	if st.State != club.CheckpointFixed {
		return nil, fmt.Errorf("clubtest: checkpoint not fixed: %+v", st)
	}
	st, err = joiner.EnterCheckpointCode(ctx, code)
	if err != nil {
		return nil, err
	}
	if st.State != club.CheckpointPinned {
		return nil, fmt.Errorf("clubtest: checkpoint not pinned: %+v", st)
	}
	return joiner.Refresh(ctx)
}
