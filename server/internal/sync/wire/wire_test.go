package wire

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
)

func TestB64(t *testing.T) {
	b := []byte{0xfb, 0xff, 0x01}
	s := EncodeB64(b)
	if s != "-_8B" {
		t.Fatalf("EncodeB64 = %q", s)
	}
	for _, bad := range []string{"+/8B", "-_8B==", "-_9", "-_8B!"} {
		if _, err := DecodeB64(bad); err == nil {
			t.Errorf("DecodeB64(%q) accepted", bad)
		}
	}
}

func TestHash(t *testing.T) {
	h := Hash([]byte("abc"))
	if h != "sha256:ungWv48Bz-pBQUDeXa4iI7ADYaOWF3qctBD_YfIAFa0" {
		t.Fatalf("Hash = %s", h)
	}
	sum, err := ParseHash(h)
	if err != nil || FormatHash(sum) != h {
		t.Fatalf("ParseHash: %v", err)
	}
	for _, bad := range []string{"sha1:abc", "sha256:", "sha256:AAAA", "ungWv48Bz-pBQUDeXa4iI7ADYaOWF3qctBD_YfIAFa0"} {
		if _, err := ParseHash(bad); err == nil {
			t.Errorf("ParseHash(%q) accepted", bad)
		}
	}
}

func TestSignVerify(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	other, _, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte(`{"a":1}`)
	sig := Sign(priv, data)
	if err := Verify(pub, data, sig); err != nil {
		t.Fatal(err)
	}
	if err := Verify(pub, data, append(sig, '\n')); err != nil {
		t.Errorf("trailing newline: %v", err)
	}
	for name, err := range map[string]error{
		"other key":     Verify(other, data, sig),
		"other data":    Verify(pub, []byte(`{"a":2}`), sig),
		"empty sig":     Verify(pub, data, nil),
		"garbage sig":   Verify(pub, data, []byte("not base64!")),
		"short pub key": Verify(pub[:31], data, sig),
	} {
		if !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestDecodeStrict(t *testing.T) {
	var v struct {
		A int `json:"a"`
	}
	if err := DecodeStrict([]byte(` {"a": 1} `), &v); err != nil || v.A != 1 {
		t.Fatalf("valid: %v", err)
	}
	for _, bad := range []string{`{"a":1,"b":2}`, `{"a":1}{"a":2}`, `{"a":1} x`, `{"a":"1"}`, ``} {
		if err := DecodeStrict([]byte(bad), &v); err == nil {
			t.Errorf("DecodeStrict(%q) accepted", bad)
		}
	}
}

func TestDecodeStrictRejectsDuplicatesAndBadUTF8(t *testing.T) {
	var v map[string]any
	for _, in := range []string{
		`{"a": 1, "a": 2}`,
		`{"x": {"b": [1, {"c": 1, "c": 2}]}}`,
		"{\"a\": \"\xff\"}",
	} {
		if err := DecodeStrict([]byte(in), &v); err == nil {
			t.Errorf("accepted %q", in)
		}
	}
	for _, in := range []string{`{"a": {"a": 1}, "b": [{"a": 1}, {"a": 2}]}`, `{"a": [], "b": {}}`} {
		if err := DecodeStrict([]byte(in), &v); err != nil {
			t.Errorf("rejected %q: %v", in, err)
		}
	}
}

// TestB64RejectsLineBreaks: encoding/base64 skips CR and LF even in strict
// mode, which gave one value several spellings (#421). Every b64 value, hash,
// public key and signature must reject them anywhere in the value.
func TestB64RejectsLineBreaks(t *testing.T) {
	valid := EncodeB64([]byte{0xfb, 0xff, 0x01, 0x02, 0x03, 0x04})
	bad := append([]string{"\n", "\r", "\r\n", "\n\n", " ", "\t", valid + " ", "\t" + valid}, withLineBreaks(valid)...)
	for _, v := range bad {
		if _, err := DecodeB64(v); err == nil {
			t.Errorf("DecodeB64(%q) accepted", v)
		}
	}
	if b, err := DecodeB64(valid); err != nil || EncodeB64(b) != valid {
		t.Fatalf("DecodeB64(%q) = %x, %v", valid, b, err)
	}
	if b, err := DecodeB64(""); err != nil || len(b) != 0 {
		t.Fatalf("DecodeB64(empty) = %x, %v", b, err)
	}
}

func TestParseHashRejectsLineBreaks(t *testing.T) {
	h := Hash([]byte("abc"))
	bad := []string{"sha256:000000\r0000000000000000000000000000000000000"}
	for _, v := range withLineBreaks(h[len(HashPrefix):]) {
		bad = append(bad, HashPrefix+v)
	}
	for _, v := range bad {
		if _, err := ParseHash(v); err == nil {
			t.Errorf("ParseHash(%q) accepted", v)
		}
	}
}

func TestParsePublicKeyRejectsLineBreaks(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	valid := EncodeB64(pub)
	if _, err := ParsePublicKey(valid); err != nil {
		t.Fatal(err)
	}
	bad := append([]string{"00000000000000000000000000000000000000000\r00"}, withLineBreaks(valid)...)
	for _, v := range bad {
		if _, err := ParsePublicKey(v); err == nil {
			t.Errorf("ParsePublicKey(%q) accepted", v)
		}
	}
}

// TestVerifyLineBreaks: white space around the signature is still ignored,
// since editors and sync clients may add a trailing newline; a line break
// inside the value is not.
func TestVerifyLineBreaks(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	data := []byte(`{"a":1}`)
	sig := string(Sign(priv, data))
	for _, ok := range []string{sig, sig + "\n", sig + "\r\n", "\n" + sig, " " + sig + " \r\n"} {
		if err := Verify(pub, data, []byte(ok)); err != nil {
			t.Errorf("Verify(%q): %v", ok, err)
		}
	}
	mid := len(sig) / 2
	for _, bad := range []string{
		sig[:mid] + "\r" + sig[mid:],
		sig[:mid] + "\n" + sig[mid:],
		sig[:mid] + "\r\n" + sig[mid:],
		sig[:1] + "\n" + sig[1:] + "\n",
	} {
		if err := Verify(pub, data, []byte(bad)); !errors.Is(err, ErrBadSignature) {
			t.Errorf("Verify(%q) = %v", bad, err)
		}
	}
}

// withLineBreaks returns v with CR, LF and CRLF at its start, in its middle
// and at its end.
func withLineBreaks(v string) []string {
	mid := len(v) / 2
	var out []string
	for _, br := range []string{"\r", "\n", "\r\n"} {
		out = append(out, br+v, v[:mid]+br+v[mid:], v+br)
	}
	return out
}
