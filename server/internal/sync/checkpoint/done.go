package checkpoint

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"fmt"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// DoneType is the type of the completion note body.
const DoneType = "ocm.checkpoint-done"

// MaxDoneFileSize is the size, as the transport reports it before download,
// above which a file at the note path is not read (ADR 0005, section 3).
const MaxDoneFileSize = 2_048

// Done is the completion note of a joining device (ADR 0005, section 3):
// "checkpoint accepted", nothing more.
type Done struct {
	DeviceID     string
	CheckpointID string
	// FileHash is the SHA-256 of the fixed checkpoint ciphertext.
	FileHash [32]byte
}

type wireDone struct {
	Type         string `json:"type"`
	V            int    `json:"v"`
	DeviceID     string `json:"device_id"`
	CheckpointID string `json:"checkpoint_id"`
	FileHash     string `json:"file_hash"`
}

// FileHash returns the SHA-256 of the exact checkpoint ciphertext: what the
// new device stores when it fixes a file and names in its note.
func FileHash(ciphertext []byte) [32]byte { return sha256.Sum256(ciphertext) }

// MarshalBody returns the JSON body of d, checked by the strict decoder.
func (d Done) MarshalBody() ([]byte, error) {
	body, err := json.Marshal(wireDone{
		Type: DoneType, V: Version, DeviceID: d.DeviceID, CheckpointID: d.CheckpointID,
		FileHash: wire.FormatHash(d.FileHash),
	})
	if err != nil {
		return nil, err
	}
	if len(body) > MaxDoneBody {
		return nil, fmt.Errorf("checkpoint: note body of %d bytes exceeds %d", len(body), MaxDoneBody)
	}
	if _, err := DecodeDoneBody(body); err != nil {
		return nil, fmt.Errorf("checkpoint: refusing to write an invalid note: %w", err)
	}
	return body, nil
}

// DecodeDoneBody parses a completion note body strictly. Every failure
// wraps ErrMalformed.
func DecodeDoneBody(body []byte) (*Done, error) {
	top, err := decodeTop(body, "type", "v", "device_id", "checkpoint_id", "file_hash")
	if err != nil {
		return nil, err
	}
	if err := checkTypeVersion(top, DoneType); err != nil {
		return nil, err
	}
	d := &Done{}
	if d.DeviceID, err = deviceID(top, "device_id"); err != nil {
		return nil, err
	}
	if d.CheckpointID, err = str(top, "checkpoint_id"); err != nil {
		return nil, err
	}
	if !layout.ValidCheckpointID(d.CheckpointID) {
		return nil, malformed("checkpoint_id %q", d.CheckpointID)
	}
	if d.FileHash, err = hashField(top, "file_hash"); err != nil {
		return nil, err
	}
	return d, nil
}

// DoneFile is a parsed completion note whose body passed the strict decoder.
type DoneFile struct {
	Raw  []byte
	Body []byte
	Done *Done
	f    *frame
}

// Verify checks the signature with the new device's sign_pub. Until it
// succeeds, the content is not trustworthy. Only OpenDone makes a DoneFile
// that Verify can accept; any other value fails with ErrBadSignature.
func (f *DoneFile) Verify(pub ed25519.PublicKey) error {
	if f == nil || f.f == nil {
		return ErrBadSignature
	}
	return f.f.verify(pub)
}

// SignDone returns the framed note signed by the new device.
func SignDone(d Done, priv ed25519.PrivateKey) ([]byte, error) {
	body, err := d.MarshalBody()
	if err != nil {
		return nil, err
	}
	return signFrame(DoneMagic, MaxDoneBody, body, priv)
}

// OpenDone parses a note: framing with magic "OCD1" and body_len at most
// 1,024 (ErrFraming), then the strict decoder (ErrMalformed). The caller
// checks the size before download (MaxDoneFileSize), device_id and
// checkpoint_id against its record and the signature.
func OpenDone(raw []byte) (*DoneFile, error) {
	f, err := parseFrame(raw, DoneMagic, MaxDoneBody)
	if err != nil {
		return nil, err
	}
	d, err := DecodeDoneBody(f.body)
	if err != nil {
		return nil, err
	}
	return &DoneFile{Raw: raw, Body: f.body, Done: d, f: f}, nil
}
