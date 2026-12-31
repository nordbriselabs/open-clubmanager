package replica_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// FuzzDecodeSnapshot feeds arbitrary snapshot plaintexts of members.core to
// the strict snapshot decoder (issue #383). The seed is the plaintext of the
// snapshot of the format test vectors. A refused snapshot is refused with
// ErrInvalidOp. An accepted one encodes again, and that encoding is stable. Without -fuzz, go test runs only the seeds; to
// fuzz:
//
//	go test ./internal/sync/replica/ -run NONE -fuzz FuzzDecodeSnapshot -fuzztime 1m
func FuzzDecodeSnapshot(f *testing.F) {
	ctx := context.Background()
	dir := vectors.FolderDir()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".snap") {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		fr, err := segment.Parse(vectors.Read(f, "folder/"+filepath.ToSlash(rel)))
		if err != nil {
			return err
		}
		h, err := fr.SnapshotHeader()
		if err != nil {
			return err
		}
		plain, err := fr.Open(vectors.ScopeKey(h.Scope, h.Epoch), h.Nonce)
		if err != nil {
			return err
		}
		f.Add(plain)
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"rows":[]}`))

	conn, err := db.Open(ctx, filepath.Join(f.TempDir(), "fuzz.db"))
	if err != nil {
		f.Fatal(err)
	}
	f.Cleanup(func() { conn.Close() })
	scope, schema := db.ScopeMembersCore, segment.SchemaVersion
	f.Fuzz(func(t *testing.T, plain []byte) {
		s, err := replica.DecodeSnapshot(ctx, conn, schema, scope, plain)
		if err != nil {
			if !errors.Is(err, replica.ErrInvalidOp) {
				t.Fatalf("%q: %v, want ErrInvalidOp", plain, err)
			}
			return
		}
		enc, err := s.Encode()
		if err != nil {
			t.Fatalf("snapshot accepted from %q does not encode: %v", plain, err)
		}
		back, err := replica.DecodeSnapshot(ctx, conn, schema, scope, enc)
		if err != nil {
			t.Fatalf("encoded snapshot %q is rejected: %v", enc, err)
		}
		enc2, err := back.Encode()
		if err != nil || !bytes.Equal(enc, enc2) {
			t.Fatalf("encoding of %q is not stable: %q (%v)", enc, enc2, err)
		}
	})
}
