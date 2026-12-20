package keys_test

import (
	"bytes"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// FuzzUnwrap feeds arbitrary wrapped key files (keys/<scope>/<epoch>/*.age)
// to Unwrap with the identity of the admin device of the vectors (issue
// #383). The seeds are the admin's key files of the format test vectors. An
// accepted file yields a key of the right size that wraps and unwraps again.
// Without -fuzz, go test runs only the seeds; to fuzz:
//
//	go test ./internal/sync/keys/ -run NONE -fuzz FuzzUnwrap -fuzztime 1m
func FuzzUnwrap(f *testing.F) {
	admin := vectors.KeyPair(vectors.Admin)
	adminID := vectors.Device(vectors.Admin).ID
	for _, epoch := range []uint64{1, 2} {
		f.Add(vectors.Read(f, "folder/"+layout.KeyPath(db.ScopeMembersCore, epoch, adminID)))
	}
	f.Add([]byte("age-encryption.org/v1\n"))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, wrapped []byte) {
		k, err := keys.Unwrap(wrapped, admin.Age)
		if err != nil {
			return
		}
		if len(k) != keys.Size {
			t.Fatalf("Unwrap returned %d bytes", len(k))
		}
		w, err := keys.Wrap(k, admin.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		back, err := keys.Unwrap(w, admin.Age)
		if err != nil || !bytes.Equal(back, k) {
			t.Fatalf("key does not wrap and unwrap again (%v)", err)
		}
	})
}
