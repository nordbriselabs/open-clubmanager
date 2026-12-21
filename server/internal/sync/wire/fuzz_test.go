package wire

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"testing"
)

// Fuzz targets of the encodings shared by all sync folder files (issue
// #383). Without -fuzz, go test runs only the seeds below, so every target is
// a quick regression test in CI. To fuzz one target for longer:
//
//	go test ./internal/sync/wire/ -run '^$' -fuzz '^FuzzDecodeB64$' -fuzztime 1m

func FuzzDecodeB64(f *testing.F) {
	for _, s := range []string{"", "AA", "AAE", "_-8", "AA==", "A+/B", "A", "AB", "ABC", " AA", "ABCDEFG"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		b, err := DecodeB64(s)
		if err != nil {
			return
		}
		// Exactly one encoding per value.
		if got := EncodeB64(b); got != s {
			t.Fatalf("DecodeB64(%q) accepted, but the value encodes as %q", s, got)
		}
	})
}

func FuzzParseHash(f *testing.F) {
	f.Add(Hash([]byte("x")))
	f.Add(Hash(nil))
	f.Add("sha256:")
	f.Add("sha256:" + EncodeB64(make([]byte, 31)))
	f.Add("SHA256:" + EncodeB64(make([]byte, 32)))
	f.Fuzz(func(t *testing.T, s string) {
		sum, err := ParseHash(s)
		if err != nil {
			return
		}
		if got := FormatHash(sum); got != s {
			t.Fatalf("ParseHash(%q) accepted, but the digest formats as %q", s, got)
		}
	})
}

func FuzzParsePublicKey(f *testing.F) {
	pub, _ := testKey()
	f.Add(EncodeB64(pub))
	f.Add(EncodeB64(pub[:31]))
	f.Add("")
	f.Fuzz(func(t *testing.T, s string) {
		k, err := ParsePublicKey(s)
		if err != nil {
			return
		}
		if len(k) != ed25519.PublicKeySize || EncodeB64(k) != s {
			t.Fatalf("ParsePublicKey(%q) returned %d bytes encoding as %q", s, len(k), EncodeB64(k))
		}
	})
}

// FuzzVerify feeds arbitrary data and signature files to Verify. A signature
// file is accepted only for the data it was made for, apart from surrounding
// white space.
func FuzzVerify(f *testing.F) {
	pub, priv := testKey()
	data := []byte(`{"type":"ocm.club"}`)
	sig := Sign(priv, data)
	f.Add(data, sig)
	f.Add(data, append(bytes.Clone(sig), '\n'))
	f.Add(data, sig[:len(sig)-1])
	f.Add([]byte{}, []byte{})
	f.Fuzz(func(t *testing.T, data, sigFile []byte) {
		if err := Verify(pub, data, sigFile); err != nil {
			return
		}
		// Ed25519 signatures are not malleable (RFC 8032 checks s < L), so
		// an accepted file must be the one Sign writes.
		if !bytes.Equal(bytes.TrimSpace(sigFile), Sign(priv, data)) {
			t.Fatalf("Verify accepted %q, which is not the signature Sign writes", sigFile)
		}
	})
}

// FuzzDecodeStrict checks that DecodeStrict accepts only valid JSON without
// duplicate keys or trailing data, and that what it accepts survives an
// encode and decode cycle unchanged.
func FuzzDecodeStrict(f *testing.F) {
	for _, s := range []string{
		`{}`, `[]`, `null`, `1`, `"a"`, `{"a":1,"b":[1,2,{"c":null}]}`,
		`{"a":1,"a":2}`, `{"a":{"b":1,"b":2}}`, `[{"a":1},{"a":2}]`,
		`{"a":1} {}`, `{"a":1}x`, "\"\xff\"", `{"a":1e999}`, `{"a":"\ud800"}`,
		`{"a":[[[[[]]]]],"b":{"c":{"d":{}}}}`, ` {"a" : 1 } `,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var v any
		if err := DecodeStrict(data, &v); err != nil {
			return
		}
		if !json.Valid(data) {
			t.Fatalf("DecodeStrict accepted invalid JSON %q", data)
		}
		enc, err := json.Marshal(v)
		if err != nil {
			t.Fatalf("value of %q does not encode: %v", data, err)
		}
		var back any
		if err := DecodeStrict(enc, &back); err != nil {
			t.Fatalf("re-encoded %q is rejected: %v", enc, err)
		}
		enc2, err := json.Marshal(back)
		if err != nil || !bytes.Equal(enc, enc2) {
			t.Fatalf("%q changes on a second cycle: %q (%v)", enc, enc2, err)
		}
	})
}

// FuzzDecodeStrictStruct decodes into a struct, as the readers of signed
// files do. Every object key it accepts must be exactly one of the field
// names; another spelling would be content that a strict implementation of
// §3 rejects or reads differently.
func FuzzDecodeStrictStruct(f *testing.F) {
	for _, s := range []string{
		`{"name":"a","n":1,"inner":{"x":true}}`, `{}`, `{"name":"a","name":"b"}`, `{"other":1}`,
		`{"inner":{"x":true,"x":false}}`, `null`,
	} {
		f.Add([]byte(s))
	}
	type inner struct {
		X bool `json:"x"`
	}
	type file struct {
		Name  string `json:"name"`
		N     int    `json:"n"`
		Inner *inner `json:"inner"`
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		var v file
		if err := DecodeStrict(data, &v); err != nil {
			return
		}
		var top map[string]json.RawMessage
		if err := json.Unmarshal(data, &top); err != nil {
			return // null: no keys
		}
		for k, raw := range top {
			if k != "name" && k != "n" && k != "inner" {
				t.Fatalf("DecodeStrict accepted key %q in %q", k, data)
			}
			if k != "inner" {
				continue
			}
			var in map[string]json.RawMessage
			if json.Unmarshal(raw, &in) == nil {
				for k2 := range in {
					if k2 != "x" {
						t.Fatalf("DecodeStrict accepted key %q in %q", k2, data)
					}
				}
			}
		}
	})
}

func testKey() (ed25519.PublicKey, ed25519.PrivateKey) {
	seed := sha256.Sum256([]byte("wire fuzz test key"))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv.Public().(ed25519.PublicKey), priv
}
