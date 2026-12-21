package vectors_test

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/club"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// Each test checks one format in both directions: the production writer,
// given the frozen inputs, produces the vector byte for byte, and the
// production reader accepts the vector and yields the inputs again.

func TestGenesisVector(t *testing.T) {
	raw, sig, err := acl.NewGenesis(vectors.ClubID, vectors.ClubName, createdAt, root.Sign, root.AgeRecipient())
	if err != nil {
		t.Fatal(err)
	}
	vectors.Golden(t, folder(layout.Genesis), raw)
	vectors.Golden(t, folder(layout.GenesisSig), sig)

	g := readGenesis(t)
	want := map[string]string{
		"type": "ocm.club", "club_id": vectors.ClubID, "name": vectors.ClubName, "created_at": "2026-10-11T08:00:00Z",
		"root_sign_pub": wire.EncodeB64(root.SignPub()), "root_age_recipient": root.AgeRecipient(),
	}
	got := map[string]string{
		"type": g.Type, "club_id": g.ClubID, "name": g.Name, "created_at": g.CreatedAt,
		"root_sign_pub": g.RootSignPub, "root_age_recipient": g.RootAgeRecipient,
	}
	if !reflect.DeepEqual(got, want) || g.Protocol != 1 {
		t.Fatalf("club.json reads as %+v", g)
	}
	if err := g.Matches(vectors.ClubID, wire.EncodeB64(root.SignPub())); err != nil {
		t.Fatal(err)
	}
}

func readGenesis(t *testing.T) *acl.Genesis {
	t.Helper()
	g, err := acl.ParseGenesis(vectors.Read(t, folder(layout.Genesis)), vectors.Read(t, folder(layout.GenesisSig)))
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestACLVectors(t *testing.T) {
	want := aclVersions(t)
	for _, a := range want {
		signer := admin.Sign
		if a.Author == acl.AuthorRoot {
			signer = root.Sign
		}
		raw, sig, err := acl.Sign(a, signer)
		if err != nil {
			t.Fatal(err)
		}
		path := layout.ACLPath(a.Version, sha256.Sum256(raw))
		if p, ok := aclNames(t)[a.Version]; ok && p != path {
			// Compare with the existing file, so the message shows where
			// the bytes differ instead of a missing file.
			t.Errorf("ACL version %d: the writer names it %s, the vector is %s", a.Version, path, p)
			path = p
		}
		vectors.Golden(t, folder(path), raw)
		vectors.Golden(t, folder(layout.SigPath(path)), sig)
	}

	chain := readACLChain(t)
	if len(chain) != len(want) {
		t.Fatalf("read %d ACL versions, want %d", len(chain), len(want))
	}
	for i, v := range chain {
		if !reflect.DeepEqual(v.ACL, want[i]) {
			t.Errorf("ACL version %d reads as\n%+v\nwant\n%+v", i+1, v.ACL, want[i])
		}
	}
}

// readACLChain reads and verifies the ACL files of the vector folder in
// version order. Each file name must carry the hash of its content.
func readACLChain(t *testing.T) []*acl.Version {
	t.Helper()
	g := readGenesis(t)
	names := aclNames(t)
	var chain []*acl.Version
	var prev *acl.Version
	for n := uint64(1); n <= uint64(len(names)); n++ {
		p, ok := names[n]
		if !ok {
			t.Fatalf("ACL version %d is missing", n)
		}
		v, err := acl.Verify(g, prev, vectors.Read(t, folder(p)), vectors.Read(t, folder(layout.SigPath(p))))
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		if v.Path() != p {
			t.Fatalf("%s: name does not match the content hash (%s)", p, v.Path())
		}
		chain = append(chain, v)
		prev = v
	}
	return chain
}

// aclNames maps the ACL versions in the vector folder to their file paths.
func aclNames(t *testing.T) map[uint64]string {
	t.Helper()
	names := map[uint64]string{}
	for _, p := range folderFiles(t) {
		e, ok := layout.Parse(p)
		if !ok || e.Kind != layout.KindACL {
			continue
		}
		if _, dup := names[e.Version]; dup {
			t.Fatalf("two files for ACL version %d", e.Version)
		}
		names[e.Version] = p
	}
	return names
}

func TestKeyFileVectors(t *testing.T) {
	// age encrypts with a fresh ephemeral key, so a wrapped key file cannot
	// be written again bit for bit. The vectors were written once; the test
	// checks that they still unwrap and that the writer's output has the
	// same form and unwraps to the same key.
	const ageHeader = "age-encryption.org/v1\n-> X25519 "
	head := readACLChain(t)[2]
	for _, kf := range keyFiles {
		key := vectors.ScopeKey(kf.scope, kf.epoch)
		kp := vectors.KeyPair(kf.recipient)
		data := vectors.Stored(t, folder(kf.path()), func() []byte {
			w, err := keys.Wrap(key, kp.AgeRecipient())
			if err != nil {
				t.Fatal(err)
			}
			return w
		})
		got, err := keys.Unwrap(data, kp.Age)
		if err != nil {
			t.Fatalf("%s: %v", kf.path(), err)
		}
		if !bytes.Equal(got, key) {
			t.Fatalf("%s: unwraps to another key", kf.path())
		}
		if err := keys.Verify(kf.scope, kf.epoch, got, head.KeyChecks[kf.scope][kf.epoch-1]); err != nil {
			t.Fatalf("%s: %v", kf.path(), err)
		}
		if !strings.HasPrefix(string(data), ageHeader) {
			t.Fatalf("%s: not an age file with one X25519 recipient", kf.path())
		}
		other := vectors.KeyPair(vectors.Joiner)
		if _, err := keys.Unwrap(data, other.Age); err == nil {
			t.Fatalf("%s: unwraps with a key it was not wrapped for", kf.path())
		}

		w, err := keys.Wrap(key, kp.AgeRecipient())
		if err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(string(w), ageHeader) || len(w) != len(data) {
			t.Fatalf("%s: the writer's output has another form (%d bytes, vector %d)", kf.path(), len(w), len(data))
		}
		if back, err := keys.Unwrap(w, kp.Age); err != nil || !bytes.Equal(back, key) {
			t.Fatalf("%s: written key file does not unwrap: %v", kf.path(), err)
		}
	}
}

func TestSegmentVectors(t *testing.T) {
	conn := openDB(t)
	for _, v := range segmentVectors(t) {
		vectors.Golden(t, folder(v.path()), sealSegment(t, v))

		raw := vectors.Read(t, folder(v.path()))
		f, err := segment.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", v.path(), err)
		}
		if err := f.Verify(v.device.SignPub()); err != nil {
			t.Fatalf("%s: %v", v.path(), err)
		}
		h, err := f.SegmentHeader()
		if err != nil {
			t.Fatalf("%s: %v", v.path(), err)
		}
		var prev *string
		if v.seq > 1 {
			p := wire.Hash(vectors.Read(t, folder(layout.SegmentPath(v.device.ID, v.scope, v.seq-1))))
			prev = &p
		}
		if want := v.header(prev); !reflect.DeepEqual(*h, want) {
			t.Fatalf("%s: header reads as %+v, want %+v", v.path(), *h, want)
		}
		plain, err := f.Open(vectors.ScopeKey(h.Scope, h.Epoch), h.Nonce)
		if err != nil {
			t.Fatalf("%s: %v", v.path(), err)
		}
		ops, err := segment.DecodeOps(plain)
		if err != nil {
			t.Fatalf("%s: %v", v.path(), err)
		}
		if !reflect.DeepEqual(ops, v.ops) {
			t.Fatalf("%s: ops read as %+v, want %+v", v.path(), ops, v.ops)
		}
		for i := range ops {
			if err := replica.Validate(ctx, conn, h.Schema, h.Scope, &ops[i]); err != nil {
				t.Fatalf("%s: op %d: %v", v.path(), i, err)
			}
		}
	}
}

func TestSnapshotVector(t *testing.T) {
	hdr, snap := snapshotVector(t)
	path := snapshotPath(hdr)
	plain, err := snap.Encode()
	if err != nil {
		t.Fatal(err)
	}
	data, err := segment.Seal(hdr, hdr.Nonce, plain, vectors.ScopeKey(hdr.Scope, hdr.Epoch), admin.Sign)
	if err != nil {
		t.Fatal(err)
	}
	vectors.Golden(t, folder(path), data)

	f, err := segment.Parse(vectors.Read(t, folder(path)))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Verify(admin.SignPub()); err != nil {
		t.Fatal(err)
	}
	h, err := f.SnapshotHeader()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*h, hdr) {
		t.Fatalf("snapshot header reads as %+v, want %+v", *h, hdr)
	}
	seg2 := wire.Hash(vectors.Read(t, folder(layout.SegmentPath(admin.ID, db.ScopeMembersCore, 2))))
	if fr := h.Streams[admin.ID]; fr.Hash == nil || *fr.Hash != seg2 {
		t.Fatalf("frontier of the admin stream does not name the hash of its segment 2")
	}
	got, err := f.Open(vectors.ScopeKey(h.Scope, h.Epoch), h.Nonce)
	if err != nil {
		t.Fatal(err)
	}
	s, err := replica.DecodeSnapshot(ctx, openDB(t), h.Schema, h.Scope, got)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(s, snap) {
		t.Fatalf("snapshot reads as %+v, want %+v", s, snap)
	}
}

// folderFiles returns the paths of all files in the vector folder, relative
// to it and with slashes.
func folderFiles(t *testing.T) []string {
	t.Helper()
	var out []string
	dir := vectors.FolderDir()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		out = append(out, filepath.ToSlash(rel))
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatal(err)
	}
	slices.Sort(out)
	return out
}

// TestFolderLayout checks that the vector folder holds exactly the files of
// the scenario, each under a name the layout of §6 accepts.
func TestFolderLayout(t *testing.T) {
	want := []string{layout.Genesis, layout.GenesisSig}
	for _, a := range aclVersions(t) {
		p := layout.ACLPath(a.Version, sha256.Sum256(encodeACL(t, a)))
		want = append(want, p, layout.SigPath(p))
	}
	for _, kf := range keyFiles {
		want = append(want, kf.path())
	}
	for _, v := range segmentVectors(t) {
		want = append(want, v.path())
	}
	hdr, _ := snapshotVector(t)
	want = append(want, snapshotPath(hdr))
	joiner := vectors.Device(vectors.Joiner)
	want = append(want,
		layout.InvitePath(club.InviteMarker(club.InviteVersion, vectors.InviteID(), vectors.InviteSecret())),
		layout.RequestPath(joiner.ID), layout.SigPath(layout.RequestPath(joiner.ID)),
		layout.ChallengePath(joiner.ID), layout.RevealPath(joiner.ID),
		layout.RejectionPath(joiner.ID), layout.SigPath(layout.RejectionPath(joiner.ID)),
	)
	slices.Sort(want)

	got := folderFiles(t)
	if !slices.Equal(got, want) {
		t.Fatalf("vector folder holds\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	for _, p := range got {
		if _, ok := layout.Parse(p); !ok {
			t.Errorf("%s: name is not accepted by the layout", p)
		}
	}
}
