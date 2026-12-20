// Package checkpoint implements the file formats and the derived values of
// the enrollment checkpoint (ADR 0005, sections 2 to 4; docs/sync-protocol.md
// §6 and §8.4):
//
//   - the checkpoint body ("ocm.checkpoint" v1) and the completion note body
//     ("ocm.checkpoint-done" v1), each with a strict decoder;
//   - the frames "OCK1" and "OCD1": magic, big-endian body_len, body and an
//     Ed25519 signature over (magic || body_len || body);
//   - age encryption of the checkpoint plaintext to exactly one X25519
//     recipient and decryption with the own identity, with the size limits;
//   - the confirmation code and the receipt, compared in constant time.
//
// The package knows nothing about the ACL, the database or the transport:
// callers decide which keys apply and in which order the checks of ADR 0005
// section 5 run.
//
// Errors fall into the groups the deviations of ADR 0005 section 7 tell
// apart: ErrTooLarge, ErrDecrypt and ErrFraming may mean that a file is still
// being synced, ErrMalformed means a complete file that an honest admin
// never writes, and ErrBadSignature a signature that does not verify.
package checkpoint

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Values of the checkpoint body (ADR 0005, section 2).
const (
	Type    = "ocm.checkpoint"
	Version = 1

	// KindSnapshot starts a scope from a pinned snapshot, KindStreams from
	// stream floors only (no valid snapshot in the folder).
	KindSnapshot = "snapshot"
	KindStreams  = "streams"

	// NonceSize is the size of the random nonce in the body.
	NonceSize = 32
	// IDSize is the number of random bytes of a checkpoint id (32 lowercase
	// hex characters in the file name).
	IDSize = 16
)

var (
	// ErrTooLarge is returned when a file is larger than its limit, by the
	// size the transport reports or by the bytes read.
	ErrTooLarge = errors.New("checkpoint: file too large")
	// ErrDecrypt is returned when age decryption with the own identity
	// fails.
	ErrDecrypt = errors.New("checkpoint: decryption failed")
	// ErrFraming is returned for a plaintext or note that violates the
	// framing: magic, body_len limit or exact length.
	ErrFraming = errors.New("checkpoint: framing")
	// ErrMalformed is returned for a body that fails the strict decoder or
	// the field rules: invalid UTF-8, duplicate, unknown or missing keys,
	// wrong types, trailing data, wrong type or v, malformed values.
	ErrMalformed = errors.New("checkpoint: malformed body")
	// ErrBadSignature is returned when the signature does not verify.
	ErrBadSignature = errors.New("checkpoint: signature does not verify")
)

// Checkpoint is the content of an enrollment checkpoint (ADR 0005,
// section 2).
type Checkpoint struct {
	ClubID      string
	RootSignPub ed25519.PublicKey
	// DeviceID is the joining device, Author the approving admin device.
	DeviceID    string
	RequestHash [32]byte
	Author      string
	CreatedHLC  string
	Nonce       [NonceSize]byte
	ACL         ACLRef
	Scopes      map[db.Scope]Scope
}

// ACLRef names the ACL version that admits the new device and the SHA-256 of
// its exact bytes.
type ACLRef struct {
	Version uint64
	Hash    [32]byte
}

// Scope is the starting state of one readable scope.
type Scope struct {
	// Kind is KindSnapshot (Snapshot set) or KindStreams (Snapshot nil).
	Kind      string
	Snapshot  *SnapshotRef
	Frontiers map[string]Floor
}

// SnapshotRef names the pinned snapshot: its path, which parses as a
// snapshot of the scope (§6), and the SHA-256 of the complete file.
type SnapshotRef struct {
	Path string
	Hash [32]byte
}

// Floor is the position a stream must reach: the sequence number and the
// complete-file hash of that segment, nil exactly for sequence 0.
type Floor struct {
	Seq  uint64
	Hash *[32]byte
}

// The JSON form of the body. Field order is the order of ADR 0005; map keys
// are sorted by encoding/json.
type wireCheckpoint struct {
	Type        string               `json:"type"`
	V           int                  `json:"v"`
	ClubID      string               `json:"club_id"`
	RootSignPub string               `json:"root_sign_pub"`
	DeviceID    string               `json:"device_id"`
	RequestHash string               `json:"request_hash"`
	Author      string               `json:"author"`
	CreatedHLC  string               `json:"created_hlc"`
	Nonce       string               `json:"nonce"`
	ACL         wireACL              `json:"acl"`
	Scopes      map[string]wireScope `json:"scopes"`
}

type wireACL struct {
	Version uint64 `json:"version"`
	Hash    string `json:"hash"`
}

type wireScope struct {
	Kind      string               `json:"kind"`
	Snapshot  *wireSnapshot        `json:"snapshot"`
	Frontiers map[string]wireFloor `json:"frontiers"`
}

type wireSnapshot struct {
	Path string `json:"path"`
	Hash string `json:"hash"`
}

type wireFloor struct {
	Seq  uint64  `json:"seq"`
	Hash *string `json:"hash"`
}

// MarshalBody returns the JSON body of c. It runs the strict decoder over
// its own output, so it never writes a body a reader would reject.
func (c *Checkpoint) MarshalBody() ([]byte, error) {
	w := wireCheckpoint{
		Type: Type, V: Version, ClubID: c.ClubID, RootSignPub: wire.EncodeB64(c.RootSignPub),
		DeviceID: c.DeviceID, RequestHash: wire.FormatHash(c.RequestHash), Author: c.Author,
		CreatedHLC: c.CreatedHLC, Nonce: wire.EncodeB64(c.Nonce[:]),
		ACL:    wireACL{Version: c.ACL.Version, Hash: wire.FormatHash(c.ACL.Hash)},
		Scopes: map[string]wireScope{},
	}
	for s, sc := range c.Scopes {
		ws := wireScope{Kind: sc.Kind, Frontiers: map[string]wireFloor{}}
		if sc.Snapshot != nil {
			ws.Snapshot = &wireSnapshot{Path: sc.Snapshot.Path, Hash: wire.FormatHash(sc.Snapshot.Hash)}
		}
		for d, f := range sc.Frontiers {
			wf := wireFloor{Seq: f.Seq}
			if f.Hash != nil {
				h := wire.FormatHash(*f.Hash)
				wf.Hash = &h
			}
			ws.Frontiers[d] = wf
		}
		w.Scopes[string(s)] = ws
	}
	body, err := json.Marshal(w)
	if err != nil {
		return nil, err
	}
	if len(body) > MaxBody {
		return nil, fmt.Errorf("checkpoint: body of %d bytes exceeds %d", len(body), MaxBody)
	}
	if _, err := DecodeBody(body); err != nil {
		return nil, fmt.Errorf("checkpoint: refusing to write an invalid body: %w", err)
	}
	return body, nil
}

// DecodeBody parses a checkpoint body strictly (§3, ADR 0005 section 2).
// Every failure wraps ErrMalformed.
func DecodeBody(body []byte) (*Checkpoint, error) {
	top, err := decodeTop(body, "type", "v", "club_id", "root_sign_pub", "device_id",
		"request_hash", "author", "created_hlc", "nonce", "acl", "scopes")
	if err != nil {
		return nil, err
	}
	if err := checkTypeVersion(top, Type); err != nil {
		return nil, err
	}
	c := &Checkpoint{}
	if c.ClubID, err = str(top, "club_id"); err != nil {
		return nil, err
	}
	if _, err := uuid.Parse(c.ClubID); err != nil {
		return nil, malformed("club_id: %v", err)
	}
	pub, err := b64Field(top, "root_sign_pub", ed25519.PublicKeySize)
	if err != nil {
		return nil, err
	}
	c.RootSignPub = ed25519.PublicKey(pub)
	if c.DeviceID, err = deviceID(top, "device_id"); err != nil {
		return nil, err
	}
	if c.RequestHash, err = hashField(top, "request_hash"); err != nil {
		return nil, err
	}
	if c.Author, err = deviceID(top, "author"); err != nil {
		return nil, err
	}
	if c.CreatedHLC, err = str(top, "created_hlc"); err != nil {
		return nil, err
	}
	if _, err := hlc.Parse(c.CreatedHLC); err != nil {
		return nil, malformed("created_hlc: %v", err)
	}
	nonce, err := b64Field(top, "nonce", NonceSize)
	if err != nil {
		return nil, err
	}
	copy(c.Nonce[:], nonce)

	acl, err := object(top["acl"], "acl", "version", "hash")
	if err != nil {
		return nil, err
	}
	if c.ACL.Version, err = uintField(acl, "version"); err != nil {
		return nil, err
	}
	if c.ACL.Version == 0 {
		return nil, malformed("acl.version 0")
	}
	if c.ACL.Hash, err = hashField(acl, "hash"); err != nil {
		return nil, err
	}

	scopes, err := objectAny(top["scopes"], "scopes")
	if err != nil {
		return nil, err
	}
	c.Scopes = make(map[db.Scope]Scope, len(scopes))
	for name, raw := range scopes {
		s := db.Scope(name)
		if !layout.ValidScope(s) {
			return nil, malformed("scope %q", name)
		}
		sc, err := decodeScope(s, raw)
		if err != nil {
			return nil, err
		}
		c.Scopes[s] = sc
	}
	return c, nil
}

func decodeScope(s db.Scope, raw json.RawMessage) (Scope, error) {
	where := "scopes." + string(s)
	m, err := object(raw, where, "kind", "snapshot", "frontiers")
	if err != nil {
		return Scope{}, err
	}
	var sc Scope
	if sc.Kind, err = str(m, "kind"); err != nil {
		return Scope{}, err
	}
	switch sc.Kind {
	case KindSnapshot:
		if isNull(m["snapshot"]) {
			return Scope{}, malformed("%s: kind snapshot without a snapshot", where)
		}
		snap, err := object(m["snapshot"], where+".snapshot", "path", "hash")
		if err != nil {
			return Scope{}, err
		}
		ref := &SnapshotRef{}
		if ref.Path, err = str(snap, "path"); err != nil {
			return Scope{}, err
		}
		if e, ok := layout.Parse(ref.Path); !ok || e.Kind != layout.KindSnapshot || e.Scope != s {
			return Scope{}, malformed("%s: %q is no snapshot path of the scope", where, ref.Path)
		}
		if ref.Hash, err = hashField(snap, "hash"); err != nil {
			return Scope{}, err
		}
		sc.Snapshot = ref
	case KindStreams:
		if !isNull(m["snapshot"]) {
			return Scope{}, malformed("%s: kind streams needs snapshot null", where)
		}
	default:
		return Scope{}, malformed("%s: kind %q", where, sc.Kind)
	}
	fronts, err := objectAny(m["frontiers"], where+".frontiers")
	if err != nil {
		return Scope{}, err
	}
	sc.Frontiers = make(map[string]Floor, len(fronts))
	for d, raw := range fronts {
		if !layout.ValidDeviceID(d) {
			return Scope{}, malformed("%s: stream %q", where, d)
		}
		fw := where + ".frontiers." + d
		f, err := object(raw, fw, "seq", "hash")
		if err != nil {
			return Scope{}, err
		}
		var fl Floor
		if fl.Seq, err = uintField(f, "seq"); err != nil {
			return Scope{}, err
		}
		if isNull(f["hash"]) {
			if fl.Seq != 0 {
				return Scope{}, malformed("%s: null hash at seq %d", fw, fl.Seq)
			}
		} else {
			if fl.Seq == 0 {
				return Scope{}, malformed("%s: seq 0 needs a null hash", fw)
			}
			h, err := hashField(f, "hash")
			if err != nil {
				return Scope{}, err
			}
			fl.Hash = &h
		}
		sc.Frontiers[d] = fl
	}
	return sc, nil
}

// NewID returns a fresh checkpoint id: 16 bytes from the OS CSPRNG as 32
// lowercase hex characters (ADR 0005, section 3).
func NewID() (string, error) {
	b := make([]byte, IDSize)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// NewNonce returns 32 bytes from the OS CSPRNG for the body's nonce, which
// makes the confirmation code unpredictable (ADR 0005, section 4).
func NewNonce() ([NonceSize]byte, error) {
	var n [NonceSize]byte
	_, err := rand.Read(n[:])
	return n, err
}

// --- strict decoding helpers ---

func malformed(format string, args ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrMalformed}, args...)...)
}

// decodeTop runs the strict decoder of §3 over the whole body (UTF-8,
// duplicate keys at every depth, trailing data) and returns the top-level
// object with exactly the given keys.
func decodeTop(body []byte, keys ...string) (map[string]json.RawMessage, error) {
	var raw json.RawMessage
	if err := wire.DecodeStrict(body, &raw); err != nil {
		return nil, malformed("%v", err)
	}
	return object(raw, "body", keys...)
}

// objectAny decodes a JSON object with any keys. null and other types are
// rejected. Keys are compared exactly: encoding/json would match struct
// fields case-insensitively, which is why no struct decoding is used.
func objectAny(raw json.RawMessage, where string) (map[string]json.RawMessage, error) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' {
		return nil, malformed("%s: not an object", where)
	}
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, malformed("%s: %v", where, err)
	}
	return m, nil
}

// object decodes a JSON object that has exactly the given keys.
func object(raw json.RawMessage, where string, keys ...string) (map[string]json.RawMessage, error) {
	m, err := objectAny(raw, where)
	if err != nil {
		return nil, err
	}
	want := make(map[string]bool, len(keys))
	for _, k := range keys {
		want[k] = true
		if _, ok := m[k]; !ok {
			return nil, malformed("%s: missing %q", where, k)
		}
	}
	for k := range m {
		if !want[k] {
			return nil, malformed("%s: unknown key %q", where, k)
		}
	}
	return m, nil
}

func isNull(raw json.RawMessage) bool { return bytes.Equal(bytes.TrimSpace(raw), []byte("null")) }

// str returns the string value of key; null and other types are rejected.
func str(m map[string]json.RawMessage, key string) (string, error) {
	raw := bytes.TrimSpace(m[key])
	if len(raw) == 0 || raw[0] != '"' {
		return "", malformed("%s: not a string", key)
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return "", malformed("%s: %v", key, err)
	}
	return s, nil
}

// uintField returns a non-negative integer written in plain decimal digits:
// no sign, fraction, exponent or leading zero.
func uintField(m map[string]json.RawMessage, key string) (uint64, error) {
	raw := string(bytes.TrimSpace(m[key]))
	if raw == "" || (len(raw) > 1 && raw[0] == '0') {
		return 0, malformed("%s: not a plain integer", key)
	}
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0, malformed("%s: not a plain integer", key)
		}
	}
	v, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return 0, malformed("%s: %v", key, err)
	}
	return v, nil
}

func deviceID(m map[string]json.RawMessage, key string) (string, error) {
	s, err := str(m, key)
	if err != nil {
		return "", err
	}
	if !layout.ValidDeviceID(s) {
		return "", malformed("%s: %q is no device id", key, s)
	}
	return s, nil
}

// canonicalB64 decodes s as b64 of exactly n bytes and requires that s is
// the one encoding of those bytes. The base64 decoder skips line breaks even
// in strict mode, so a value could otherwise have several spellings.
func canonicalB64(s string, n int) ([]byte, error) {
	b, err := wire.DecodeB64(s)
	if err != nil {
		return nil, err
	}
	if len(b) != n {
		return nil, fmt.Errorf("%d bytes, want %d", len(b), n)
	}
	if wire.EncodeB64(b) != s {
		return nil, errors.New("not canonical b64")
	}
	return b, nil
}

func b64Field(m map[string]json.RawMessage, key string, n int) ([]byte, error) {
	s, err := str(m, key)
	if err != nil {
		return nil, err
	}
	b, err := canonicalB64(s, n)
	if err != nil {
		return nil, malformed("%s: %v", key, err)
	}
	return b, nil
}

// parseHash accepts only "sha256:" followed by canonical b64 of 32 bytes.
func parseHash(s string) ([32]byte, error) {
	var out [32]byte
	rest, ok := strings.CutPrefix(s, wire.HashPrefix)
	if !ok {
		return out, fmt.Errorf("lacks %q prefix", wire.HashPrefix)
	}
	b, err := canonicalB64(rest, len(out))
	if err != nil {
		return out, err
	}
	copy(out[:], b)
	return out, nil
}

func hashField(m map[string]json.RawMessage, key string) ([32]byte, error) {
	s, err := str(m, key)
	if err != nil {
		return [32]byte{}, err
	}
	h, err := parseHash(s)
	if err != nil {
		return h, malformed("%s: %v", key, err)
	}
	return h, nil
}

func checkTypeVersion(top map[string]json.RawMessage, typ string) error {
	t, err := str(top, "type")
	if err != nil {
		return err
	}
	if t != typ {
		return malformed("type %q", t)
	}
	v, err := uintField(top, "v")
	if err != nil {
		return err
	}
	if v != Version {
		return malformed("unsupported v %d", v)
	}
	return nil
}
