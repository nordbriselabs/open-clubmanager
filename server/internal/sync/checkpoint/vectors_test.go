package checkpoint_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// Format test vectors of the enrollment checkpoint (ADR 0005, issue #408) in
// testdata/checkpoint/ of package vectors. Inputs are literals or files of
// the folder vector, see testdata/README.md there.

// vecSnapshot is the snapshot of the folder vector that the checkpoint pins.
const vecSnapshot = "snapshots/members.core/2/019a00060000-0000-5efgxsgi3ix3bpeqqdba6cwzwi.snap"

func vecHash(t *testing.T, folderPath string) [32]byte {
	t.Helper()
	return sha256.Sum256(vectors.Read(t, "folder/"+folderPath))
}

func vecHashPtr(t *testing.T, folderPath string) *[32]byte {
	h := vecHash(t, folderPath)
	return &h
}

// vecCheckpoint is the checkpoint the admin device-a writes for the joining
// device-c, as if it had approved device-c's request in an ACL version 4.
func vecCheckpoint(t *testing.T) (*checkpoint.Checkpoint, string) {
	t.Helper()
	admin := vectors.Device(vectors.Admin)
	treasurer := vectors.Device(vectors.Treasurer)
	joiner := vectors.Device(vectors.Joiner)
	var nonce [32]byte
	copy(nonce[:], vectors.Bytes("checkpoint nonce", 32))
	return &checkpoint.Checkpoint{
		ClubID:      vectors.ClubID,
		RootSignPub: vectors.KeyPair(vectors.Root).SignPub(),
		DeviceID:    joiner.ID,
		RequestHash: vecHash(t, layout.RequestPath(joiner.ID)),
		Author:      admin.ID,
		CreatedHLC:  "019a00070000-0000",
		Nonce:       nonce,
		ACL:         checkpoint.ACLRef{Version: 4, Hash: vectors.Seed("acl version 4")},
		Scopes: map[db.Scope]checkpoint.Scope{
			db.ScopeMembersCore: {
				Kind:     checkpoint.KindSnapshot,
				Snapshot: &checkpoint.SnapshotRef{Path: vecSnapshot, Hash: vecHash(t, vecSnapshot)},
				Frontiers: map[string]checkpoint.Floor{
					admin.ID: {Seq: 2, Hash: vecHashPtr(t, layout.SegmentPath(admin.ID, db.ScopeMembersCore, 2))},
				},
			},
			db.ScopeFinance: {
				Kind: checkpoint.KindStreams,
				Frontiers: map[string]checkpoint.Floor{
					admin.ID:     {Seq: 0},
					treasurer.ID: {Seq: 1, Hash: vecHashPtr(t, layout.SegmentPath(treasurer.ID, db.ScopeFinance, 1))},
				},
			},
		},
	}, hex.EncodeToString(vectors.Bytes("checkpoint id", checkpoint.IDSize))
}

func TestCheckpointVectors(t *testing.T) {
	admin := vectors.Device(vectors.Admin)
	joiner := vectors.Device(vectors.Joiner)
	c, id := vecCheckpoint(t)

	body, err := c.MarshalBody()
	if err != nil {
		t.Fatal(err)
	}
	vectors.Golden(t, "checkpoint/body.json", body)
	plain, err := checkpoint.Sign(c, admin.Sign)
	if err != nil {
		t.Fatal(err)
	}
	vectors.Golden(t, "checkpoint/plaintext.bin", plain)
	vectors.Golden(t, "checkpoint/code.txt", []byte(checkpoint.FormatCode(checkpoint.Code(plain))+"\n"))

	// age draws a fresh ephemeral key, so the file is stored once and then
	// only read.
	ckp := layout.CheckpointPath(joiner.ID, id)
	ct := vectors.Stored(t, "checkpoint/"+ckp, func() []byte {
		b, err := checkpoint.Encrypt(plain, joiner.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		return b
	})
	vectors.Golden(t, "checkpoint/receipt.txt", []byte(checkpoint.Receipt(ct)+"\n"))

	// The reader side, from the stored files alone: size, decryption,
	// framing, decoder, signature, code and receipt.
	if err := checkpoint.CheckSize(int64(len(ct))); err != nil {
		t.Fatal(err)
	}
	got, err := checkpoint.Decrypt(ct, joiner.Age)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, vectors.Read(t, "checkpoint/plaintext.bin")) {
		t.Fatal("stored file does not decrypt to the plaintext vector")
	}
	f, err := checkpoint.Open(got)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.Checkpoint, c) || !bytes.Equal(f.Body, vectors.Read(t, "checkpoint/body.json")) {
		t.Fatal("plaintext vector does not decode to the inputs")
	}
	if err := f.Verify(admin.SignPub()); err != nil {
		t.Fatal(err)
	}
	if !checkpoint.MatchCode(checkpoint.Code(got), strings.TrimSpace(string(vectors.Read(t, "checkpoint/code.txt")))) {
		t.Fatal("code vector does not match")
	}
	if !checkpoint.MatchReceipt(checkpoint.Receipt(ct), strings.TrimSpace(string(vectors.Read(t, "checkpoint/receipt.txt")))) {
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
	done := "checkpoint/" + layout.CheckpointDonePath(joiner.ID, id)
	vectors.Golden(t, done, note)
	n, err := checkpoint.OpenDone(vectors.Read(t, done))
	if err != nil {
		t.Fatal(err)
	}
	if err := n.Verify(joiner.SignPub()); err != nil || n.Done.FileHash != sha256.Sum256(ct) || n.Done.CheckpointID != id || n.Done.DeviceID != joiner.ID {
		t.Fatalf("note vector: %+v, %v", n.Done, err)
	}
}
