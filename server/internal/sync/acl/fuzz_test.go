package acl_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/sha256"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Fuzz targets of club.json and the ACL files (issue #383). The seeds are the
// files of the format test vectors (package vectors). The targets sign every
// input with the test-only key the reader expects, so the fuzzer gets past
// the signature to the checks behind it. Without -fuzz, go test runs only the
// seeds; to fuzz one target:
//
//	go test ./internal/sync/acl/ -run NONE -fuzz FuzzVerifyNext -fuzztime 1m

func readVector(f *testing.F, path string) []byte { return vectors.Read(f, "folder/"+path) }

// aclVectorPaths returns the ACL file names of the vector folder in version
// order.
func aclVectorPaths(f *testing.F) []string {
	f.Helper()
	var out []string
	dir := filepath.Join(vectors.FolderDir(), "acl")
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || layout.IsSig(p) {
			return err
		}
		out = append(out, "acl/"+d.Name())
		return nil
	})
	if err != nil {
		f.Fatal(err)
	}
	slices.Sort(out)
	if len(out) < 2 {
		f.Fatalf("want at least 2 ACL vectors, found %d", len(out))
	}
	return out
}

func vectorGenesis(f *testing.F) *acl.Genesis {
	f.Helper()
	g, err := acl.ParseGenesis(readVector(f, layout.Genesis), readVector(f, layout.GenesisSig))
	if err != nil {
		f.Fatal(err)
	}
	return g
}

// FuzzParseGenesis feeds arbitrary club.json files, signed with the root key
// of the vectors, to ParseGenesis. An accepted file names the key that
// signed it and matches its own club_id and root key.
func FuzzParseGenesis(f *testing.F) {
	f.Add(readVector(f, layout.Genesis))
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"type":"ocm.club","protocol":2}`))
	root := vectors.KeyPair(vectors.Root)
	f.Fuzz(func(t *testing.T, raw []byte) {
		g, err := acl.ParseGenesis(raw, wire.Sign(root.Sign, raw))
		if err != nil {
			return
		}
		if !root.SignPub().Equal(g.RootPub()) {
			t.Fatal("accepted club.json names another root key than the one that signed it")
		}
		if err := g.Matches(g.ClubID, g.RootSignPub); err != nil {
			t.Fatal(err)
		}
		if _, err := acl.ParseGenesis(raw, raw); err == nil {
			t.Fatal("club.json accepted with a wrong signature")
		}
	})
}

// FuzzVerifyFirst feeds arbitrary ACL version 1 files, signed with the root
// key, to Verify.
func FuzzVerifyFirst(f *testing.F) {
	g := vectorGenesis(f)
	for _, p := range aclVectorPaths(f) {
		f.Add(readVector(f, p))
	}
	f.Add([]byte(`{"type":"ocm.acl"}`))
	root := vectors.KeyPair(vectors.Root)
	f.Fuzz(func(t *testing.T, raw []byte) {
		checkVerify(t, g, nil, raw, root.Sign)
	})
}

// FuzzVerifyNext feeds arbitrary files as ACL version 2, after version 1 of
// the vectors, signed with the key of the admin device.
func FuzzVerifyNext(f *testing.F) {
	g := vectorGenesis(f)
	paths := aclVectorPaths(f)
	prev, err := acl.Verify(g, nil, readVector(f, paths[0]), readVector(f, layout.SigPath(paths[0])))
	if err != nil {
		f.Fatal(err)
	}
	for _, p := range paths {
		f.Add(readVector(f, p))
	}
	admin := vectors.KeyPair(vectors.Admin)
	f.Fuzz(func(t *testing.T, raw []byte) {
		checkVerify(t, g, prev, raw, admin.Sign)
	})
}

// checkVerify verifies raw signed with priv. An accepted version keeps the
// exact bytes, follows prev, and is accepted again after the writer encodes
// its list anew (Sign), with the same content.
func checkVerify(t *testing.T, g *acl.Genesis, prev *acl.Version, raw []byte, priv ed25519.PrivateKey) {
	t.Helper()
	v, err := acl.Verify(g, prev, raw, wire.Sign(priv, raw))
	if err != nil {
		return
	}
	if !bytes.Equal(v.Raw, raw) || v.Sum != sha256.Sum256(raw) {
		t.Fatal("accepted version does not keep the exact bytes it was verified over")
	}
	want := uint64(1)
	if prev != nil {
		want = prev.ACL.Version + 1
		if v.Prev == nil || *v.Prev != prev.Hash() {
			t.Fatal("accepted version does not name its predecessor")
		}
	}
	if v.ACL.Version != want {
		t.Fatalf("accepted version %d, want %d", v.ACL.Version, want)
	}
	if e, ok := layout.Parse(v.Path()); !ok || e.Kind != layout.KindACL || e.Version != v.ACL.Version {
		t.Fatalf("accepted version gets the file name %q", v.Path())
	}
	if _, err := acl.Verify(g, prev, raw, raw); err == nil {
		t.Fatal("version accepted with a wrong signature")
	}
	raw2, sig2, err := acl.Sign(v.ACL, priv)
	if err != nil {
		t.Fatalf("accepted list does not encode: %v", err)
	}
	v2, err := acl.Verify(g, prev, raw2, sig2)
	if err != nil {
		t.Fatalf("accepted list is rejected after encoding it again: %v\n%s", err, raw2)
	}
	if !reflect.DeepEqual(v2.ACL, v.ACL) {
		t.Fatalf("list changes on encoding:\n%+v\n%+v", v.ACL, v2.ACL)
	}
}
