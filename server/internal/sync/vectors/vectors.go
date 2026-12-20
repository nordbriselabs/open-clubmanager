// Package vectors holds the fixed, test-only inputs of the format test
// vectors in testdata/ and the helpers that compare files with them
// (issue #382). The vectors freeze every file format of the sync folder
// (docs/sync-protocol.md §6): a change that makes a reader reject a vector
// or a writer produce different bytes fails the tests.
//
// Every key here is derived from a fixed label and is public. It is for
// tests only and must never protect real data. testdata/README.md explains
// how the vectors were made and how to recompute them.
//
// Only test code imports this package. It must never be part of the server
// binary; TestNotInServerBinary fails if cmd/server depends on it (#427).
package vectors

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// labelPrefix starts every label the test keys are derived from.
const labelPrefix = "open-clubmanager test vector v1: "

// Synthetic club of the vectors.
const (
	ClubID   = "0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21"
	ClubName = "TSV Beispielstadt e.V."
)

// Names of the fixed key pairs.
const (
	Root      = "root"
	Admin     = "device-a" // board, admin device
	Treasurer = "device-b" // treasurer, revoked in ACL version 3
	Joiner    = "device-c" // sends a join request that gets rejected
)

// Seed returns SHA-256(labelPrefix + label).
func Seed(label string) [32]byte { return sha256.Sum256([]byte(labelPrefix + label)) }

// KeyPair returns the fixed key pair called name: the Ed25519 key from the
// seed of "<name> sign" and the age X25519 identity whose scalar is the seed
// of "<name> age".
func KeyPair(name string) *identity.KeyPair {
	s := Seed(name + " sign")
	a := Seed(name + " age")
	id, err := age.ParseX25519Identity(ageIdentity(a[:]))
	if err != nil {
		panic(fmt.Sprintf("vectors: age identity of %s: %v", name, err))
	}
	return &identity.KeyPair{Sign: ed25519.NewKeyFromSeed(s[:]), Age: id}
}

// Device returns the fixed key pair called name as a device.
func Device(name string) *identity.Device { return identity.NewDevice(KeyPair(name)) }

// ScopeKey returns the fixed K(scope, epoch): the seed of
// "scope key <scope> <epoch>".
func ScopeKey(scope db.Scope, epoch uint64) []byte {
	s := Seed("scope key " + string(scope) + " " + strconv.FormatUint(epoch, 10))
	return s[:]
}

// Nonce returns the fixed 24-byte nonce called label in b64 form: the first
// 24 bytes of the seed of "nonce <label>". Real writers draw nonces from the
// OS CSPRNG (§11.2); fixed ones only make the vectors reproducible.
func Nonce(label string) string {
	s := Seed("nonce " + label)
	return wire.EncodeB64(s[:24])
}

// Bytes returns the first n (at most 32) bytes of the seed of label.
func Bytes(label string, n int) []byte {
	s := Seed(label)
	return bytes.Clone(s[:n])
}

// InviteID and InviteSecret are the parts of the invite code the joining
// device uses (§17.2 step 1): 5 and 10 bytes of the seeds of "invite id"
// and "invite secret".
func InviteID() []byte     { return Bytes("invite id", 5) }
func InviteSecret() []byte { return Bytes("invite secret", 10) }

// Dir returns the absolute path of testdata/.
func Dir() string {
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		panic("vectors: cannot locate the package directory")
	}
	return filepath.Join(filepath.Dir(file), "testdata")
}

// FolderDir returns the sync folder of protocol version 1 in testdata/.
func FolderDir() string { return filepath.Join(Dir(), "folder") }

// write is the test flag -write-vectors (go test ... -args -write-vectors).
// It lets Golden and Stored create missing vector files. Existing files are
// never overwritten.
var write = flag.Bool("write-vectors", false, "create missing format test vectors (package vectors)")

// Read returns the vector file rel (relative to testdata/, with slashes).
func Read(t testing.TB, rel string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(Dir(), filepath.FromSlash(rel)))
	if err != nil {
		t.Fatalf("read vector: %v", err)
	}
	return b
}

// Golden checks that got equals the vector file rel byte for byte. A
// missing file is created with -write-vectors and is an error otherwise.
func Golden(t testing.TB, rel string, got []byte) {
	t.Helper()
	want, ok := load(t, rel, got)
	if !ok {
		return
	}
	if !bytes.Equal(want, got) {
		i := 0
		for i < len(want) && i < len(got) && want[i] == got[i] {
			i++
		}
		t.Errorf("%s: written bytes differ from the vector at offset %d (vector %d bytes, written %d bytes); a format change needs new vectors, see testdata/README.md",
			rel, i, len(want), len(got))
	}
}

// Stored returns the vector file rel. For formats whose writer is not
// deterministic (age key files), a missing file is created from gen() with
// -write-vectors.
func Stored(t testing.TB, rel string, gen func() []byte) []byte {
	t.Helper()
	b, _ := load(t, rel, nil)
	if b == nil {
		b = gen()
		create(t, rel, b)
	}
	return b
}

// load returns the file rel. If it is missing and writing is enabled, it
// creates it from data (when not nil) and returns false.
func load(t testing.TB, rel string, data []byte) ([]byte, bool) {
	t.Helper()
	path := filepath.Join(Dir(), filepath.FromSlash(rel))
	b, err := os.ReadFile(path)
	if err == nil {
		return b, true
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("read vector: %v", err)
	}
	if !*write {
		t.Fatalf("vector %s is missing; see testdata/README.md", rel)
	}
	if data != nil {
		create(t, rel, data)
	}
	return nil, false
}

func create(t testing.TB, rel string, data []byte) {
	t.Helper()
	if !*write {
		t.Fatalf("vector %s is missing; see testdata/README.md", rel)
	}
	path := filepath.Join(Dir(), filepath.FromSlash(rel))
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
// case, as age itself writes it.
func ageIdentity(scalar []byte) string {
	const hrp = "age-secret-key-"
	const charset = "qpzry9x8gf2tvdw0s3jn54khce6mua7l"
	// Regroup 8-bit bytes into 5-bit groups, padding the last one.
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
