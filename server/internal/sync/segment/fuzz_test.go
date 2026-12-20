package segment_test

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/binary"
	"encoding/json"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Fuzz targets of the segment and snapshot format (issue #383). The seeds are
// the segment and snapshot files of the format test vectors (package
// vectors). Without -fuzz, go test runs only the seeds; to fuzz one target:
//
//	go test ./internal/sync/segment/ -run NONE -fuzz FuzzParse -fuzztime 1m
//
// All keys are the public test-only keys of the vectors.

// vectorFiles returns the segment and snapshot files of the vector folder.
func vectorFiles(f *testing.F) [][]byte {
	f.Helper()
	var out [][]byte
	dir := vectors.FolderDir()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !(strings.HasSuffix(p, ".seg") || strings.HasSuffix(p, ".snap")) {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		out = append(out, vectors.Read(f, "folder/"+filepath.ToSlash(rel)))
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	if len(out) == 0 {
		f.Fatal("no segment vectors found")
	}
	return out
}

// frame builds a file around header and ciphertext with a zero signature.
func frame(header, ct []byte) []byte {
	out := append([]byte(segment.Magic), binary.BigEndian.AppendUint32(nil, uint32(len(header)))...)
	out = append(out, header...)
	out = append(out, ct...)
	return append(out, make([]byte, ed25519.SignatureSize)...)
}

// FuzzParse feeds arbitrary files to the reader. Parse must split exactly
// the bytes it got, and no later step may panic on what Parse accepts.
func FuzzParse(f *testing.F) {
	for _, raw := range vectorFiles(f) {
		f.Add(raw)
		f.Add(raw[:len(raw)-1])
		f.Add(raw[:12])
	}
	f.Add([]byte(segment.Magic))
	f.Add(frame([]byte("{}"), make([]byte, chacha20poly1305.Overhead)))
	pub := vectors.KeyPair(vectors.Admin).SignPub()
	f.Fuzz(func(t *testing.T, raw []byte) {
		fr, err := segment.Parse(raw)
		if err != nil {
			return
		}
		if len(fr.Header) == 0 || len(fr.Header) > segment.MaxHeader ||
			len(fr.Ciphertext) < chacha20poly1305.Overhead || len(fr.Ciphertext) > segment.MaxCiphertext {
			t.Fatalf("Parse accepted header of %d and ciphertext of %d bytes", len(fr.Header), len(fr.Ciphertext))
		}
		if !bytes.Equal(fr.Raw, raw) {
			t.Fatal("Raw is not the parsed file")
		}
		want := append([]byte(segment.Magic), binary.BigEndian.AppendUint32(nil, uint32(len(fr.Header)))...)
		want = append(append(want, fr.Header...), fr.Ciphertext...)
		if !bytes.Equal(want, raw[:len(raw)-ed25519.SignatureSize]) {
			t.Fatal("header and ciphertext do not make up the signed part of the file")
		}
		if fr.Hash() != wire.Hash(raw) {
			t.Fatal("Hash is not the hash of the file")
		}
		_ = fr.Verify(pub)
		if h, err := fr.SegmentHeader(); err == nil {
			if plain, err := fr.Open(vectors.ScopeKey(h.Scope, h.Epoch), h.Nonce); err == nil {
				_, _ = segment.DecodeOps(plain)
			}
		}
		if h, err := fr.SnapshotHeader(); err == nil {
			_, _ = fr.Open(vectors.ScopeKey(h.Scope, h.Epoch), h.Nonce)
		}
	})
}

// FuzzHeader feeds arbitrary header bytes to both header decoders. A header
// they accept is written again by the writer's encoding (Seal uses
// json.Marshal) and must read back as the same value.
func FuzzHeader(f *testing.F) {
	for _, raw := range vectorFiles(f) {
		fr, err := segment.Parse(raw)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(fr.Header)
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"type":"snapshot","streams":{}}`))
	ct := make([]byte, chacha20poly1305.Overhead)
	f.Fuzz(func(t *testing.T, hdr []byte) {
		if len(hdr) == 0 || len(hdr) > segment.MaxHeader {
			return
		}
		fr, err := segment.Parse(frame(hdr, ct))
		if err != nil {
			t.Fatalf("framing of a %d-byte header rejected: %v", len(hdr), err)
		}
		if h, err := fr.SegmentHeader(); err == nil {
			enc, err := json.Marshal(h)
			if err != nil {
				t.Fatalf("accepted segment header does not encode: %v", err)
			}
			back, err := mustParse(t, enc, ct).SegmentHeader()
			if err != nil || !reflect.DeepEqual(back, h) {
				t.Fatalf("segment header %s reads back as %+v (%v), want %+v", enc, back, err, h)
			}
		}
		if h, err := fr.SnapshotHeader(); err == nil {
			enc, err := json.Marshal(h)
			if err != nil {
				t.Fatalf("accepted snapshot header does not encode: %v", err)
			}
			back, err := mustParse(t, enc, ct).SnapshotHeader()
			if err != nil || !reflect.DeepEqual(back, h) {
				t.Fatalf("snapshot header %s reads back as %+v (%v), want %+v", enc, back, err, h)
			}
		}
	})
}

func mustParse(t *testing.T, hdr, ct []byte) *segment.Frame {
	t.Helper()
	fr, err := segment.Parse(frame(hdr, ct))
	if err != nil {
		t.Fatal(err)
	}
	return fr
}

// FuzzOpen encrypts arbitrary bytes as the compressed payload, so the fuzzer
// reaches the decompression behind the AEAD. What Open accepts must be the
// single gzip member of the payload, within the size limit, and survive a
// Seal and Open cycle.
func FuzzOpen(f *testing.F) {
	key := vectors.ScopeKey(db.ScopeMembersCore, 1)
	nonce := vectors.Nonce("fuzz open")
	n, err := wire.DecodeB64(nonce)
	if err != nil {
		f.Fatal(err)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		f.Fatal(err)
	}
	hdr := []byte(`{"fuzz":true}`)
	for _, raw := range vectorFiles(f) {
		fr, err := segment.Parse(raw)
		if err != nil {
			f.Fatal(err)
		}
		var h struct {
			Scope db.Scope `json:"scope"`
			Epoch uint64   `json:"epoch"`
			Nonce string   `json:"nonce"`
		}
		if err := json.Unmarshal(fr.Header, &h); err != nil {
			f.Fatal(err)
		}
		vn, err := wire.DecodeB64(h.Nonce)
		if err != nil {
			f.Fatal(err)
		}
		va, err := chacha20poly1305.NewX(vectors.ScopeKey(h.Scope, h.Epoch))
		if err != nil {
			f.Fatal(err)
		}
		gz, err := va.Open(nil, vn, fr.Ciphertext, fr.Header)
		if err != nil {
			f.Fatal(err)
		}
		f.Add(gz)
	}
	f.Add(gzipped(f, []byte("[]")))
	f.Add(append(gzipped(f, []byte("[]")), gzipped(f, []byte("[]"))...))
	f.Add([]byte{})
	priv := vectors.KeyPair(vectors.Admin).Sign
	f.Fuzz(func(t *testing.T, gz []byte) {
		ct := aead.Seal(nil, n, gz, hdr)
		fr, err := segment.Parse(frame(hdr, ct))
		if err != nil {
			t.Fatal(err)
		}
		plain, err := fr.Open(key, nonce)
		if err != nil {
			return
		}
		if len(plain) > segment.MaxPlaintext {
			t.Fatalf("Open returned %d bytes, above the limit", len(plain))
		}
		r, err := gzip.NewReader(bytes.NewReader(gz))
		if err != nil {
			t.Fatalf("Open accepted a payload gzip rejects: %v", err)
		}
		r.Multistream(false)
		var want bytes.Buffer
		if _, err := want.ReadFrom(r); err != nil || !bytes.Equal(want.Bytes(), plain) {
			t.Fatalf("Open returned other bytes than the gzip member (%v)", err)
		}
		_, _ = segment.DecodeOps(plain)

		file, err := segment.Seal(json.RawMessage(hdr), nonce, plain, key, priv)
		if err != nil {
			t.Fatalf("Seal of accepted plaintext: %v", err)
		}
		back, err := segment.Parse(file)
		if err != nil {
			t.Fatal(err)
		}
		got, err := back.Open(key, nonce)
		if err != nil || !bytes.Equal(got, plain) {
			t.Fatalf("Seal and Open changed the plaintext (%v)", err)
		}
	})
}

func gzipped(f *testing.F, b []byte) []byte {
	f.Helper()
	var buf bytes.Buffer
	w := gzip.NewWriter(&buf)
	if _, err := w.Write(b); err != nil {
		f.Fatal(err)
	}
	if err := w.Close(); err != nil {
		f.Fatal(err)
	}
	return buf.Bytes()
}

// FuzzDecodeOps feeds arbitrary plaintexts to the strict ops decoder. Ops it
// accepts must encode again with the writer's encoding, and that encoding
// must be stable: decoding and encoding it once more gives the same bytes.
func FuzzDecodeOps(f *testing.F) {
	for _, s := range []string{
		`[]`, `[{"t":"members","pk":{"id":"a"},"hlc":"019a00060000-0000","set":{"name":"A","n":1,"f":1.5,"b":true,"x":null}}]`,
		`[{"t":"members","pk":{"id":"a"},"hlc":"019a00060000-0000","set":{},"purge":["*"]}]`,
		`[{"t":"m","pk":{},"hlc":"","set":{},"set":{}}]`, `[{"t":"m","extra":1}]`, `[{"t":"m"}] []`,
		`[{"t":"m","pk":{"id":1.0},"hlc":"","set":{"a":1e2,"b":12345678901234567890}}]`,
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, plain []byte) {
		ops, err := segment.DecodeOps(plain)
		if err != nil {
			return
		}
		enc, err := segment.EncodeOps(ops)
		if err != nil {
			t.Fatalf("ops accepted from %q do not encode: %v", plain, err)
		}
		back, err := segment.DecodeOps(enc)
		if err != nil {
			t.Fatalf("encoded ops %q are rejected: %v", enc, err)
		}
		enc2, err := segment.EncodeOps(back)
		if err != nil || !bytes.Equal(enc, enc2) {
			t.Fatalf("encoding of %q is not stable: %q (%v)", enc, enc2, err)
		}
	})
}
