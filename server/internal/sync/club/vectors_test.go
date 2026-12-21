package club

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Format test vectors of the invite and join files (§17.2, issue #382; join
// request v2, challenge and reveal of ADR 0006). The
// other formats are checked in package vectors; the files here are written
// by unexported encoders, so their tests live in this package. Inputs are
// literals, see testdata/README.md in package vectors.

var (
	vecInviteCreated = time.Date(2026, 10, 12, 9, 0, 0, 0, time.UTC)
	vecInviteExpires = vecInviteCreated.Add(7 * 24 * time.Hour)
)

const (
	vecInviteRole  = acl.RoleCoach
	vecJoinPerson  = "Testperson C"
	vecJoinDevName = "Tablet"
)

func vecFolder(path string) string { return "folder/" + path }

// vecClub returns a club handle on the vector folder for device dev, with a
// throwaway database, plus the verified ACL head of the folder.
func vecClub(t testing.TB, dev *identity.Device) (*Club, *acl.Version) {
	t.Helper()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "club.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	tr, err := transport.OpenLocalFolder(vectors.FolderDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tr.Close() })
	g, err := acl.ParseGenesis(vectors.Read(t, vecFolder(layout.Genesis)), vectors.Read(t, vecFolder(layout.GenesisSig)))
	if err != nil {
		t.Fatal(err)
	}
	files, err := tr.List(ctx, layout.ACLDir)
	if err != nil {
		t.Fatal(err)
	}
	byVersion := map[uint64]string{}
	for _, f := range files {
		if e, ok := layout.Parse(f.Path); ok && e.Kind == layout.KindACL {
			byVersion[e.Version] = f.Path
		}
	}
	var head *acl.Version
	for n := uint64(1); n <= uint64(len(byVersion)); n++ {
		p := byVersion[n]
		v, err := acl.Verify(g, head, vectors.Read(t, vecFolder(p)), vectors.Read(t, vecFolder(layout.SigPath(p))))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		head = v
	}
	if head == nil {
		t.Fatal("no ACL in the vector folder")
	}
	c := &Club{db: conn, dev: dev, tr: tr, genesis: g, status: StatusMember, Now: func() time.Time { return vecInviteCreated.Add(time.Hour) }}
	return c, head
}

func TestInviteCodeVector(t *testing.T) {
	id, secret := vectors.InviteID(), vectors.InviteSecret()
	code := FormatInviteCode(id, secret)
	vectors.Golden(t, "invite/code.txt", []byte(code+"\n"))

	gotID, gotSecret, err := ParseInviteCode(string(vectors.Read(t, "invite/code.txt")))
	if err != nil {
		t.Fatal(err)
	}
	if string(gotID) != string(id) || string(gotSecret) != string(secret) {
		t.Fatal("invite code reads as another invite")
	}

	// The 24-character code of the same invite as older app versions wrote
	// it (protocol before ADR 0006) is refused before anything is written.
	if _, _, err := ParseInviteCode(string(vectors.Read(t, "join-v1/invite-code.txt"))); !errors.Is(err, ErrOutdatedInviteCode) {
		t.Fatalf("v1 invite code: %v", err)
	}
}

func TestInviteMarkerVector(t *testing.T) {
	id, secret := vectors.InviteID(), vectors.InviteSecret()
	// The marker name of a v1 invite stays what older app versions wrote, so
	// an updated admin device still finds and removes it (ADR 0006,
	// section 6).
	if got := InviteMarker(1, id, secret); got != "f99099ae3959f45a11314d9acff0842be8a16c6ce444bf6386678a70814b9047" {
		t.Fatalf("v1 marker name %s", got)
	}
	path := layout.InvitePath(InviteMarker(InviteVersion, id, secret))
	vectors.Golden(t, vecFolder(path), encodeInviteMarker(vectors.ClubID, vecInviteExpires, false))
	vectors.Golden(t, "invite/marker-used.json", encodeInviteMarker(vectors.ClubID, vecInviteExpires, true))

	c, _ := vecClub(t, vectors.Device(vectors.Joiner))
	if err := checkInviteMarker(ctx, c.tr, c.genesis, id, secret, vecInviteCreated); err != nil {
		t.Fatalf("open marker: %v", err)
	}
	if err := checkInviteMarker(ctx, c.tr, c.genesis, id, secret, vecInviteExpires); !errors.Is(err, ErrInviteExpired) {
		t.Fatalf("open marker at its expiry: %v", err)
	}
	mem := transport.NewMemory()
	mem.Put(path, vectors.Read(t, "invite/marker-used.json"))
	if err := checkInviteMarker(ctx, mem, c.genesis, id, secret, vecInviteCreated); !errors.Is(err, ErrInviteUsed) {
		t.Fatalf("used marker: %v", err)
	}
}

// vecJoinNonce and vecChallengeNonce are n_N of the joining device and n_A
// of the admin device (ADR 0006, sections 3 and 4).
func vecJoinNonce() []byte      { return vectors.Bytes("join nonce", nonceSize) }
func vecChallengeNonce() []byte { return vectors.Bytes("challenge nonce", nonceSize) }

// vecInsertInvite stores the vector invite on the admin device c.
func vecInsertInvite(t testing.TB, c *Club) {
	t.Helper()
	if _, err := c.db.ExecContext(ctx,
		`INSERT INTO sync_invites (invite_id, secret, role, person, created_at, expires_at, version) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		wire.EncodeB64(vectors.InviteID()), vectors.InviteSecret(), vecInviteRole, vecJoinPerson,
		db.FormatTime(vecInviteCreated), db.FormatTime(vecInviteExpires), InviteVersion); err != nil {
		t.Fatal(err)
	}
}

func TestJoinRequestVector(t *testing.T) {
	id, secret := vectors.InviteID(), vectors.InviteSecret()
	joiner := vectors.Device(vectors.Joiner)
	nN, nA := vecJoinNonce(), vecChallengeNonce()
	commit := Commitment(nN)
	req := joinRequest{
		Type: joinType, ClubID: vectors.ClubID, InviteID: wire.EncodeB64(id), DeviceID: joiner.ID,
		SignPub: joiner.SignPubB64(), AgeRecipient: joiner.AgeRecipient(), Person: vecJoinPerson, DeviceName: vecJoinDevName,
		Commit: wire.EncodeB64(commit),
		Proof:  wire.EncodeB64(Proof(secret, id, joiner.SignPub(), commit, joiner.AgeRecipient())),
	}
	raw, err := encodeJoinRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	path := layout.RequestPath(joiner.ID)
	vectors.Golden(t, vecFolder(path), raw)
	vectors.Golden(t, vecFolder(layout.SigPath(path)), wire.Sign(joiner.Sign, raw))

	// The admin device reads the request with the invite in its database.
	c, head := vecClub(t, vectors.Device(vectors.Admin))
	vecInsertInvite(t, c)
	stored := vectors.Read(t, vecFolder(path))
	got := c.checkRequest(ctx, head, joiner.ID, stored, vectors.Read(t, vecFolder(layout.SigPath(path))))
	if got.Err != nil || got.DeviceID != joiner.ID || got.SignPub != joiner.SignPubB64() || got.AgeRecipient != joiner.AgeRecipient() ||
		got.Person != vecJoinPerson || got.DeviceName != vecJoinDevName || got.InviteID != wire.EncodeB64(id) ||
		got.Role != vecInviteRole || got.Ready || got.SafetyCode != "" || !bytes.Equal(got.commit, commit) || !bytes.Equal(got.raw, stored) {
		t.Fatalf("join request reads as %+v", got)
	}

	// Challenge (written by the admin device) and reveal (written by the
	// joining device) name the SHA-256 of the exact request bytes.
	hash := sha256.Sum256(stored)
	vectors.Golden(t, vecFolder(layout.ChallengePath(joiner.ID)), c.handBytes(challengeType, joiner.ID, hash, nA))
	vectors.Golden(t, vecFolder(layout.RevealPath(joiner.ID)), c.handBytes(revealType, joiner.ID, hash, nN))
	vectors.Golden(t, "invite/safety-code.txt", []byte(identity.SafetyCode(hash, nA, nN)+"\n"))

	gotA, ok := c.readHandFile(vectors.Read(t, vecFolder(layout.ChallengePath(joiner.ID))), challengeType, joiner.ID, hash)
	if !ok || !bytes.Equal(gotA, nA) {
		t.Fatal("challenge does not read back")
	}
	gotN, ok := c.readHandFile(vectors.Read(t, vecFolder(layout.RevealPath(joiner.ID))), revealType, joiner.ID, hash)
	if !ok || !bytes.Equal(gotN, nN) || !bytes.Equal(Commitment(gotN), got.commit) {
		t.Fatal("reveal does not read back or does not match the commitment")
	}
	if code := identity.SafetyCode(hash, gotA, gotN); code != string(vectors.Read(t, "invite/safety-code.txt")[:6]) {
		t.Fatalf("safety code %s differs from the vector", code)
	}
	// A challenge is never accepted as a reveal and the other way round.
	if _, ok := c.readHandFile(vectors.Read(t, vecFolder(layout.ChallengePath(joiner.ID))), revealType, joiner.ID, hash); ok {
		t.Fatal("challenge read as a reveal")
	}
}

// TestJoinRequestV1Vector checks that the join request older app versions
// wrote (type "ocm.join", without commitment) is refused as outdated, never
// approved (ADR 0006, section 6).
func TestJoinRequestV1Vector(t *testing.T) {
	joiner := vectors.Device(vectors.Joiner)
	c, head := vecClub(t, vectors.Device(vectors.Admin))
	vecInsertInvite(t, c)
	got := c.checkRequest(ctx, head, joiner.ID, vectors.Read(t, "join-v1/request.json"), vectors.Read(t, "join-v1/request.json.sig"))
	if !errors.Is(got.Err, ErrOutdatedRequest) || got.Ready || got.SafetyCode != "" {
		t.Fatalf("v1 request reads as %+v", got)
	}
}

func TestRejectionVector(t *testing.T) {
	joiner, admin := vectors.Device(vectors.Joiner), vectors.Device(vectors.Admin)
	inviteID := wire.EncodeB64(vectors.InviteID())
	raw, err := encodeRejection(joinRejection{
		Type: rejectionType, ClubID: vectors.ClubID, DeviceID: joiner.ID, InviteID: inviteID, By: admin.ID,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := layout.RejectionPath(joiner.ID)
	vectors.Golden(t, vecFolder(path), raw)
	vectors.Golden(t, vecFolder(layout.SigPath(path)), wire.Sign(admin.Sign, raw))

	// The joining device reads the rejection of its pending request.
	c, head := vecClub(t, joiner)
	c.status = StatusJoining
	if err := insertJoiningClub(c, inviteID); err != nil {
		t.Fatal(err)
	}
	ok, err := c.rejected(ctx, head)
	if err != nil || !ok {
		t.Fatalf("rejection not accepted: %v", err)
	}
}

func insertJoiningClub(c *Club, inviteID string) error {
	g := c.genesis
	var raw, sig []byte
	raw, err := c.tr.Get(ctx, layout.Genesis)
	if err != nil {
		return err
	}
	if sig, err = c.tr.Get(ctx, layout.GenesisSig); err != nil {
		return err
	}
	_, err = c.db.ExecContext(ctx,
		`INSERT INTO sync_club (id, club_id, name, root_sign_pub, root_age_recipient, genesis, genesis_sig, status, join_invite_id)
		 VALUES (1, ?, ?, ?, ?, ?, ?, ?, ?)`,
		g.ClubID, g.Name, g.RootSignPub, g.RootAgeRecipient, raw, sig, StatusJoining, sql.NullString{String: inviteID, Valid: true})
	return err
}
