package checkpoint_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"testing"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

func signWith(priv ed25519.PrivateKey, msg []byte) []byte { return ed25519.Sign(priv, msg) }

func signedSample(t *testing.T) []byte {
	t.Helper()
	admin, _ := key("admin")
	plain, err := checkpoint.Sign(sample(t), admin)
	if err != nil {
		t.Fatal(err)
	}
	return plain
}

func TestSignOpenRoundTrip(t *testing.T) {
	admin, _ := key("admin")
	other, _ := key("other")
	c := sample(t)
	plain := signedSample(t)
	body, _ := c.MarshalBody()
	if string(plain[:4]) != "OCK1" || binary.BigEndian.Uint32(plain[4:8]) != uint32(len(body)) ||
		len(plain) != 8+len(body)+64 || !bytes.Equal(plain[8:8+len(body)], body) {
		t.Fatalf("framing of %d bytes for a body of %d", len(plain), len(body))
	}
	f, err := checkpoint.Open(plain)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Checkpoint, c) || !bytes.Equal(f.Body, body) || !bytes.Equal(f.Plaintext, plain) {
		t.Fatal("opened checkpoint differs")
	}
	if err := f.Verify(admin.Public().(ed25519.PublicKey)); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if err := f.Verify(other.Public().(ed25519.PublicKey)); !errors.Is(err, checkpoint.ErrBadSignature) {
		t.Fatalf("foreign key: %v", err)
	}
	if err := f.Verify(nil); !errors.Is(err, checkpoint.ErrBadSignature) {
		t.Fatalf("no key: %v", err)
	}
}

func TestSignatureCoversMagicLengthAndBody(t *testing.T) {
	admin, _ := key("admin")
	pub := admin.Public().(ed25519.PublicKey)
	plain := signedSample(t)

	// A changed signature byte.
	bad := bytes.Clone(plain)
	bad[len(bad)-1] ^= 1
	f, err := checkpoint.Open(bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(pub); !errors.Is(err, checkpoint.ErrBadSignature) {
		t.Fatalf("changed signature: %v", err)
	}

	// A changed body that still decodes: another created_hlc.
	bad = bytes.Replace(bytes.Clone(plain), []byte(`0000019a1b2c-0005`), []byte(`0000019a1b2c-0006`), 1)
	f, err = checkpoint.Open(bad)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(pub); !errors.Is(err, checkpoint.ErrBadSignature) {
		t.Fatalf("changed body: %v", err)
	}
}

// TestVerifyOfUnparsedValues checks that Verify on a value that did not come
// from Open or OpenDone reports a bad signature instead of panicking.
func TestVerifyOfUnparsedValues(t *testing.T) {
	admin, _ := key("admin")
	pub := admin.Public().(ed25519.PublicKey)
	var nilFile *checkpoint.File
	var nilDone *checkpoint.DoneFile
	for name, verify := range map[string]func(ed25519.PublicKey) error{
		"nil file":        nilFile.Verify,
		"zero file":       (&checkpoint.File{}).Verify,
		"nil done file":   nilDone.Verify,
		"zero done file":  (&checkpoint.DoneFile{}).Verify,
		"file with bytes": (&checkpoint.File{Plaintext: signedSample(t)}).Verify,
	} {
		if err := verify(pub); !errors.Is(err, checkpoint.ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenRejectsFraming(t *testing.T) {
	plain := signedSample(t)
	withLen := func(n uint32, total int) []byte {
		b := make([]byte, total)
		copy(b, "OCK1")
		binary.BigEndian.PutUint32(b[4:8], n)
		return b
	}
	body := len(plain) - 72
	cases := map[string][]byte{
		"empty":                 nil,
		"shorter than a frame":  plain[:71],
		"truncated":             plain[:len(plain)-1],
		"extra byte":            append(bytes.Clone(plain), 0),
		"note magic":            append([]byte("OCD1"), plain[4:]...),
		"lower case magic":      append([]byte("ock1"), plain[4:]...),
		"segment magic":         append([]byte("OCM1"), plain[4:]...),
		"body_len 0":            withLen(0, 72),
		"body_len above limit":  withLen(checkpoint.MaxBody+1, 72),
		"body_len max uint32":   withLen(0xffffffff, 72),
		"body_len one too many": withLen(uint32(body+1), len(plain)),
		"body_len one too few":  withLen(uint32(body-1), len(plain)),
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := checkpoint.Open(raw); !errors.Is(err, checkpoint.ErrFraming) {
				t.Fatalf("got %v, want ErrFraming", err)
			}
		})
	}
}

func TestOpenRejectsBodyAfterFraming(t *testing.T) {
	admin, _ := key("admin")
	// Built by hand: Sign refuses invalid bodies.
	body := []byte(strings.Replace(sampleBody(t), `"v":1`, `"v":2`, 1))
	raw := append([]byte("OCK1"), binary.BigEndian.AppendUint32(nil, uint32(len(body)))...)
	raw = append(raw, body...)
	raw = append(raw, make([]byte, 64)...)
	copy(raw[len(raw)-64:], signWith(admin, raw[:len(raw)-64]))
	if _, err := checkpoint.Open(raw); !errors.Is(err, checkpoint.ErrMalformed) {
		t.Fatalf("got %v, want ErrMalformed", err)
	}
}

func TestSignRefusesOversizedBody(t *testing.T) {
	admin, _ := key("admin")
	c := sample(t)
	// About 290 KB of frontiers: more than body_len allows.
	fr := c.Scopes["finance"].Frontiers
	for i := range 3100 {
		_, id := key(fmt.Sprint("stream ", i))
		fr[id] = checkpoint.Floor{Seq: 1, Hash: sumPtr(id)}
	}
	if _, err := checkpoint.Sign(c, admin); err == nil {
		t.Fatal("oversized body was signed")
	}
}

func TestEncryptDecrypt(t *testing.T) {
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	other, _ := age.GenerateX25519Identity()
	plain := signedSample(t)
	ct, err := checkpoint.Encrypt(plain, id.Recipient().String())
	if err != nil {
		t.Fatal(err)
	}
	// Exactly one recipient stanza, of type X25519.
	hdr := ct[:bytes.Index(ct, []byte("\n---"))]
	if n := bytes.Count(hdr, []byte("\n-> ")); n != 1 || !bytes.Contains(hdr, []byte("\n-> X25519 ")) {
		t.Fatalf("header has %d stanzas: %s", n, hdr)
	}
	got, err := checkpoint.Decrypt(ct, id)
	if err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("decrypt: %v", err)
	}
	if _, err := checkpoint.Decrypt(ct, other); !errors.Is(err, checkpoint.ErrDecrypt) {
		t.Fatalf("other identity: %v", err)
	}
	if _, err := checkpoint.Decrypt(ct[:len(ct)-1], id); !errors.Is(err, checkpoint.ErrDecrypt) {
		t.Fatalf("truncated: %v", err)
	}
	flipped := bytes.Clone(ct)
	flipped[len(flipped)-20] ^= 1
	if _, err := checkpoint.Decrypt(flipped, id); !errors.Is(err, checkpoint.ErrDecrypt) {
		t.Fatalf("modified: %v", err)
	}
	if _, err := checkpoint.Decrypt([]byte("not age"), id); !errors.Is(err, checkpoint.ErrDecrypt) {
		t.Fatalf("garbage: %v", err)
	}
	if _, err := checkpoint.Decrypt(ct, nil); err == nil {
		t.Fatal("decrypted without identity")
	}
	if _, err := checkpoint.Encrypt(plain, "age1notarecipient"); err == nil {
		t.Fatal("encrypted to an invalid recipient")
	}
	if _, err := checkpoint.Encrypt(make([]byte, checkpoint.MaxPlaintext+1), id.Recipient().String()); err == nil {
		t.Fatal("encrypted an oversized plaintext")
	}
}

func TestDecryptLimits(t *testing.T) {
	id, _ := age.GenerateX25519Identity()
	if _, err := checkpoint.Decrypt(make([]byte, checkpoint.MaxFileSize+1), id); !errors.Is(err, checkpoint.ErrTooLarge) {
		t.Fatalf("oversized file: %v", err)
	}
	// A file within the size limit whose plaintext exceeds the largest
	// frame: written with age directly, Encrypt refuses it.
	var buf bytes.Buffer
	w, err := age.Encrypt(&buf, id.Recipient())
	if err != nil {
		t.Fatal(err)
	}
	w.Write(make([]byte, checkpoint.MaxPlaintext+1))
	w.Close()
	if buf.Len() > checkpoint.MaxFileSize {
		t.Fatalf("test file of %d bytes", buf.Len())
	}
	if _, err := checkpoint.Decrypt(buf.Bytes(), id); !errors.Is(err, checkpoint.ErrFraming) {
		t.Fatalf("oversized plaintext: %v", err)
	}
	// The largest plaintext encrypts within the file limit.
	ct, err := checkpoint.Encrypt(make([]byte, checkpoint.MaxPlaintext), id.Recipient().String())
	if err != nil || len(ct) > checkpoint.MaxFileSize {
		t.Fatalf("largest plaintext: %d bytes, %v", len(ct), err)
	}
	if checkpoint.MaxPlaintext != 262_216 {
		t.Fatalf("MaxPlaintext = %d", checkpoint.MaxPlaintext)
	}
}

// countingReader counts the bytes read from it.
type countingReader struct {
	r io.Reader
	n int
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

// endless returns an endless stream of zero bytes.
type endless struct{}

func (endless) Read(p []byte) (int, error) {
	clear(p)
	return len(p), nil
}

func TestReadCiphertextLimits(t *testing.T) {
	for _, size := range []int64{checkpoint.MaxFileSize + 1, 1 << 40, -1} {
		r := &countingReader{r: endless{}}
		if _, err := checkpoint.ReadCiphertext(r, size); !errors.Is(err, checkpoint.ErrTooLarge) || r.n != 0 {
			t.Fatalf("reported %d: %v after reading %d bytes", size, err, r.n)
		}
		if err := checkpoint.CheckSize(size); !errors.Is(err, checkpoint.ErrTooLarge) {
			t.Fatalf("CheckSize(%d): %v", size, err)
		}
	}
	// A file that is larger than reported: reading stops at the limit.
	r := &countingReader{r: endless{}}
	if _, err := checkpoint.ReadCiphertext(r, 100); !errors.Is(err, checkpoint.ErrTooLarge) || r.n > checkpoint.MaxFileSize+1 {
		t.Fatalf("grown file: %v after reading %d bytes", err, r.n)
	}
	data := bytes.Repeat([]byte{7}, checkpoint.MaxFileSize)
	got, err := checkpoint.ReadCiphertext(bytes.NewReader(data), checkpoint.MaxFileSize)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("file at the limit: %v", err)
	}
	if err := checkpoint.CheckSize(checkpoint.MaxFileSize); err != nil {
		t.Fatal(err)
	}
}

func TestCodeAndReceipt(t *testing.T) {
	plain := signedSample(t)
	code := checkpoint.Code(plain)
	h := sha256.Sum256(append([]byte("ocm.checkpoint-code.v1\x00"), plain...))
	if want := fmt.Sprintf("%08d", binary.BigEndian.Uint32(h[:4])%100_000_000); code != want {
		t.Fatalf("code %s, want %s", code, want)
	}
	if f := checkpoint.FormatCode(code); f != code[:4]+"-"+code[4:] {
		t.Fatalf("formatted %q", f)
	}
	if checkpoint.FormatCode("0731-4402") != "0731-4402" || checkpoint.FormatCode("07314402") != "0731-4402" {
		t.Fatal("FormatCode")
	}

	ct := []byte("synthetic ciphertext")
	receipt := checkpoint.Receipt(ct)
	h = sha256.Sum256(append([]byte("ocm.checkpoint-receipt.v1\x00"), ct...))
	if want := fmt.Sprintf("%04d", binary.BigEndian.Uint16(h[:2])%10_000); receipt != want {
		t.Fatalf("receipt %s, want %s", receipt, want)
	}

	// Any change of the plaintext, including the signature, changes the
	// code input; a plaintext of a different length must give leading zeros.
	other := bytes.Clone(plain)
	other[len(other)-1] ^= 1
	if checkpoint.Code(other) == code {
		t.Log("code collision on a one-byte change (possible, 1e-8)")
	}
	for i := range 200 {
		c := checkpoint.Code([]byte{byte(i)})
		r := checkpoint.Receipt([]byte{byte(i)})
		if len(c) != 8 || len(r) != 4 {
			t.Fatalf("code %q, receipt %q", c, r)
		}
	}
}

func TestMatchCode(t *testing.T) {
	for typed, want := range map[string]bool{
		"07314402":    true,
		"0731-4402":   true,
		"0731 4402":   true,
		" 0731-4402 ": true,
		"07314403":    false,
		"0731440":     false,
		"073144020":   false,
		"":            false,
		"0731_4402":   false,
		"O7314402":    false,
		"０７３１４４０２":    false,
	} {
		if got := checkpoint.MatchCode("07314402", typed); got != want {
			t.Errorf("MatchCode(%q) = %v", typed, got)
		}
	}
	if checkpoint.MatchCode("", "") || checkpoint.MatchCode("0731440x", "0731440x") || checkpoint.MatchCode("0731", "0731") {
		t.Error("an invalid stored code matched")
	}
	for typed, want := range map[string]bool{"0042": true, "00-42": true, "042": false, "0043": false, "00420": false} {
		if got := checkpoint.MatchReceipt("0042", typed); got != want {
			t.Errorf("MatchReceipt(%q) = %v", typed, got)
		}
	}
}

func TestDoneRoundTrip(t *testing.T) {
	joiner, joinerID := key("joiner")
	other, _ := key("other")
	d := checkpoint.Done{DeviceID: joinerID, CheckpointID: "0123456789abcdef0123456789abcdef", FileHash: checkpoint.FileHash([]byte("ct"))}
	raw, err := checkpoint.SignDone(d, joiner)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw[:4]) != "OCD1" || len(raw) > checkpoint.MaxDoneSize {
		t.Fatalf("note of %d bytes", len(raw))
	}
	f, err := checkpoint.OpenDone(raw)
	if err != nil {
		t.Fatal(err)
	}
	if *f.Done != d || !bytes.Equal(f.Raw, raw) {
		t.Fatalf("note %+v", f.Done)
	}
	if !strings.Contains(string(f.Body), `"type":"ocm.checkpoint-done","v":1`) ||
		!strings.Contains(string(f.Body), `"file_hash":"`+wire.Hash([]byte("ct"))+`"`) {
		t.Fatalf("body %s", f.Body)
	}
	if err := f.Verify(joiner.Public().(ed25519.PublicKey)); err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(other.Public().(ed25519.PublicKey)); !errors.Is(err, checkpoint.ErrBadSignature) {
		t.Fatalf("foreign key: %v", err)
	}
	if _, err := checkpoint.SignDone(checkpoint.Done{DeviceID: joinerID, CheckpointID: "X"}, joiner); err == nil {
		t.Fatal("invalid note signed")
	}
}

func TestOpenDoneRejects(t *testing.T) {
	joiner, joinerID := key("joiner")
	d := checkpoint.Done{DeviceID: joinerID, CheckpointID: "0123456789abcdef0123456789abcdef", FileHash: checkpoint.FileHash([]byte("ct"))}
	good, _ := d.MarshalBody()
	frame := func(magic string, body []byte) []byte {
		raw := append([]byte(magic), binary.BigEndian.AppendUint32(nil, uint32(len(body)))...)
		raw = append(raw, body...)
		return append(raw, signWith(joiner, raw)...)
	}
	signed := frame("OCD1", good)
	if _, err := checkpoint.OpenDone(signed); err != nil {
		t.Fatal(err)
	}
	framing := map[string][]byte{
		"checkpoint magic": frame("OCK1", good),
		"truncated":        signed[:len(signed)-1],
		"extra byte":       append(bytes.Clone(signed), 0),
		"body_len 1025": func() []byte {
			b := make([]byte, 72)
			copy(b, "OCD1")
			binary.BigEndian.PutUint32(b[4:], 1025)
			return b
		}(),
		"too long body": frame("OCD1", append(bytes.Clone(good), bytes.Repeat([]byte(" "), 1025-len(good))...)),
	}
	for name, raw := range framing {
		if _, err := checkpoint.OpenDone(raw); !errors.Is(err, checkpoint.ErrFraming) {
			t.Errorf("%s: got %v, want ErrFraming", name, err)
		}
	}
	h := wire.Hash([]byte("ct"))
	body := map[string][2]string{
		"type":                 {`"type":"ocm.checkpoint-done"`, `"type":"ocm.checkpoint"`},
		"v":                    {`"v":1`, `"v":2`},
		"v string":             {`"v":1`, `"v":"1"`},
		"unknown key":          {`"v":1`, `"v":1,"x":1`},
		"duplicate key":        {`"v":1`, `"v":1,"v":1`},
		"missing file_hash":    {`,"file_hash":"` + h + `"`, ``},
		"null file_hash":       {`"file_hash":"` + h + `"`, `"file_hash":null`},
		"file_hash malformed":  {`"file_hash":"sha256:`, `"file_hash":"sha512:`},
		"file_hash short":      {`"file_hash":"` + h, `"file_hash":"` + h[:len(h)-2]},
		"checkpoint_id upper":  {`"checkpoint_id":"0123456789abcdef`, `"checkpoint_id":"0123456789ABCDEF`},
		"checkpoint_id short":  {`"checkpoint_id":"0123456789abcdef0123456789abcdef"`, `"checkpoint_id":"0123456789abcdef0123456789abcde"`},
		"checkpoint_id number": {`"checkpoint_id":"0123456789abcdef0123456789abcdef"`, `"checkpoint_id":1`},
		"device_id":            {`"device_id":"`, `"device_id":"A`},
		"trailing data":        {`"}`, `"} {}`},
		"invalid UTF-8":        {`"v":1`, "\"v\":1,\"\xff\":1"},
	}
	for name, c := range body {
		t.Run(name, func(t *testing.T) {
			bad := replace(t, string(good), c[0], c[1])
			if _, err := checkpoint.OpenDone(frame("OCD1", []byte(bad))); !errors.Is(err, checkpoint.ErrMalformed) {
				t.Fatalf("got %v, want ErrMalformed for %s", err, bad)
			}
		})
	}
}
