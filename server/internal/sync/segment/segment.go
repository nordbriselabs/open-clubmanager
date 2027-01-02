// Package segment implements the file format of change segments and
// snapshots (docs/sync-protocol.md §11, §15.1):
//
//	magic       4 bytes   "OCM1"
//	hdr_len     4 bytes   big-endian uint32
//	header      hdr_len bytes, UTF-8 JSON
//	ciphertext  remaining bytes minus 64
//	signature   64 bytes  Ed25519 over (magic || hdr_len || header || ciphertext)
//
// The ciphertext is XChaCha20-Poly1305 under K(scope, epoch) with the exact
// header bytes as associated data; the plaintext is gzip-compressed JSON.
// The package knows nothing about ACLs or the database: callers decide which
// key and which public key apply.
package segment

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Limits of §11.2, enforced before allocating or decompressing.
const (
	Magic         = "OCM1"
	MaxHeader     = 64 << 10
	MaxCiphertext = 16 << 20
	MaxPlaintext  = 64 << 20

	prefixLen = 8
	sigLen    = ed25519.SignatureSize

	// MaxFile is the size of the largest file that Parse accepts.
	MaxFile = prefixLen + MaxHeader + MaxCiphertext + sigLen
)

const (
	// SnapshotType is the "type" of a snapshot header.
	SnapshotType = "snapshot"
	// UnverifiedSnapshotType is the "type" of a snapshot that hands a state which
	// cannot be checked over to one new device (ADR 0014, section 4). For everything
	// else, and for every other device, it is no valid snapshot. Nothing writes or uses
	// one yet.
	UnverifiedSnapshotType = "snapshot-unverified"
)

var (
	// ErrMalformed is returned for files that violate the framing, the size
	// limits or the header schema. A file that is still being synced by a
	// cloud client usually fails here or at the signature.
	ErrMalformed = errors.New("segment: malformed")
	// ErrBadSignature is returned when the signature does not verify.
	ErrBadSignature = errors.New("segment: signature does not verify")
	// ErrDecrypt is returned when the AEAD tag does not verify.
	ErrDecrypt = errors.New("segment: decryption failed")
	// ErrTooLarge is returned by Seal and CheckSize for content that no device would
	// read, as it is beyond a limit of §11.2.
	ErrTooLarge = errors.New("segment: too large")
)

// Limits are the sizes a file is written up to. Zero, or more than a limit of §11.2,
// means that limit: no other device reads beyond it. Only tests lower them.
type Limits struct{ Plaintext, Ciphertext int }

func (l Limits) plaintext() int  { return within(l.Plaintext, MaxPlaintext) }
func (l Limits) ciphertext() int { return within(l.Ciphertext, MaxCiphertext) }

func within(n, limit int) int {
	if n <= 0 {
		return limit
	}
	return min(n, limit)
}

// Header is the header of a change segment (§11.1).
type Header struct {
	ClubID     string   `json:"club_id"`
	DeviceID   string   `json:"device_id"`
	Scope      db.Scope `json:"scope"`
	Seq        uint64   `json:"seq"`
	Prev       *string  `json:"prev"`
	Epoch      uint64   `json:"epoch"`
	ACLVersion uint64   `json:"acl_version"`
	Schema     int      `json:"schema"`
	Nonce      string   `json:"nonce"`
	HLCMin     string   `json:"hlc_min"`
	HLCMax     string   `json:"hlc_max"`
}

// Frontier is a stream position in a snapshot (§15.1): the last included
// seq and the complete-file hash of that segment (nil for seq 0).
type Frontier struct {
	Seq  uint64  `json:"seq"`
	Hash *string `json:"hash"`
}

// SnapshotHeader is the header of a snapshot (§15.1): a segment header with
// "type" (SnapshotType or UnverifiedSnapshotType) and "streams" instead of
// seq/prev. The spec leaves the remaining fields open; HLC is the snapshot's
// timestamp, also in its file name.
type SnapshotHeader struct {
	Type       string              `json:"type"`
	ClubID     string              `json:"club_id"`
	DeviceID   string              `json:"device_id"`
	Scope      db.Scope            `json:"scope"`
	Streams    map[string]Frontier `json:"streams"`
	Epoch      uint64              `json:"epoch"`
	ACLVersion uint64              `json:"acl_version"`
	Schema     int                 `json:"schema"`
	Nonce      string              `json:"nonce"`
	HLC        string              `json:"hlc"`
}

// Frame is a parsed, not yet verified file.
type Frame struct {
	Raw        []byte
	Header     []byte
	Ciphertext []byte
	signed     []byte
	sig        []byte
}

// Hash returns "sha256:<b64>" of the complete file, as used in prev,
// cutoffs and snapshot frontiers.
func (f *Frame) Hash() string { return wire.Hash(f.Raw) }

// Parse checks the framing and the size limits of a file.
func Parse(raw []byte) (*Frame, error) {
	if len(raw) < prefixLen+sigLen || string(raw[:4]) != Magic {
		return nil, fmt.Errorf("%w: framing", ErrMalformed)
	}
	n := binary.BigEndian.Uint32(raw[4:8])
	if n == 0 || n > MaxHeader {
		return nil, fmt.Errorf("%w: header length %d", ErrMalformed, n)
	}
	if uint64(len(raw)) < uint64(prefixLen)+uint64(n)+sigLen {
		return nil, fmt.Errorf("%w: truncated", ErrMalformed)
	}
	end := len(raw) - sigLen
	ct := raw[prefixLen+int(n) : end]
	if len(ct) > MaxCiphertext {
		return nil, fmt.Errorf("%w: ciphertext of %d bytes", ErrMalformed, len(ct))
	}
	if len(ct) < chacha20poly1305.Overhead {
		return nil, fmt.Errorf("%w: ciphertext too short", ErrMalformed)
	}
	return &Frame{
		Raw:        raw,
		Header:     raw[prefixLen : prefixLen+int(n)],
		Ciphertext: ct,
		signed:     raw[:end],
		sig:        raw[end:],
	}, nil
}

// Verify checks the signature with the author's public key.
func (f *Frame) Verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, f.signed, f.sig) {
		return ErrBadSignature
	}
	return nil
}

// SegmentHeader decodes the header as a change segment header.
func (f *Frame) SegmentHeader() (*Header, error) {
	var h Header
	if err := wire.DecodeStrict(f.Header, &h); err != nil {
		return nil, fmt.Errorf("%w: header: %v", ErrMalformed, err)
	}
	if err := h.check(); err != nil {
		return nil, err
	}
	return &h, nil
}

func (h *Header) check() error {
	bad := func(format string, args ...any) error {
		return fmt.Errorf("%w: header: "+format, append([]any{ErrMalformed}, args...)...)
	}
	switch {
	case !layout.ValidDeviceID(h.DeviceID):
		return bad("device_id")
	case !layout.ValidScope(h.Scope):
		return bad("scope")
	case h.Seq == 0:
		return bad("seq 0")
	case (h.Seq == 1) != (h.Prev == nil):
		return bad("prev must be null exactly for seq 1")
	case h.Epoch == 0 || h.ACLVersion == 0 || h.Schema < 1:
		return bad("epoch, acl_version or schema")
	}
	if h.Prev != nil {
		if _, err := wire.ParseHash(*h.Prev); err != nil {
			return bad("prev: %v", err)
		}
	}
	if err := checkNonce(h.Nonce); err != nil {
		return err
	}
	lo, err1 := hlc.Parse(h.HLCMin)
	hi, err2 := hlc.Parse(h.HLCMax)
	if err1 != nil || err2 != nil || lo.Compare(hi) > 0 {
		return bad("hlc range")
	}
	return nil
}

// SnapshotHeader decodes the header as that of an ordinary snapshot. It refuses every
// other type, UnverifiedSnapshotType too, so that code that does not think of that one
// never takes it for a verified state.
func (f *Frame) SnapshotHeader() (*SnapshotHeader, error) { return f.snapshotHeader(SnapshotType) }

// UnverifiedSnapshotHeader decodes the header as that of a snapshot of the type
// UnverifiedSnapshotType, and refuses every other type. Only a device whose checkpoint
// pins exactly this file may use it (ADR 0014, section 4).
func (f *Frame) UnverifiedSnapshotHeader() (*SnapshotHeader, error) {
	return f.snapshotHeader(UnverifiedSnapshotType)
}

func (f *Frame) snapshotHeader(typ string) (*SnapshotHeader, error) {
	var h SnapshotHeader
	if err := wire.DecodeStrict(f.Header, &h); err != nil {
		return nil, fmt.Errorf("%w: header: %v", ErrMalformed, err)
	}
	bad := func(format string, args ...any) (*SnapshotHeader, error) {
		return nil, fmt.Errorf("%w: snapshot header: "+format, append([]any{ErrMalformed}, args...)...)
	}
	switch {
	case h.Type != typ:
		return bad("type %q", h.Type)
	case !layout.ValidDeviceID(h.DeviceID):
		return bad("device_id")
	case !layout.ValidScope(h.Scope):
		return bad("scope")
	case h.Epoch == 0 || h.ACLVersion == 0 || h.Schema < 1:
		return bad("epoch, acl_version or schema")
	case h.Streams == nil:
		return bad("streams missing")
	}
	if _, err := hlc.Parse(h.HLC); err != nil {
		return bad("hlc")
	}
	for id, fr := range h.Streams {
		if !layout.ValidDeviceID(id) {
			return bad("stream %q", id)
		}
		// No stream gets that long, and no device could store the position.
		if fr.Seq > math.MaxInt64 || (fr.Seq == 0) != (fr.Hash == nil) {
			return bad("frontier of %s", id)
		}
		if fr.Hash != nil {
			if _, err := wire.ParseHash(*fr.Hash); err != nil {
				return bad("frontier of %s: %v", id, err)
			}
		}
	}
	if err := checkNonce(h.Nonce); err != nil {
		return nil, err
	}
	return &h, nil
}

func checkNonce(s string) error {
	n, err := wire.DecodeB64(s)
	if err != nil || len(n) != chacha20poly1305.NonceSizeX {
		return fmt.Errorf("%w: header: nonce", ErrMalformed)
	}
	return nil
}

// Open decrypts the ciphertext with key, using the header bytes as
// associated data, and decompresses it. The nonce is taken from the header,
// which the caller has decoded and checked before.
func (f *Frame) Open(key []byte, nonceB64 string) ([]byte, error) {
	nonce, err := wire.DecodeB64(nonceB64)
	if err != nil || len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, fmt.Errorf("%w: nonce", ErrMalformed)
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	gz, err := aead.Open(nil, nonce, f.Ciphertext, f.Header)
	if err != nil {
		return nil, ErrDecrypt
	}
	return gunzip(gz)
}

// gunzip decompresses data and fails once the output exceeds MaxPlaintext.
func gunzip(data []byte) ([]byte, error) {
	br := bytes.NewReader(data)
	r, err := gzip.NewReader(br)
	if err != nil {
		return nil, fmt.Errorf("%w: gzip: %v", ErrMalformed, err)
	}
	r.Multistream(false)
	out, err := io.ReadAll(io.LimitReader(r, MaxPlaintext+1))
	if err != nil {
		return nil, fmt.Errorf("%w: gzip: %v", ErrMalformed, err)
	}
	if len(out) > MaxPlaintext {
		return nil, fmt.Errorf("%w: plaintext exceeds %d bytes", ErrMalformed, MaxPlaintext)
	}
	// Trailing bytes after the gzip member would be data the signature
	// covers but no reader sees.
	if br.Len() > 0 {
		return nil, fmt.Errorf("%w: trailing data after gzip stream", ErrMalformed)
	}
	return out, nil
}

// NewNonce returns a fresh 24-byte nonce from the OS CSPRNG in b64 form
// (§11.2: never derived from seq or device_id).
func NewNonce() (string, error) {
	n := make([]byte, chacha20poly1305.NonceSizeX)
	if _, err := rand.Read(n); err != nil {
		return "", err
	}
	return wire.EncodeB64(n), nil
}

// Seal builds a complete file: it encodes header (whose nonce must be set,
// see NewNonce), compresses and encrypts plaintext under key with the header
// bytes as associated data, and signs the result.
// Content beyond a limit of §11.2 is an ErrTooLarge.
func Seal(header any, nonceB64 string, plaintext, key []byte, priv ed25519.PrivateKey) ([]byte, error) {
	return Limits{}.Seal(header, nonceB64, plaintext, key, priv)
}

// Seal is the function Seal with the limits l.
func (l Limits) Seal(header any, nonceB64 string, plaintext, key []byte, priv ed25519.PrivateKey) ([]byte, error) {
	hdr, err := json.Marshal(header)
	if err != nil {
		return nil, err
	}
	if len(hdr) > MaxHeader {
		return nil, fmt.Errorf("%w: header of %d bytes", ErrTooLarge, len(hdr))
	}
	nonce, err := wire.DecodeB64(nonceB64)
	if err != nil || len(nonce) != chacha20poly1305.NonceSizeX {
		return nil, errors.New("segment: invalid nonce")
	}
	gz, err := l.compress(plaintext)
	if err != nil {
		return nil, err
	}
	aead, err := chacha20poly1305.NewX(key)
	if err != nil {
		return nil, err
	}
	ct := aead.Seal(nil, nonce, gz, hdr)
	out := make([]byte, 0, prefixLen+len(hdr)+len(ct)+sigLen)
	out = append(out, Magic...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(hdr)))
	out = append(out, hdr...)
	out = append(out, ct...)
	return append(out, ed25519.Sign(priv, out)...), nil
}

// CheckSize returns an ErrTooLarge if Seal would for plaintext, whatever the header. It
// compresses only what may be beyond the limit of the ciphertext.
func (l Limits) CheckSize(plaintext []byte) error {
	// Content that does not compress grows by 5 bytes per block of almost 64 KiB and by
	// the frame of gzip.
	if n := len(plaintext); n <= l.plaintext() && n+n/1000+1024 <= l.ciphertext() {
		return nil
	}
	_, err := l.compress(plaintext)
	return err
}

// compress returns the gzip of plaintext that Seal encrypts, or an ErrTooLarge.
func (l Limits) compress(plaintext []byte) ([]byte, error) {
	if len(plaintext) > l.plaintext() {
		return nil, fmt.Errorf("%w: plaintext of %d bytes", ErrTooLarge, len(plaintext))
	}
	var gz bytes.Buffer
	w, err := gzip.NewWriterLevel(&gz, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(plaintext); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	if n := gz.Len() + chacha20poly1305.Overhead; n > l.ciphertext() {
		return nil, fmt.Errorf("%w: ciphertext of %d bytes", ErrTooLarge, n)
	}
	return gz.Bytes(), nil
}

// EncodeOps returns the plaintext of a segment: the JSON array of ops.
func EncodeOps(ops []op.Op) ([]byte, error) { return json.Marshal(ops) }

// DecodeOps parses the plaintext of a segment strictly (§3): invalid UTF-8,
// duplicate keys, unknown fields and trailing data are rejected, and so is
// a number in pk or set that is neither an int64 nor a finite float64 (§10,
// op.ErrNumber).
func DecodeOps(plain []byte) ([]op.Op, error) {
	var ops []op.Op
	if err := wire.DecodeStrict(plain, &ops); err != nil {
		return nil, fmt.Errorf("%w: ops: %v", ErrMalformed, err)
	}
	for i := range ops {
		if err := op.NormalizeMap(ops[i].PK); err != nil {
			return nil, fmt.Errorf("%w: op %d pk: %w", ErrMalformed, i, err)
		}
		if err := op.NormalizeMap(ops[i].Set); err != nil {
			return nil, fmt.Errorf("%w: op %d set: %w", ErrMalformed, i, err)
		}
	}
	return ops, nil
}

// SchemaVersion is this app's sync schema version (§16). It is written into
// every segment and snapshot header; files with a higher version wait until
// the app is updated. Every migration that changes a synced table must raise
// it and add an upcaster (package engine).
//
// History: 1 first version; 2 adds members.gender (#292); 3 adds
// tasks.linked_event_id (#294); 4 adds group_qualification_rules (#295);
// 5 adds the event category assembly with the tables assemblies and
// assembly_agenda_items (#318); 6 adds assemblies.voting_min_age (#320);
// 7 adds assemblies.quorum_kind and quorum_value (#321); 8 adds
// assembly_resolutions (#322); 9 adds purge ops and purge marks in
// snapshots (#337, ADR 0004; replica.PurgeSchema); 10 adds
// tasks.linked_inventory_id (#472); 11 adds
// assembly_resolutions.election_role_id and election_member_id (#323).
const SchemaVersion = 11
