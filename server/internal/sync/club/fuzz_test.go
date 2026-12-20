package club

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Fuzz targets of the invite code and the join request (issue #383), as of
// protocol version 1. Without -fuzz, go test runs only the seeds; to fuzz one
// target:
//
//	go test ./internal/sync/club/ -run NONE -fuzz FuzzJoinRequest -fuzztime 1m

func FuzzParseInviteCode(f *testing.F) {
	f.Add(strings.TrimSpace(string(vectors.Read(f, "invite/code.txt"))))
	f.Add(FormatInviteCode(make([]byte, inviteIDSize), make([]byte, inviteSecretSize)))
	f.Add("abcd efgh\nijkl-mnop qrst-uvwx")
	f.Add("AAAA-AAAA-AAAA-AAAA-AAAA-AAA1")
	f.Add("")
	f.Fuzz(func(t *testing.T, code string) {
		id, secret, err := ParseInviteCode(code)
		if err != nil {
			return
		}
		if len(id) != inviteIDSize || len(secret) != inviteSecretSize {
			t.Fatalf("ParseInviteCode(%q) returned %d and %d bytes", code, len(id), len(secret))
		}
		canon := FormatInviteCode(id, secret)
		id2, secret2, err := ParseInviteCode(canon)
		if err != nil || !bytes.Equal(id, id2) || !bytes.Equal(secret, secret2) {
			t.Fatalf("code %q, written again as %q, does not read back (%v)", code, canon, err)
		}
	})
}

// FuzzJoinRequest feeds arbitrary join requests of the joining device of the
// vectors, signed with its key, to the admin's check. An accepted request
// describes exactly the device that signed it and the invite it proves.
func FuzzJoinRequest(f *testing.F) {
	joiner := vectors.Device(vectors.Joiner)
	path := layout.RequestPath(joiner.ID)
	f.Add(vectors.Read(f, "folder/"+path))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"type":"ocm.join"}`))

	c, head := vecClub(f, vectors.Device(vectors.Admin))
	id := vectors.InviteID()
	if _, err := c.db.ExecContext(ctx,
		`INSERT INTO sync_invites (invite_id, secret, role, person, created_at, expires_at) VALUES (?, ?, ?, ?, ?, ?)`,
		wire.EncodeB64(id), vectors.InviteSecret(), vecInviteRole, vecJoinPerson,
		db.FormatTime(vecInviteCreated), db.FormatTime(vecInviteExpires)); err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		got := c.checkRequest(ctx, head, joiner.ID, raw, wire.Sign(joiner.Sign, raw))
		if got.Err != nil {
			return
		}
		want := JoinRequest{
			DeviceID: joiner.ID, SignPub: joiner.SignPubB64(), AgeRecipient: joiner.AgeRecipient(),
			Person: got.Person, DeviceName: got.DeviceName, InviteID: wire.EncodeB64(id), Role: vecInviteRole,
			SafetyCode: identity.SafetyCode(joiner.SignPub(), joiner.AgeRecipient()),
		}
		if got != want {
			t.Fatalf("request %q reads as %+v, want %+v", raw, got, want)
		}
		if other := c.checkRequest(ctx, head, joiner.ID, raw, raw); other.Err == nil {
			t.Fatal("request accepted with a wrong signature")
		}
	})
}
