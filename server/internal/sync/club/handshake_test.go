package club

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Tests for the safety code with commitment and admin challenge (ADR 0006).

func seqBytes(n int, start byte) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = start + byte(i)
	}
	return b
}

// TestJoinVectors checks commitment, proof, marker and invite code against
// values computed independently with Node.js crypto from the formulas of
// ADR 0006 section 2.
func TestJoinVectors(t *testing.T) {
	nN := seqBytes(32, 0x40)
	commit := Commitment(nN)
	if got := hex.EncodeToString(commit); got != "3e87d1b7d80b487e2e09d7692b4329e08d2c39bab14e8942cbd9f6aa837f6797" {
		t.Errorf("commitment %s", got)
	}
	seed := seqBytes(32, 0)
	pub := ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)
	id, secret := seqBytes(5, 1), seqBytes(10, 0xa0)
	if got := hex.EncodeToString(Proof(secret, id, pub, commit, "age1test")); got != "1b6cd8c1134bce0d22cbd260ff6f04bb25fbf78e87fee054a741183f659a2cec" {
		t.Errorf("proof %s", got)
	}
	if got := InviteMarker(InviteVersion, id, secret); got != "6b1db02094ee416fca8679dcf1542ed66f611468a713eb61afcdb85d7f5f9cbd" {
		t.Errorf("marker %s", got)
	}
	code := FormatInviteCode(id, secret)
	if code != "AIAQ-EAYE-AWQK-DIVD-USS2-NJ5I-VE" {
		t.Errorf("invite code %s", code)
	}
	gotID, gotSecret, err := ParseInviteCode(code)
	if err != nil || !bytes.Equal(gotID, id) || !bytes.Equal(gotSecret, secret) {
		t.Errorf("parse: %x %x %v", gotID, gotSecret, err)
	}
}

func TestParseInviteCodeVersions(t *testing.T) {
	code := FormatInviteCode(seqBytes(5, 1), seqBytes(10, 0xa0))
	v1 := inviteEncoding.EncodeToString(append(seqBytes(5, 1), seqBytes(10, 0xa0)...))
	newer := inviteEncoding.EncodeToString(append([]byte{3}, append(seqBytes(5, 1), seqBytes(10, 0xa0)...)...))
	cases := map[string]error{
		code:                            nil,
		strings.ToLower(code):           nil,
		v1:                              ErrOutdatedInviteCode,
		v1[:4] + "-" + v1[4:]:           ErrOutdatedInviteCode,
		newer:                           ErrNewerInviteCode,
		code[:len(code)-1] + "F":        ErrBadInviteCode, // padding bits set: not canonical
		code[:len(code)-1] + "1":        ErrBadInviteCode,
		"AAAA-BBBB-CCCC-DDDD-EEEE":      ErrBadInviteCode,
		"1AAA-BBBB-CCCC-DDDD-EEEE-FFFF": ErrBadInviteCode,
	}
	for in, want := range cases {
		_, _, err := ParseInviteCode(in)
		if !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("ParseInviteCode(%q) = %v, want %v", in, err, want)
		}
	}
}

// A v1 code of an older admin app is refused before anything is written.
func TestJoinRefusesOldInviteCode(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	v1 := inviteEncoding.EncodeToString(append(seqBytes(5, 1), seqBytes(10, 0xa0)...))
	if _, err := Join(ctx, b.conn, b.dev, mem, v1, "B", "PC"); !errors.Is(err, ErrOutdatedInviteCode) {
		t.Fatalf("join with a v1 code: %v", err)
	}
	if b.inClub() {
		t.Error("refused join left club state")
	}
	if files, _ := mem.List(ctx, layout.RequestsDir); len(files) != 0 {
		t.Errorf("refused join wrote %v", files)
	}
}

func TestSafetyCodeExchange(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))

	// Before the challenge: b waits and writes no reveal; the admin has
	// nothing to compare.
	b.refresh()
	if st := b.joinState(); !st.Waiting || st.Code != "" || st.ChallengeFixed {
		t.Fatalf("b before the challenge: %+v", st)
	}
	if exists(t, mem, layout.RevealPath(b.dev.ID)) {
		t.Fatal("reveal written before the challenge")
	}
	// The admin pins on refresh and writes the challenge.
	if r := a.request(b); r.Err != nil || r.Ready || r.SafetyCode != "" {
		t.Fatalf("after pinning: %+v", r)
	}
	if !exists(t, mem, layout.ChallengePath(b.dev.ID)) {
		t.Fatal("no challenge after pinning")
	}
	if _, err := a.club.Approve(ctx, b.dev.ID, "123456"); !errors.Is(err, ErrRevealPending) {
		t.Fatalf("approve before the reveal: %v", err)
	}
	// b fixes the challenge, reveals and shows the code.
	b.refresh()
	st := b.joinState()
	if st.Waiting || !st.ChallengeFixed || len(st.Code) != 6 {
		t.Fatalf("b after the challenge: %+v", st)
	}
	if !exists(t, mem, layout.RevealPath(b.dev.ID)) {
		t.Fatal("no reveal")
	}
	// The admin verifies the reveal; both sides now show the same code.
	r := a.request(b)
	if r.Err != nil || !r.Ready || r.SafetyCode != st.Code {
		t.Fatalf("admin %+v, b %s", r, st.Code)
	}

	// Wrong codes count; the code of a pinned request never changes.
	wrong := "000000"
	if st.Code == wrong {
		wrong = "111111"
	}
	for i := 1; i < MaxApproveAttempts; i++ {
		if _, err := a.club.Approve(ctx, b.dev.ID, wrong); !errors.Is(err, ErrWrongSafetyCode) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
		if got := a.request(b).SafetyCode; got != st.Code {
			t.Fatalf("code changed to %s", got)
		}
	}
	ap, err := a.club.Approve(ctx, b.dev.ID, st.Code)
	if err != nil {
		t.Fatal(err)
	}
	reqHash := ap.RequestHash
	for _, p := range []string{layout.RequestPath(b.dev.ID), layout.ChallengePath(b.dev.ID), layout.RevealPath(b.dev.ID)} {
		if exists(t, mem, p) {
			t.Errorf("%s left after approval", p)
		}
	}
	if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 0 {
		t.Errorf("%d pins left after approval", n)
	}

	// Once it finds itself in the ACL, the new device cleans up a reveal and
	// request the sync program delivered late, and stops republishing. It
	// stays joining until it pinned its enrollment checkpoint (ADR 0005).
	raw := b.club.handBytes(revealType, b.dev.ID, [32]byte{}, make([]byte, nonceSize))
	mem.Put(layout.RevealPath(b.dev.ID), raw)
	mem.Put(layout.RequestPath(b.dev.ID), []byte("{}"))
	b.refresh()
	if b.club.Head().Device(b.dev.ID) == nil || exists(t, mem, layout.RevealPath(b.dev.ID)) || exists(t, mem, layout.RequestPath(b.dev.ID)) {
		t.Fatalf("admitted b: status %s, files left", b.club.Status())
	}
	b.refresh()
	if exists(t, mem, layout.RevealPath(b.dev.ID)) {
		t.Fatal("admitted device republished its reveal")
	}
	// n_N and the challenge are forgotten; the request hash stays for the
	// checkpoint's request_hash (ADR 0005, section 5, check 2).
	if n := queryInt(t, b.conn, `SELECT COUNT(*) FROM sync_club WHERE join_nonce IS NOT NULL OR join_challenge IS NOT NULL OR join_reveal_written != 0`); n != 0 {
		t.Error("handshake state kept after admission")
	}
	if got := storedRequestHash(t, b); string(got) != string(reqHash[:]) {
		t.Errorf("request hash after admission %x, want %x", got, reqHash)
	}
	if st := b.joinState(); st.Outdated || st.Code != "" || !st.Waiting {
		t.Errorf("join state while the checkpoint is pending: %+v", st)
	}
	b.complete(a.writeCheckpoint(a.honestCheckpoint(b, reqHash)))
	if b.club.Status() != StatusMember {
		t.Fatalf("b after the checkpoint: %s", b.club.Status())
	}
}

func TestTooManyWrongSafetyCodes(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	code := a.exchange(b)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}
	for i := 1; i < MaxApproveAttempts; i++ {
		if _, err := a.club.Approve(ctx, b.dev.ID, wrong); !errors.Is(err, ErrWrongSafetyCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := a.club.Approve(ctx, b.dev.ID, wrong); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("last attempt: %v", err)
	}
	if _, err := a.club.Approve(ctx, b.dev.ID, code); !errors.Is(err, ErrNoRequest) {
		t.Fatalf("approve after rejection: %v", err)
	}
	// The rejected device leaves and deletes its files.
	if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinRejected) {
		t.Fatalf("b: %v", err)
	}
	for _, p := range []string{layout.RequestPath(b.dev.ID), layout.ChallengePath(b.dev.ID), layout.RevealPath(b.dev.ID)} {
		if exists(t, mem, p) {
			t.Errorf("%s left after rejection", p)
		}
	}
}

// After a valid rejection the new device deletes a reveal the sync program
// delivered late, and its leftover request.
func TestRejectedDeviceRemovesReveal(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	a.exchange(b)
	reveal, _ := mem.Get(ctx, layout.RevealPath(b.dev.ID))
	if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.RevealPath(b.dev.ID), reveal)
	if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinRejected) {
		t.Fatalf("b: %v", err)
	}
	if exists(t, mem, layout.RevealPath(b.dev.ID)) || exists(t, mem, layout.RequestPath(b.dev.ID)) {
		t.Fatal("rejected device left its reveal or request")
	}
}

// putRequest writes a join request of dev for the invite code, signed by
// dev, with the given commitment. Used for attackers and malformed requests.
func putRequest(t *testing.T, mem *transport.Memory, g *acl.Genesis, n *node, code string, commit []byte) []byte {
	t.Helper()
	return putRequestAs(t, mem, g, n, code, commit, wire.EncodeB64(commit), "Person b")
}

// putRequestAs is putRequest with the commit field written as commitField
// (for encodings of commit other than the canonical one) and the person.
func putRequestAs(t *testing.T, mem *transport.Memory, g *acl.Genesis, n *node, code string, commit []byte, commitField, person string) []byte {
	t.Helper()
	id, secret, err := ParseInviteCode(code)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.MarshalIndent(joinRequest{
		Type: joinType, ClubID: g.ClubID, InviteID: wire.EncodeB64(id), DeviceID: n.dev.ID,
		SignPub: n.dev.SignPubB64(), AgeRecipient: n.dev.AgeRecipient(), Person: person, DeviceName: "Laptop",
		Commit: commitField, Proof: wire.EncodeB64(Proof(secret, id, n.dev.SignPub(), commit, n.dev.AgeRecipient())),
	}, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.SigPath(layout.RequestPath(n.dev.ID)), wire.Sign(n.dev.Sign, raw))
	mem.Put(layout.RequestPath(n.dev.ID), raw)
	return raw
}

// handFor builds a challenge or reveal for n's request in the folder.
func handFor(t *testing.T, mem *transport.Memory, c *Club, typ string, n *node, nonce string) []byte {
	t.Helper()
	req, err := mem.Get(ctx, layout.RequestPath(n.dev.ID))
	if err != nil {
		t.Fatal(err)
	}
	return handForRequest(c, typ, n, req, nonce)
}

// handForRequest builds a challenge or reveal for the request bytes req.
func handForRequest(c *Club, typ string, n *node, req []byte, nonce string) []byte {
	raw, _ := json.MarshalIndent(handFile{
		Type: typ, ClubID: c.Genesis().ClubID, DeviceID: n.dev.ID, RequestHash: wire.Hash(req), Nonce: nonce,
	}, "", "  ")
	return raw
}

// nonCanonical returns enc (b64 of 32 bytes) with one of the two unused
// low bits of its last character set: it decodes leniently to the same
// bytes but is not the canonical encoding.
func nonCanonical(enc string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
	i := strings.IndexByte(alphabet, enc[len(enc)-1])
	return enc[:len(enc)-1] + string(alphabet[i|1])
}

// joinNonce returns the secret n_N the joining node n stored.
func joinNonce(t *testing.T, n *node) []byte {
	t.Helper()
	var nN []byte
	if err := n.conn.QueryRow(`SELECT join_nonce FROM sync_club WHERE id = 1`).Scan(&nN); err != nil || len(nN) != nonceSize {
		t.Fatalf("join nonce: %x, %v", nN, err)
	}
	return nN
}

// withNewline returns enc with a line break in the middle: the b64 decoder
// skips it, but it is not the canonical encoding.
func withNewline(enc string) string {
	return enc[:len(enc)/2] + "\n" + enc[len(enc)/2:]
}

// Attacker m holds the invite code and the folder: it replaces the honest
// request of b with its own before the admin pins, and gives b a challenge
// of its choice. The codes of admin and b are independent: the comparison
// fails and nothing is approved.
func TestReplacedRequestGivesOtherCode(t *testing.T) {
	mem := transport.NewMemory()
	a, b, m := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "m", mem)
	a.create("TSV").Wipe()
	code := a.invite(acl.RoleCoach)
	b.join(code)
	bReq, err := mem.Get(ctx, layout.RequestPath(b.dev.ID))
	if err != nil {
		t.Fatal(err)
	}

	// m deletes b's request and writes its own with the stolen code.
	mem.Delete(ctx, layout.RequestPath(b.dev.ID))
	mem.Delete(ctx, layout.SigPath(layout.RequestPath(b.dev.ID)))
	nM := seqBytes(32, 9)
	putRequest(t, mem, a.club.Genesis(), m, code, Commitment(nM))
	if r := a.request(m); r.Err != nil {
		t.Fatalf("m's request: %v", r.Err)
	}
	// m answers the admin's challenge for its own request.
	ch, err := mem.Get(ctx, layout.ChallengePath(m.dev.ID))
	if err != nil {
		t.Fatal(err)
	}
	var f handFile
	if err := json.Unmarshal(ch, &f); err != nil {
		t.Fatal(err)
	}
	mem.Put(layout.RevealPath(m.dev.ID), handFor(t, mem, a.club, revealType, m, wire.EncodeB64(nM)))
	admin := a.request(m)
	if !admin.Ready {
		t.Fatalf("m's reveal not accepted: %+v", admin)
	}

	// m writes a challenge for b's request, reusing the admin's n_A. b fixes
	// it and shows a code that depends on its secret n_N.
	mem.Put(layout.ChallengePath(b.dev.ID), handForRequest(a.club, challengeType, b, bReq, f.Nonce))
	b.refresh()
	shown := b.joinState().Code
	if shown == "" {
		t.Fatal("b shows no code")
	}
	if shown == admin.SafetyCode {
		t.Fatal("b shows the admin's code for m's request")
	}
	if _, err := a.club.Approve(ctx, m.dev.ID, shown); !errors.Is(err, ErrWrongSafetyCode) {
		t.Fatalf("approve m with b's code: %v", err)
	}
}

// After pinning, the pinned request of b in the folder is replaced by
// another version signed with b's key, for the same device_id and invite
// (another person and commitment). Approval with the code of the pinned
// request fails and nothing enters the ACL (ADR 0006, section 3).
func TestPinnedRequestReplacedBySameDevice(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	code := a.invite(acl.RoleCoach)
	b.join(code)
	shown := a.exchange(b)
	if shown == "" {
		t.Fatal("no code after the exchange")
	}
	version := a.club.Head().ACL.Version

	putRequestAs(t, mem, a.club.Genesis(), b, code, seqBytes(32, 5), wire.EncodeB64(seqBytes(32, 5)), "Person x")
	// A second request for the pinned invite: contested (ADR 0006, §4).
	if r := a.request(b); !errors.Is(r.Err, ErrContested) || r.Ready {
		t.Fatalf("admin accepts the replaced request: %+v", r)
	}
	if _, err := a.club.Approve(ctx, b.dev.ID, shown); !errors.Is(err, ErrContested) {
		t.Fatalf("approve the replaced request: %v", err)
	}
	if a.club.Head().Device(b.dev.ID) != nil || a.club.Head().ACL.Version != version {
		t.Fatal("replaced request entered the ACL")
	}
}

func TestForgedChallenge(t *testing.T) {
	t.Run("before the admin", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		mem.Put(layout.ChallengePath(b.dev.ID), handFor(t, mem, a.club, challengeType, b, wire.EncodeB64(seqBytes(32, 7))))
		b.refresh()
		if b.joinState().Code == "" {
			t.Fatal("b did not fix the forged challenge")
		}
		// The admin finds a challenge it did not write: blocked for good.
		if r := a.request(b); !errors.Is(r.Err, ErrForeignFile) {
			t.Fatalf("admin: %+v", r)
		}
		mem.Delete(ctx, layout.ChallengePath(b.dev.ID))
		if r := a.request(b); !errors.Is(r.Err, ErrForeignFile) {
			t.Fatalf("admin after the file vanished: %+v", r)
		}
		if _, err := a.club.Approve(ctx, b.dev.ID, b.joinState().Code); !errors.Is(err, ErrForeignFile) {
			t.Fatalf("approve: %v", err)
		}
	})

	t.Run("swapped after the admin wrote it", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		a.requests()
		mem.Put(layout.ChallengePath(b.dev.ID), handFor(t, mem, a.club, challengeType, b, wire.EncodeB64(seqBytes(32, 7))))
		b.refresh()
		if r := a.request(b); !errors.Is(r.Err, ErrForeignFile) || r.Ready {
			t.Fatalf("admin: %+v", r)
		}
	})

	t.Run("second challenge after the first was fixed", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		code := a.exchange(b)
		mem.Put(layout.ChallengePath(b.dev.ID), handFor(t, mem, a.club, challengeType, b, wire.EncodeB64(seqBytes(32, 7))))
		b.refresh()
		if st := b.joinState(); st.Code != code || !st.Warning {
			t.Fatalf("b after a second challenge: %+v (code was %s)", st, code)
		}
	})

	t.Run("challenge for another request", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		raw := handFor(t, mem, a.club, challengeType, b, wire.EncodeB64(seqBytes(32, 7)))
		mem.Put(layout.ChallengePath(b.dev.ID), bytes.Replace(raw, []byte(`"request_hash": "sha256:`), []byte(`"request_hash": "sha256:A`), 1))
		if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinForeignChallenge) {
			t.Fatalf("refresh: %v", err)
		}
		if b.inClub() || exists(t, mem, layout.RequestPath(b.dev.ID)) || exists(t, mem, layout.ChallengePath(b.dev.ID)) {
			t.Fatal("failed join left state or files")
		}
	})

	t.Run("challenge nonce not canonical b64 of 32 bytes", func(t *testing.T) {
		for _, nonce := range []string{
			wire.EncodeB64(seqBytes(31, 7)), wire.EncodeB64(seqBytes(33, 7)),
			wire.EncodeB64(seqBytes(32, 7)) + "=", nonCanonical(wire.EncodeB64(seqBytes(32, 7))), "",
			withNewline(wire.EncodeB64(seqBytes(32, 7))), wire.EncodeB64(seqBytes(32, 7)) + "\r\n",
		} {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			b.join(a.invite(acl.RoleCoach))
			mem.Put(layout.ChallengePath(b.dev.ID), handFor(t, mem, a.club, challengeType, b, nonce))
			if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinForeignChallenge) {
				t.Fatalf("nonce %q: %v", nonce, err)
			}
		}
	})

	t.Run("incomplete challenge is read again", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		b.join(a.invite(acl.RoleCoach))
		a.requests()
		full, _ := mem.Get(ctx, layout.ChallengePath(b.dev.ID))
		mem.Put(layout.ChallengePath(b.dev.ID), full[:len(full)/2])
		b.refresh()
		if st := b.joinState(); !st.Waiting {
			t.Fatalf("b fixed half a file: %+v", st)
		}
		mem.Put(layout.ChallengePath(b.dev.ID), full)
		if code := a.exchange(b); code == "" || code != a.request(b).SafetyCode {
			t.Fatal("exchange after the file completed")
		}
	})
}

func TestBadReveal(t *testing.T) {
	cases := map[string]func(t *testing.T, mem *transport.Memory, a, b *node) []byte{
		"fails the commitment": func(t *testing.T, mem *transport.Memory, a, b *node) []byte {
			return handFor(t, mem, a.club, revealType, b, wire.EncodeB64(seqBytes(32, 7)))
		},
		"nonce of 31 bytes": func(t *testing.T, mem *transport.Memory, a, b *node) []byte {
			return handFor(t, mem, a.club, revealType, b, wire.EncodeB64(seqBytes(31, 7)))
		},
		// The true n_N, but with a line break: not canonical, so refused
		// although it would pass the commitment.
		"true nonce with embedded newline": func(t *testing.T, mem *transport.Memory, a, b *node) []byte {
			return handFor(t, mem, a.club, revealType, b, withNewline(wire.EncodeB64(joinNonce(t, b))))
		},
		"wrong type": func(t *testing.T, mem *transport.Memory, a, b *node) []byte {
			return handFor(t, mem, a.club, challengeType, b, wire.EncodeB64(seqBytes(32, 7)))
		},
		"unknown field": func(t *testing.T, mem *transport.Memory, a, b *node) []byte {
			raw := handFor(t, mem, a.club, revealType, b, wire.EncodeB64(seqBytes(32, 7)))
			return bytes.Replace(raw, []byte("{"), []byte(`{"x": 1,`), 1)
		},
	}
	for name, forge := range cases {
		t.Run(name, func(t *testing.T) {
			mem := transport.NewMemory()
			a, b := newNode(t, "a", mem), newNode(t, "b", mem)
			a.create("TSV").Wipe()
			b.join(a.invite(acl.RoleCoach))
			a.requests()
			mem.Put(layout.RevealPath(b.dev.ID), forge(t, mem, a, b))
			if r := a.request(b); !errors.Is(r.Err, ErrForeignFile) || r.Ready || r.SafetyCode != "" {
				t.Fatalf("admin: %+v", r)
			}
			// b's honest reveal cannot replace it, and the request stays
			// blocked.
			b.refresh()
			if st := b.joinState(); !st.Warning {
				t.Errorf("b sees no warning: %+v", st)
			}
			if _, err := a.club.Approve(ctx, b.dev.ID, b.joinState().Code); !errors.Is(err, ErrForeignFile) {
				t.Fatalf("approve: %v", err)
			}
		})
	}
}

func TestMalformedCommitmentIsNotPinned(t *testing.T) {
	for _, commit := range [][]byte{seqBytes(31, 1), seqBytes(33, 1), nil} {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		putRequest(t, mem, a.club.Genesis(), b, a.invite(acl.RoleCoach), commit)
		if r := a.request(b); !errors.Is(r.Err, ErrBadRequest) {
			t.Fatalf("commit of %d bytes: %+v", len(commit), r)
		}
		if exists(t, mem, layout.ChallengePath(b.dev.ID)) {
			t.Fatalf("commit of %d bytes was pinned", len(commit))
		}
	}
	// 32 bytes and a valid proof, but the field is not the canonical
	// encoding: a line break or a trailing CRLF.
	commit := seqBytes(32, 1)
	for _, field := range []string{withNewline(wire.EncodeB64(commit)), wire.EncodeB64(commit) + "\r\n"} {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		putRequestAs(t, mem, a.club.Genesis(), b, a.invite(acl.RoleCoach), commit, field, "Person b")
		if r := a.request(b); !errors.Is(r.Err, ErrBadRequest) {
			t.Fatalf("commit field %q: %+v", field, r)
		}
		if exists(t, mem, layout.ChallengePath(b.dev.ID)) {
			t.Fatalf("commit field %q was pinned", field)
		}
	}
}

func TestContestedInvite(t *testing.T) {
	t.Run("two requests at the first refresh", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
		a.create("TSV").Wipe()
		code := a.invite(acl.RoleCoach)
		b.join(code)
		c.join(code)
		for _, n := range []*node{b, c} {
			if r := a.request(n); !errors.Is(r.Err, ErrContested) {
				t.Fatalf("%s: %+v", n.name, r)
			}
			if exists(t, mem, layout.ChallengePath(n.dev.ID)) {
				t.Fatalf("challenge written for %s", n.name)
			}
		}
		// Still contested after one request disappears.
		if err := c.club.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		if r := a.request(b); !errors.Is(r.Err, ErrContested) {
			t.Fatalf("after c left: %+v", r)
		}
		if exists(t, mem, layout.ChallengePath(b.dev.ID)) {
			t.Fatal("challenge written for a contested invite")
		}
	})

	t.Run("second request after the challenge", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
		a.create("TSV").Wipe()
		code := a.invite(acl.RoleCoach)
		b.join(code)
		a.exchange(b)
		// The first request disappears, then another one arrives.
		mem.Delete(ctx, layout.RequestPath(b.dev.ID))
		mem.Delete(ctx, layout.SigPath(layout.RequestPath(b.dev.ID)))
		a.requests()
		c.join(code)
		if r := a.request(c); !errors.Is(r.Err, ErrContested) {
			t.Fatalf("c: %+v", r)
		}
		if exists(t, mem, layout.ChallengePath(c.dev.ID)) {
			t.Fatal("second challenge for the invite")
		}
	})

	t.Run("request after the pinned one was rejected", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b, c := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "c", mem)
		a.create("TSV").Wipe()
		code := a.invite(acl.RoleCoach)
		b.join(code)
		a.exchange(b)
		if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
			t.Fatal(err)
		}
		if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 0 {
			t.Fatal("pin kept after rejection")
		}
		// The invite remembers its challenge: no second one.
		c.join(code)
		if r := a.request(c); !errors.Is(r.Err, ErrContested) {
			t.Fatalf("c: %+v", r)
		}
		if exists(t, mem, layout.ChallengePath(c.dev.ID)) {
			t.Fatal("second challenge for the invite")
		}
	})

	t.Run("same device joins again after cancelling", func(t *testing.T) {
		mem := transport.NewMemory()
		a, b := newNode(t, "a", mem), newNode(t, "b", mem)
		a.create("TSV").Wipe()
		code := a.invite(acl.RoleCoach)
		b.join(code)
		a.exchange(b)
		if !b.joinState().ChallengeFixed {
			t.Fatal("challenge not fixed")
		}
		if err := b.club.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		b.join(code)
		if r := a.request(b); !errors.Is(r.Err, ErrContested) {
			t.Fatalf("new request with the same invite: %+v", r)
		}
		// A new invitation works.
		if err := b.club.CancelJoin(ctx); err != nil {
			t.Fatal(err)
		}
		a.admit(b, acl.RoleCoach)
	})
}

// A request of an older app version (v1, no commitment) is refused.
func TestOutdatedRequest(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	id, _, _ := ParseInviteCode(a.invite(acl.RoleCoach))
	raw := []byte(`{"type":"ocm.join","club_id":"` + a.club.Genesis().ClubID + `","invite_id":"` + wire.EncodeB64(id) +
		`","device_id":"` + b.dev.ID + `","sign_pub":"` + b.dev.SignPubB64() + `","age_recipient":"` + b.dev.AgeRecipient() +
		`","person":"Erika","proof":"AAAA"}`)
	mem.Put(layout.SigPath(layout.RequestPath(b.dev.ID)), wire.Sign(b.dev.Sign, raw))
	mem.Put(layout.RequestPath(b.dev.ID), raw)
	r := a.request(b)
	if !errors.Is(r.Err, ErrOutdatedRequest) || r.Person != "Erika" {
		t.Fatalf("v1 request: %+v", r)
	}
	if _, err := a.club.Approve(ctx, b.dev.ID, "000000"); !errors.Is(err, ErrOutdatedRequest) {
		t.Fatalf("approve: %v", err)
	}
	if exists(t, mem, layout.ChallengePath(b.dev.ID)) {
		t.Fatal("v1 request got a challenge")
	}
	if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
		t.Fatal(err)
	}
}

// A device that updated while its v1 request waited has no nonce: it shows
// no code and the person cancels.
func TestPendingV1JoinIsOutdated(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	if _, err := b.conn.Exec(`UPDATE sync_club SET join_nonce = NULL, join_request_hash = NULL`); err != nil {
		t.Fatal(err)
	}
	b.refresh()
	if st := b.joinState(); !st.Outdated || st.Code != "" {
		t.Fatalf("v1 join: %+v", st)
	}
	if err := b.club.CancelJoin(ctx); err != nil {
		t.Fatal(err)
	}
}

// failingCreate fails Create for one path a number of times, like a crash
// or a full disk between storing n_A and creating the challenge file.
type failingCreate struct {
	transport.Transport
	path  string
	fails int
}

func (f *failingCreate) Create(ctx context.Context, path string, data []byte) error {
	if path == f.path && f.fails > 0 {
		f.fails--
		return errors.New("disk full")
	}
	return f.Transport.Create(ctx, path, data)
}

func TestChallengeRetryAndRepublish(t *testing.T) {
	mem := transport.NewMemory()
	ft := &failingCreate{Transport: mem}
	a, b := newNode(t, "a", ft), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	ft.path, ft.fails = layout.ChallengePath(b.dev.ID), 1
	if _, err := a.club.JoinRequests(ctx); err == nil {
		t.Fatal("failed challenge write not reported")
	}
	if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_invites WHERE challenge_issued = 1`); n != 1 {
		t.Fatal("n_A not stored with the flag before the file")
	}
	if exists(t, mem, ft.path) {
		t.Fatal("challenge written despite the failure")
	}
	a.requests()
	first, err := mem.Get(ctx, ft.path)
	if err != nil {
		t.Fatal(err)
	}
	// A lost challenge is recreated with identical bytes.
	mem.Delete(ctx, ft.path)
	a.requests()
	again, err := mem.Get(ctx, ft.path)
	if err != nil || !bytes.Equal(first, again) {
		t.Fatalf("republished challenge differs: %v", err)
	}

	// A lost reveal is recreated by b with identical bytes.
	b.refresh()
	reveal, err := mem.Get(ctx, layout.RevealPath(b.dev.ID))
	if err != nil {
		t.Fatal(err)
	}
	mem.Delete(ctx, layout.RevealPath(b.dev.ID))
	b.refresh()
	if again, err := mem.Get(ctx, layout.RevealPath(b.dev.ID)); err != nil || !bytes.Equal(again, reveal) {
		t.Fatalf("republished reveal differs: %v", err)
	}
	code := b.joinState().Code
	if r := a.request(b); !r.Ready || r.SafetyCode != code {
		t.Fatalf("admin %+v, b %s", r, code)
	}
}

// The admin deletes its own challenge once the request is gone, without a
// warning, and keeps the invite contested.
func TestStaleOwnChallengeIsDeleted(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	a.requests()
	mem.Delete(ctx, layout.RequestPath(b.dev.ID))
	mem.Delete(ctx, layout.SigPath(layout.RequestPath(b.dev.ID)))
	if reqs := a.requests(); len(reqs) != 0 {
		t.Fatalf("requests %+v", reqs)
	}
	if exists(t, mem, layout.ChallengePath(b.dev.ID)) {
		t.Fatal("stale challenge kept")
	}
	if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 1 {
		t.Fatal("pin of a vanished request dropped before the invite expired")
	}
	// Once the invite expired, the pin goes.
	a.club.Now = func() time.Time { return time.Now().Add(8 * 24 * time.Hour) }
	defer func() { a.club.Now = time.Now }()
	a.requests()
	if n := queryInt(t, a.conn, `SELECT COUNT(*) FROM sync_join_pins`); n != 0 {
		t.Fatal("pin kept after the invite expired")
	}
}

// Invites of the old app version are shown as outdated and lose their
// markers; requests for them are refused.
func TestV1InvitesAreWithdrawn(t *testing.T) {
	mem := transport.NewMemory()
	a := newNode(t, "a", mem)
	a.create("TSV").Wipe()
	inv, err := a.club.CreateInvite(ctx, acl.RoleCoach, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	// Turn it into an invite of the old app version with its old marker.
	if _, err := a.conn.Exec(`UPDATE sync_invites SET version = 1`); err != nil {
		t.Fatal(err)
	}
	mem.Delete(ctx, layout.InvitePath(InviteMarker(InviteVersion, inv.ID, inv.Secret)))
	v1Marker := layout.InvitePath(InviteMarker(1, inv.ID, inv.Secret))
	mem.Put(v1Marker, []byte(`{"type":"ocm.invite"}`))
	a.refresh()
	if exists(t, mem, v1Marker) {
		t.Error("v1 marker kept")
	}
	invs, err := a.club.Invites(ctx)
	if err != nil || len(invs) != 1 || !invs[0].Outdated() {
		t.Fatalf("invites %+v, %v", invs, err)
	}
	b := newNode(t, "b", mem)
	putRequest(t, mem, a.club.Genesis(), b, FormatInviteCode(inv.ID, inv.Secret), Commitment(seqBytes(32, 1)))
	if r := a.request(b); !errors.Is(r.Err, ErrInviteUnknown) {
		t.Fatalf("request for a v1 invite: %+v", r)
	}
	if err := a.club.WithdrawInvite(ctx, wire.EncodeB64(inv.ID)); err != nil {
		t.Fatalf("withdraw an outdated invite: %v", err)
	}
}

// After a restore, open invites are withdrawn: an invite record without the
// "challenge issued" flag cannot give a second challenge.
func TestRestoreWithdrawsOpenInvites(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	inv, err := a.club.CreateInvite(ctx, acl.RoleCoach, "", 0)
	if err != nil {
		t.Fatal(err)
	}
	backup := backupOf(t, a.conn) // before the challenge was issued
	b.join(inv.Code)
	a.exchange(b)
	challenge, _ := mem.Get(ctx, layout.ChallengePath(b.dev.ID))

	restored, reason := restoreOver(t, a.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	c, err := Open(ctx, restored, a.dev, mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if exists(t, mem, layout.InvitePath(InviteMarker(InviteVersion, inv.ID, inv.Secret))) {
		t.Error("marker of a withdrawn invite kept")
	}
	invs, err := c.Invites(ctx)
	if err != nil || len(invs) != 1 || !invs[0].Outdated() {
		t.Fatalf("invites after restore: %+v, %v", invs, err)
	}
	reqs, err := c.JoinRequests(ctx)
	if err != nil || len(reqs) != 1 || !errors.Is(reqs[0].Err, ErrInviteUnknown) {
		t.Fatalf("requests after restore: %+v, %v", reqs, err)
	}
	if now, _ := mem.Get(ctx, layout.ChallengePath(b.dev.ID)); !bytes.Equal(now, challenge) {
		t.Fatal("second challenge after restore")
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_join_pins`); n != 0 {
		t.Error("pinned state kept after restore")
	}
}

// A joining device restored from a backup discards its join and removes its
// files; the person starts again.
func TestRestoredJoiningDeviceDiscardsJoin(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	a.exchange(b)
	restored, reason := restoreOver(t, b.conn, backupOf(t, b.conn))
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	c, err := Open(ctx, restored, b.dev, mem)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := c.JoinState(ctx); err != nil || !st.Outdated || st.Code != "" {
		t.Fatalf("join state after restore: %+v, %v", st, err)
	}
	if _, err := c.Refresh(ctx); !errors.Is(err, ErrJoinDiscarded) {
		t.Fatalf("refresh: %v", err)
	}
	for _, p := range []string{layout.RequestPath(b.dev.ID), layout.ChallengePath(b.dev.ID), layout.RevealPath(b.dev.ID)} {
		if exists(t, mem, p) {
			t.Errorf("%s left after restore", p)
		}
	}
	if n := queryInt(t, restored, `SELECT COUNT(*) FROM sync_club`); n != 0 {
		t.Error("join state kept after restore")
	}
}

// A device that is already admitted when it is restored only waits for its
// checkpoint: the join is not discarded, and it goes on from the state the
// replaced database reached.
func TestRestoredAdmittedDeviceKeepsJoin(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	code := a.approve(b)
	b.refresh()
	backup := backupOf(t, b.conn) // admitted, no file fixed yet
	if st, err := b.club.JoinStep(ctx); err != nil || st.State != CheckpointFixed {
		t.Fatalf("join step: %+v, %v", st, err)
	}
	if st, err := b.club.EnterCheckpointCode(ctx, wrongCode(code)); err != nil || !st.WrongCode {
		t.Fatalf("wrong code: %+v, %v", st, err)
	}

	restored, reason := restoreOver(t, b.conn, backup)
	if reason != "" {
		t.Fatalf("restore blocked: %s", reason)
	}
	c, err := Open(ctx, restored, b.dev, mem)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if st, err := c.JoinStep(ctx); err != nil || st.State != CheckpointFixed || st.AttemptsLeft != MaxCodeAttempts-1 {
		t.Fatalf("checkpoint after restore: %+v, %v", st, err)
	}
	if st, err := c.EnterCheckpointCode(ctx, code); err != nil || st.State != CheckpointPinned {
		t.Fatalf("code after restore: %+v, %v", st, err)
	}
}

// Errors while writing are reported and leave no half state.
func TestJoinWriteErrors(t *testing.T) {
	mem := transport.NewMemory()
	a := newNode(t, "a", mem)
	a.create("TSV").Wipe()
	code := a.invite(acl.RoleCoach)
	b := newNode(t, "b", mem)
	// b remembers the marks of a restore; a failed join must keep them.
	if _, err := b.conn.Exec(`INSERT INTO sync_restore_marks (id, marks) VALUES (1, '{}')`); err != nil {
		t.Fatal(err)
	}
	ft := &failingCreate{Transport: mem}
	for _, p := range []string{layout.SigPath(layout.RequestPath(b.dev.ID)), layout.RequestPath(b.dev.ID)} {
		ft.path, ft.fails = p, 1
		if _, err := Join(ctx, b.conn, b.dev, ft, code, "B", "PC"); err == nil {
			t.Fatalf("failed write of %s not reported", p)
		}
		if b.inClub() {
			t.Fatalf("failed write of %s kept club state", p)
		}
		if n := queryInt(t, b.conn, `SELECT COUNT(*) FROM sync_restore_marks`); n != 1 {
			t.Fatalf("failed write of %s removed the restore marks", p)
		}
	}
	b.join(code)
	if n := queryInt(t, b.conn, `SELECT COUNT(*) FROM sync_restore_marks`); n != 0 {
		t.Fatal("restore marks kept after the request was written")
	}

	// A failing reveal write is reported and retried on the next refresh.
	a.requests()
	ft.path, ft.fails = layout.RevealPath(b.dev.ID), 1
	c, err := Open(ctx, b.conn, b.dev, ft)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Refresh(ctx); err == nil {
		t.Fatal("failed reveal write not reported")
	}
	if queryInt(t, b.conn, `SELECT join_reveal_written FROM sync_club`) != 0 {
		t.Fatal("reveal recorded as written")
	}
	if _, err := c.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	if queryInt(t, b.conn, `SELECT join_reveal_written FROM sync_club`) != 1 || !exists(t, mem, layout.RevealPath(b.dev.ID)) {
		t.Fatal("reveal not written on retry")
	}
}
