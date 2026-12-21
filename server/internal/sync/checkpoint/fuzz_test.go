package checkpoint_test

import (
	"bytes"
	"io/fs"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// Fuzz targets of the enrollment checkpoint (OCK1) and its completion note
// (OCD1), ADR 0005 (issue #383). The seeds are the checkpoint vectors in
// testdata/checkpoint/ of package vectors. Without -fuzz, go test runs only
// the seeds; to fuzz one target:
//
//	go test ./internal/sync/checkpoint/ -run NONE -fuzz FuzzOpenDone -fuzztime 1m

// vectorFile returns the checkpoint vector file with the given extension
// under testdata/checkpoint/checkpoints/.
func vectorFile(f *testing.F, ext string) []byte {
	f.Helper()
	dir := filepath.Join(vectors.Dir(), "checkpoint", "checkpoints")
	var out []byte
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ext) {
			return err
		}
		rel, err := filepath.Rel(vectors.Dir(), p)
		if err != nil {
			return err
		}
		out = vectors.Read(f, filepath.ToSlash(rel))
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	if out == nil {
		f.Fatalf("no %s vector found", ext)
	}
	return out
}

// FuzzOpenCheckpoint feeds arbitrary plaintexts to the checkpoint parser. An
// accepted checkpoint keeps the exact bytes, and the writer's encoding of it
// is accepted again with the same content.
func FuzzOpenCheckpoint(f *testing.F) {
	plain := vectors.Read(f, "checkpoint/plaintext.bin")
	f.Add(plain)
	f.Add(plain[:len(plain)-1])
	f.Add([]byte(checkpoint.Magic))
	priv := vectors.KeyPair(vectors.Admin).Sign
	pub := vectors.KeyPair(vectors.Admin).SignPub()
	f.Fuzz(func(t *testing.T, raw []byte) {
		file, err := checkpoint.Open(raw)
		if err != nil {
			return
		}
		if !bytes.Equal(file.Plaintext, raw) || !bytes.Contains(raw, file.Body) {
			t.Fatal("accepted checkpoint does not keep its exact bytes")
		}
		_ = file.Verify(pub)
		_ = checkpoint.Code(raw)
		signed, err := checkpoint.Sign(file.Checkpoint, priv)
		if err != nil {
			t.Fatalf("accepted checkpoint does not encode: %v", err)
		}
		back, err := checkpoint.Open(signed)
		if err != nil {
			t.Fatalf("encoded checkpoint is rejected: %v", err)
		}
		if !reflect.DeepEqual(back.Checkpoint, file.Checkpoint) {
			t.Fatalf("checkpoint changes on encoding:\n%+v\n%+v", file.Checkpoint, back.Checkpoint)
		}
		if err := back.Verify(pub); err != nil {
			t.Fatal(err)
		}
	})
}

// FuzzOpenDone does the same for completion notes.
func FuzzOpenDone(f *testing.F) {
	done := vectorFile(f, ".done")
	f.Add(done)
	f.Add(done[:len(done)-1])
	f.Add([]byte(checkpoint.DoneMagic))
	priv := vectors.KeyPair(vectors.Joiner).Sign
	f.Fuzz(func(t *testing.T, raw []byte) {
		file, err := checkpoint.OpenDone(raw)
		if err != nil {
			return
		}
		if !bytes.Equal(file.Raw, raw) || !bytes.Contains(raw, file.Body) {
			t.Fatal("accepted note does not keep its exact bytes")
		}
		signed, err := checkpoint.SignDone(*file.Done, priv)
		if err != nil {
			t.Fatalf("accepted note does not encode: %v", err)
		}
		back, err := checkpoint.OpenDone(signed)
		if err != nil {
			t.Fatalf("encoded note is rejected: %v", err)
		}
		if !reflect.DeepEqual(back.Done, file.Done) {
			t.Fatalf("note changes on encoding:\n%+v\n%+v", file.Done, back.Done)
		}
	})
}

// FuzzDecrypt feeds arbitrary checkpoint files to the decryption with the
// joining device's identity, and what decrypts to the parser.
func FuzzDecrypt(f *testing.F) {
	ckp := vectorFile(f, ".ckp")
	f.Add(ckp)
	f.Add(ckp[:len(ckp)-1])
	f.Add([]byte("age-encryption.org/v1\n"))
	id := vectors.KeyPair(vectors.Joiner).Age
	f.Fuzz(func(t *testing.T, ciphertext []byte) {
		plain, err := checkpoint.Decrypt(ciphertext, id)
		if err != nil {
			return
		}
		if len(plain) > checkpoint.MaxPlaintext {
			t.Fatalf("Decrypt returned %d bytes", len(plain))
		}
		_, _ = checkpoint.Open(plain)
	})
}
