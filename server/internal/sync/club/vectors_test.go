package club

import (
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

// Format test vectors of the invite and join files (§17.2, issue #382). The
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
}

func TestInviteMarkerVector(t *testing.T) {
	id, secret := vectors.InviteID(), vectors.InviteSecret()
	path := layout.InvitePath(InviteMarker(id, secret))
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

func TestJoinRequestVector(t *testing.T) {
	id, secret := vectors.InviteID(), vectors.InviteSecret()
	joiner := vectors.Device(vectors.Joiner)
	req := joinRequest{
		Type: joinType, ClubID: vectors.ClubID, InviteID: wire.EncodeB64(id), DeviceID: joiner.ID,
		SignPub: joiner.SignPubB64(), AgeRecipient: joiner.AgeRecipient(), Person: vecJoinPerson, DeviceName: vecJoinDevName,
		Proof: wire.EncodeB64(Proof(secret, id, joiner.SignPub(), joiner.AgeRecipient())),
	}
	raw, err := encodeJoinRequest(req)
	if err != nil {
		t.Fatal(err)
	}
	path := layout.RequestPath(joiner.ID)
	vectors.Golden(t, vecFolder(path), raw)
	vectors.Golden(t, vecFolder(layout.SigPath(path)), wire.Sign(joiner.Sign, raw))
	vectors.Golden(t, "invite/safety-code.txt", []byte(identity.SafetyCode(joiner.SignPub(), joiner.AgeRecipient())+"\n"))

	// The admin device reads the request with the invite in its database.
	c, head := vecClub(t, vectors.Device(vectors.Admin))
	if _, err := c.db.ExecContext(ctx,
		`INSERT INTO sync_invites (invite_id, secret, role, person, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		wire.EncodeB64(id), secret, vecInviteRole, vecJoinPerson, db.FormatTime(vecInviteCreated), db.FormatTime(vecInviteExpires)); err != nil {
		t.Fatal(err)
	}
	got := c.checkRequest(ctx, head, joiner.ID, vectors.Read(t, vecFolder(path)), vectors.Read(t, vecFolder(layout.SigPath(path))))
	want := JoinRequest{
		DeviceID: joiner.ID, SignPub: joiner.SignPubB64(), AgeRecipient: joiner.AgeRecipient(), Person: vecJoinPerson,
		DeviceName: vecJoinDevName, InviteID: wire.EncodeB64(id), Role: vecInviteRole,
		SafetyCode: string(vectors.Read(t, "invite/safety-code.txt")[:6]),
	}
	if got != want {
		t.Fatalf("join request reads as %+v, want %+v", got, want)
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
