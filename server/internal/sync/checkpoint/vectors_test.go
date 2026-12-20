package checkpoint_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

// The vectors in testdata/ freeze the checkpoint formats (testdata/README.md).
// Keys and values are derived from public labels exactly as the format
// vectors of issue #382 derive theirs, so the files can move there
// unchanged.

var writeVectors = flag.Bool("write-vectors", false, "create missing checkpoint test vectors")

const labelPrefix = "open-clubmanager test vector v1: "

func seed(label string) [32]byte { return sha256.Sum256([]byte(labelPrefix + label)) }

// vectorKeys returns the fixed key pair called name: the Ed25519 key from
// the seed of "<name> sign", the age X25519 identity whose scalar is the
// seed of "<name> age".
func vectorKeys(t testing.TB, name string) *identity.Device {
	t.Helper()
	s := seed(name + " sign")
	a := seed(name + " age")
	id, err := age.ParseX25519Identity(ageIdentity(a[:]))
	if err != nil {
		t.Fatalf("age identity of %s: %v", name, err)
	}
	return identity.NewDevice(&identity.KeyPair{Sign: ed25519.NewKeyFromSeed(s[:]), Age: id})
}

func seedPtr(label string) *[32]byte {
	s := seed(label)
	return &s
}

// vectorCheckpoint is the checkpoint the admin device-a writes for the
// joining device-c in ACL version 4.
func vectorCheckpoint(t testing.TB) (*checkpoint.Checkpoint, string) {
	root := vectorKeys(t, "root")
	admin := vectorKeys(t, "device-a")
	treasurer := vectorKeys(t, "device-b")
	joiner := vectorKeys(t, "device-c")
	id := seed("checkpoint id")
	return &checkpoint.Checkpoint{
		ClubID:      "0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21",
		RootSignPub: root.SignPub(),
		DeviceID:    joiner.ID,
		RequestHash: seed("join request device-c"),
		Author:      admin.ID,
		CreatedHLC:  "0000019a1b2c-0005",
		Nonce:       seed("checkpoint nonce"),
		ACL:         checkpoint.ACLRef{Version: 4, Hash: seed("acl version 4")},
		Scopes: map[db.Scope]checkpoint.Scope{
			db.ScopeMembersCore: {
				Kind: checkpoint.KindSnapshot,
				Snapshot: &checkpoint.SnapshotRef{
					Path: layout.SnapshotPath(db.ScopeMembersCore, 2, "0000019a1b2c-0003", admin.ID),
					Hash: seed("snapshot members.core 2"),
				},
				Frontiers: map[string]checkpoint.Floor{
					admin.ID:     {Seq: 2, Hash: seedPtr("segment device-a members.core 2")},
					treasurer.ID: {Seq: 0},
				},
			},
			db.ScopeFinance: {
				Kind:      checkpoint.KindStreams,
				Frontiers: map[string]checkpoint.Floor{treasurer.ID: {Seq: 1, Hash: seedPtr("segment device-b finance 1")}},
			},
		},
	}, hex.EncodeToString(id[:checkpoint.IDSize])
}

func TestCheckpointVectors(t *testing.T) {
	admin := vectorKeys(t, "device-a")
	joiner := vectorKeys(t, "device-c")
	c, id := vectorCheckpoint(t)

	body, err := c.MarshalBody()
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "checkpoint-body.json", body)
	plain, err := checkpoint.Sign(c, admin.Sign)
	if err != nil {
		t.Fatal(err)
	}
	golden(t, "checkpoint-plaintext.bin", plain)
	golden(t, "code.txt", []byte(checkpoint.FormatCode(checkpoint.Code(plain))+"\n"))

	// age draws a fresh ephemeral key, so the ciphertext is stored once and
	// then only read.
	ckp := layout.CheckpointPath(joiner.ID, id)
	ct := stored(t, ckp, func() []byte {
		b, err := checkpoint.Encrypt(plain, joiner.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
	golden(t, "receipt.txt", []byte(checkpoint.Receipt(ct)+"\n"))

	// The reader side: size, decryption, framing, decoder, signature, code
	// and receipt from the stored files alone.
	if err := checkpoint.CheckSize(int64(len(ct))); err != nil {
		t.Fatal(err)
	}
	got, err := checkpoint.Decrypt(ct, joiner.Age)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, readVector(t, "checkpoint-plaintext.bin")) {
		t.Fatal("stored file does not decrypt to the plaintext vector")
	}
	f, err := checkpoint.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Checkpoint, c) || !bytes.Equal(f.Body, readVector(t, "checkpoint-body.json")) {
		t.Fatal("plaintext vector does not decode to the inputs")
	}
	if err := f.Verify(admin.SignPub()); err != nil {
		t.Fatal(err)
	}
	if !checkpoint.MatchCode(checkpoint.Code(got), strings.TrimSpace(string(readVector(t, "code.txt")))) {
		t.Fatal("code vector does not match")
	}
	if !checkpoint.MatchReceipt(checkpoint.Receipt(ct), strings.TrimSpace(string(readVector(t, "receipt.txt")))) {
		t.Fatal("receipt vector does not match")
	}
	if e, ok := layout.Parse(ckp); !ok || e.Kind != layout.KindCheckpoint || e.DeviceID != joiner.ID || e.CheckpointID != id {
		t.Fatalf("vector path %s parses as %+v", ckp, e)
	}

	// The completion note of device-c names the stored file.
	note, err := checkpoint.SignDone(checkpoint.Done{DeviceID: joiner.ID, CheckpointID: id, FileHash: checkpoint.FileHash(ct)}, joiner.Sign)
	if err != nil {
		t.Fatal(err)
	}
	done := layout.CheckpointDonePath(joiner.ID, id)
	golden(t, done, note)
	n, err := checkpoint.OpenDone(readVector(t, done))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Verify(joiner.SignPub()); err != nil || n.Done.FileHash != sha256.Sum256(ct) || n.Done.CheckpointID != id {
		t.Fatalf("note vector: %+v, %v", n.Done, err)
	}
}

func vectorPath(rel string) string { return filepath.Join("testdata", filepath.FromSlash(rel)) }

func readVector(t testing.TB, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(vectorPath(rel))
	if err != nil {
		t.Fatalf("read vector: %v", err)
	}
	return b
}

// golden checks got against the vector rel byte for byte. A missing vector
// is created with -write-vectors and is an error otherwise; an existing one
// is never overwritten.
func golden(t testing.TB, rel string, got []byte) {
	t.Helper()
	want, ok := loadVector(t, rel)
	if !ok {
		createVector(t, rel, got)
		return
	}
	if !bytes.Equal(want, got) {
		t.Errorf("%s: written bytes differ from the vector; a format change needs new vectors, see testdata/README.md", rel)
	}
}

// stored returns the vector rel, created from gen() with -write-vectors when
// it is missing (for the age file, which is not deterministic).
func stored(t testing.TB, rel string, gen func() []byte) []byte {
	t.Helper()
	b, ok := loadVector(t, rel)
	if !ok {
		b = gen()
		createVector(t, rel, b)
	}
	return b
}

func loadVector(t testing.TB, rel string) ([]byte, bool) {
	t.Helper()
	b, err := os.ReadFile(vectorPath(rel))
	if err == nil {
		return b, true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read vector: %v", err)
	}
	if !*writeVectors {
		t.Fatalf("vector %s is missing; see testdata/README.md", rel)
	}
	return nil, false
}

func createVector(t testing.TB, rel string, data []byte) {
	t.Helper()
	path := vectorPath(rel)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	t.Logf("created vector %s", rel)
}

// ageIdentity encodes a 32-byte X25519 scalar as an age identity string:
// Bech32 (BIP 173) with the human-readable part "age-secret-key-", in upper
// case, as age writes it.
func ageIdentity(scalar []byte) string {
	const hrp = "age-secret-key-"
	const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	var data []byte
	acc, bits := 0, 0
	for _, b := range scalar {
		acc = acc<<8 | int(b)
		bits += 8
		for bits >= 5 {
			bits -= 5
			data = append(data, byte(acc>>bits&31))
		}
	}
	if bits > 0 {
		data = append(data, byte(acc<<(5-bits)&31))
	}
	var values []byte
	for _, c := range []byte(hrp) {
		values = append(values, c>>5)
	}
	values = append(values, 0)
	for _, c := range []byte(hrp) {
		values = append(values, c&31)
	}
	values = append(values, data...)
	values = append(values, 0, 0, 0, 0, 0, 0)
	gen := [5]uint32{0x3b6a57b2, 0x26508e6d, 0x1ea119fa, 0x3d4233dd, 0x2a1462b3}
	chk := uint32(1)
	for _, v := range values {
		top := chk >> 25
		chk = (chk&0x1ffffff)<<5 ^ uint32(v)
		for i := range 5 {
			if top>>i&1 == 1 {
				chk ^= gen[i]
			}
		}
	}
	chk ^= 1
	var sb strings.Builder
	sb.WriteString(hrp + "1")
	for _, d := range data {
		sb.WriteByte(charset[d])
	}
	for i := range 6 {
		sb.WriteByte(charset[chk>>(5*(5-i))&31])
	}
	return strings.ToUpper(sb.String())
}
