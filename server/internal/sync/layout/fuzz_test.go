package layout_test

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// FuzzParse checks the file name filter of the sync root (issue #383): every
// name Parse accepts is exactly the name the path builders write for the
// parsed entry, so no second spelling of a file can slip through. The seeds
// are the file names of the format test vectors plus typical names written
// by sync clients. Without -fuzz, go test runs only the seeds; to fuzz:
//
//	go test ./internal/sync/layout/ -run NONE -fuzz FuzzParse -fuzztime 1m
func FuzzParse(f *testing.F) {
	dir := vectors.FolderDir()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err == nil {
			f.Add(filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		f.Fatal(err)
	}
	cdir := filepath.Join(vectors.Dir(), "checkpoint")
	err = filepath.WalkDir(filepath.Join(cdir, "checkpoints"), func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(cdir, p)
		if err == nil {
			f.Add(filepath.ToSlash(rel))
		}
		return err
	})
	if err != nil {
		f.Fatal(err)
	}
	for _, s := range []string{
		"", "club.json.tmp", ".tmp-club.json", "acl/00000000-0000000000000000.json",
		"acl/00000001-0123456789ABCDEF.json", "keys/members.core/01/root.age", "keys/members.core/0/root.age",
		"keys/members.core/18446744073709551616/root.age", "keys/nope/1/root.age",
		"segments/aaaaaaaaaaaaaaaaaaaaaaaaaa/members.core/000000000001 (conflicted copy).seg",
		"segments/aaaaaaaaaaaaaaaaaaaaaaaaaa/members.core/000000000000.seg",
		"snapshots/members.core/1/019a00060000-0000-aaaaaaaaaaaaaaaaaaaaaaaaaa.snap",
		"requests/aaaaaaaaaaaaaaaaaaaaaaaaaa.json\n", "invites/" + fmt.Sprintf("%064d", 0) + ".json",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, path string) {
		e, ok := layout.Parse(path)
		if !ok {
			if e != (layout.Entry{}) {
				t.Fatalf("Parse(%q) rejected the name but returned %+v", path, e)
			}
			return
		}
		if got := build(t, e); got != path {
			t.Fatalf("Parse(%q) = %+v, which is written as %q", path, e, got)
		}
		if layout.IsSig(path) != isSigKind(e.Kind) {
			t.Fatalf("IsSig(%q) does not match kind %d", path, e.Kind)
		}
	})
}

// build writes the name of e with the path builders of the layout package.
func build(t *testing.T, e layout.Entry) string {
	t.Helper()
	switch e.Kind {
	case layout.KindGenesis:
		return layout.Genesis
	case layout.KindGenesisSig:
		return layout.GenesisSig
	case layout.KindACL, layout.KindACLSig:
		// ACLPath takes the full digest; the name carries its first 8 bytes.
		p := fmt.Sprintf("acl/%08d-%s.json", e.Version, e.HashPrefix)
		if e.Kind == layout.KindACLSig {
			p = layout.SigPath(p)
		}
		return p
	case layout.KindKey:
		return layout.KeyPath(e.Scope, e.Epoch, e.Recipient)
	case layout.KindKeyCopy:
		// KeyCopyPath takes the full digest as well.
		return fmt.Sprintf("keys/%s/%d/%s.%s.age", e.Scope, e.Epoch, e.Recipient, e.HashPrefix)
	case layout.KindRequest:
		return layout.RequestPath(e.DeviceID)
	case layout.KindRequestSig:
		return layout.SigPath(layout.RequestPath(e.DeviceID))
	case layout.KindRejection:
		return layout.RejectionPath(e.DeviceID)
	case layout.KindRejectionSig:
		return layout.SigPath(layout.RejectionPath(e.DeviceID))
	case layout.KindChallenge:
		return layout.ChallengePath(e.DeviceID)
	case layout.KindReveal:
		return layout.RevealPath(e.DeviceID)
	case layout.KindInvite:
		return layout.InvitePath(e.Marker)
	case layout.KindSegment:
		return layout.SegmentPath(e.DeviceID, e.Scope, e.Seq)
	case layout.KindSnapshot:
		return layout.SnapshotPath(e.Scope, e.Epoch, e.HLC, e.DeviceID)
	case layout.KindCheckpoint:
		return layout.CheckpointPath(e.DeviceID, e.CheckpointID)
	case layout.KindCheckpointDone:
		return layout.CheckpointDonePath(e.DeviceID, e.CheckpointID)
	}
	t.Fatalf("unknown kind %d", e.Kind)
	return ""
}

func isSigKind(k layout.Kind) bool {
	return k == layout.KindGenesisSig || k == layout.KindACLSig || k == layout.KindRequestSig || k == layout.KindRejectionSig
}
