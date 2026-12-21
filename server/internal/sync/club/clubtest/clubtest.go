// Package clubtest helps tests let a device join a club now that a joining
// device needs an enrollment checkpoint (ADR 0005). It writes the
// checkpoint an approving admin device writes, built with the encoding
// functions of package checkpoint, until the admin side (#379) exists. It
// is for tests only.
package clubtest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
)

// CreatedHLC is the created_hlc of the checkpoints written here.
const CreatedHLC = "0000019a1b2c-0005"

// RequestHash returns the SHA-256 of the exact join request bytes of a
// device, as the admin reads them before approving.
func RequestHash(ctx context.Context, tr transport.Transport, deviceID string) ([32]byte, error) {
	raw, err := tr.Get(ctx, layout.RequestPath(deviceID))
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(raw), nil
}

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
// code the joining device shows and writes its checkpoint. It returns the
// confirmation code.
func Approve(ctx context.Context, admin *club.Club, tr transport.Transport, deviceID, safetyCode string) (string, error) {
	h, err := RequestHash(ctx, tr, deviceID)
	if err != nil {
		return "", fmt.Errorf("clubtest: read request: %w", err)
	}
	if _, err := admin.Approve(ctx, deviceID, safetyCode); err != nil {
		return "", err
	}
	c, err := Checkpoint(admin, deviceID, h)
	if err != nil {
		return "", err
	}
	return Write(ctx, admin, tr, c)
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
