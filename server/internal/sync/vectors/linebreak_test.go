package vectors_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
)

// TestSigFilesWithLineEndings: since #421 b64 values with a line break inside
// are rejected. Files the app wrote never hold one, and a ".sig" file that an
// editor or sync client ended with "\n" or "\r\n" still verifies. The other
// vector tests read every frozen file with the production readers after the
// change; this one adds the line endings around the signatures.
func TestSigFilesWithLineEndings(t *testing.T) {
	for _, p := range folderFiles(t) {
		if !strings.HasSuffix(p, ".sig") {
			continue
		}
		sig := vectors.Read(t, folder(p))
		if bytes.ContainsAny(sig, " \t\r\n") {
			t.Errorf("%s: the writer put white space into a signature file", p)
		}
	}

	raw := vectors.Read(t, folder(layout.Genesis))
	sig := vectors.Read(t, folder(layout.GenesisSig))
	names := aclNames(t)
	for _, end := range []string{"\n", "\r\n"} {
		g, err := acl.ParseGenesis(raw, append(bytes.Clone(sig), end...))
		if err != nil {
			t.Fatalf("club.json.sig ending in %q: %v", end, err)
		}
		var prev *acl.Version
		for n := uint64(1); n <= uint64(len(names)); n++ {
			p := names[n]
			s := append(vectors.Read(t, folder(layout.SigPath(p))), end...)
			v, err := acl.Verify(g, prev, vectors.Read(t, folder(p)), s)
			if err != nil {
				t.Fatalf("%s.sig ending in %q: %v", p, end, err)
			}
			prev = v
		}
	}

	// A line break inside the signature is rejected.
	mid := len(sig) / 2
	inner := append(append(bytes.Clone(sig[:mid]), '\r', '\n'), sig[mid:]...)
	if _, err := acl.ParseGenesis(raw, inner); err == nil {
		t.Error("club.json.sig with a line break inside verified")
	}
}
