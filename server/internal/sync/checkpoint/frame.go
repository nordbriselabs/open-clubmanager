package checkpoint

import (
	"crypto/ed25519"
	"encoding/binary"
	"fmt"
)

// Frames of ADR 0005, section 3:
//
//	magic    4 bytes   "OCK1" (checkpoint) or "OCD1" (completion note)
//	body_len 4 bytes   big-endian uint32
//	body     body_len bytes, JSON
//	sig      64 bytes  Ed25519 over (magic || body_len || body)
//
// A frame has exactly 8 + body_len + 64 bytes.
const (
	Magic     = "OCK1"
	DoneMagic = "OCD1"

	// MaxBody and MaxDoneBody are the limits of body_len.
	MaxBody     = 262_144
	MaxDoneBody = 1_024

	prefixLen = 8
	sigLen    = ed25519.SignatureSize

	// MaxPlaintext is the largest checkpoint plaintext: 262,216 bytes.
	MaxPlaintext = prefixLen + MaxBody + sigLen
	// MaxDoneSize is the largest completion note: 1,096 bytes.
	MaxDoneSize = prefixLen + MaxDoneBody + sigLen
)

// frame is a parsed, not yet verified frame.
type frame struct {
	body   []byte
	signed []byte
	sig    []byte
}

// signFrame returns magic || body_len || body || Ed25519(priv, the first
// three).
func signFrame(magic string, maxBody int, body []byte, priv ed25519.PrivateKey) ([]byte, error) {
	if len(body) == 0 || len(body) > maxBody {
		return nil, fmt.Errorf("checkpoint: body of %d bytes outside 1..%d", len(body), maxBody)
	}
	if len(priv) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("checkpoint: signing key of %d bytes", len(priv))
	}
	out := make([]byte, 0, prefixLen+len(body)+sigLen)
	out = append(out, magic...)
	out = binary.BigEndian.AppendUint32(out, uint32(len(body)))
	out = append(out, body...)
	return append(out, ed25519.Sign(priv, out)...), nil
}

// parseFrame checks magic, the body_len limit (before anything depends on
// it) and the exact length. It only slices raw and never allocates by
// body_len.
func parseFrame(raw []byte, magic string, maxBody uint32) (*frame, error) {
	if len(raw) < prefixLen+sigLen {
		return nil, fmt.Errorf("%w: %d bytes", ErrFraming, len(raw))
	}
	if string(raw[:4]) != magic {
		return nil, fmt.Errorf("%w: magic", ErrFraming)
	}
	n := binary.BigEndian.Uint32(raw[4:8])
	if n == 0 || n > maxBody {
		return nil, fmt.Errorf("%w: body_len %d", ErrFraming, n)
	}
	if uint64(len(raw)) != uint64(prefixLen)+uint64(n)+sigLen {
		return nil, fmt.Errorf("%w: %d bytes, body_len %d", ErrFraming, len(raw), n)
	}
	end := prefixLen + int(n)
	return &frame{body: raw[prefixLen:end], signed: raw[:end], sig: raw[end:]}, nil
}

func (f *frame) verify(pub ed25519.PublicKey) error {
	if len(pub) != ed25519.PublicKeySize || !ed25519.Verify(pub, f.signed, f.sig) {
		return ErrBadSignature
	}
	return nil
}

// File is a parsed checkpoint plaintext whose body passed the strict
// decoder. Its signature is checked separately with Verify, once the caller
// knows the author's key (ADR 0005, section 5, check 6). Until Verify
// succeeds, the content is not trustworthy. Only Open makes a File that
// Verify can accept; any other value fails with ErrBadSignature.
type File struct {
	// Plaintext is the complete framed plaintext, the input of Code.
	Plaintext  []byte
	Body       []byte
	Checkpoint *Checkpoint
	f          *frame
}

// Verify checks the Ed25519 signature with the author's public key.
func (f *File) Verify(pub ed25519.PublicKey) error {
	if f == nil || f.f == nil {
		return ErrBadSignature
	}
	return f.f.verify(pub)
}

// Sign encodes c and returns the framed, signed plaintext.
func Sign(c *Checkpoint, priv ed25519.PrivateKey) ([]byte, error) {
	body, err := c.MarshalBody()
	if err != nil {
		return nil, err
	}
	return signFrame(Magic, MaxBody, body, priv)
}

// Open parses a decrypted plaintext: framing (ErrFraming), then the strict
// body decoder with type and v (ErrMalformed).
func Open(plaintext []byte) (*File, error) {
	f, err := parseFrame(plaintext, Magic, MaxBody)
	if err != nil {
		return nil, err
	}
	c, err := DecodeBody(f.body)
	if err != nil {
		return nil, err
	}
	return &File{Plaintext: plaintext, Body: f.body, Checkpoint: c, f: f}, nil
}
