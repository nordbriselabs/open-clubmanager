package vectors_test

import (
	"go/build"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const (
	modulePath = "github.com/nordbriselabs/open-clubmanager/server"
	serverPkg  = modulePath + "/cmd/server"
	vectorsPkg = modulePath + "/internal/sync/vectors"
	// dbPkg is a known non-test dependency of the server. Finding it shows
	// that the walk really followed the module's own import graph.
	dbPkg = modulePath + "/internal/db"
)

// TestNotInServerBinary keeps package vectors out of the shipped server
// binary (issue #427). The package holds keys derived from public labels
// and registers the flag -write-vectors, so only test code may import it.
//
// It computes what go list -deps ./cmd/server would list from this module,
// for every desktop target, because a file behind a build constraint could
// import the package on one system only. The walk uses go/build in this
// process instead of running go list: it needs neither the go command nor
// the network, and the test cache sees every file it reads, so a new import
// is never hidden behind a cached result. Only packages of this module are
// followed. That is complete: vectors is an internal package, so only
// packages of this module can import it.
func TestNotInServerBinary(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", "..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err != nil {
		t.Fatalf("module root not found: %v", err)
	}
	for _, goos := range []string{"linux", "darwin", "windows"} {
		t.Run(goos, func(t *testing.T) {
			deps := moduleDeps(t, root, goos, serverPkg)
			for _, want := range []string{serverPkg, dbPkg} {
				if !slices.Contains(deps, want) {
					t.Fatalf("dependencies of %s do not include %s; the check would prove nothing. Found: %v", serverPkg, want, deps)
				}
			}
			if slices.Contains(deps, vectorsPkg) {
				t.Errorf("%s (GOOS=%s) depends on %s. That package holds test keys derived from public labels and registers the flag -write-vectors, so it must never be part of the server binary: import it from _test.go files only.", serverPkg, goos, vectorsPkg)
			}
		})
	}
}

// moduleDeps returns pkg and the packages of this module it imports
// directly or indirectly for goos, leaving out _test.go files.
func moduleDeps(t *testing.T, root, goos, pkg string) []string {
	t.Helper()
	ctx := build.Default
	ctx.GOOS = goos
	ctx.GOARCH = "amd64"
	ctx.CgoEnabled = false

	seen := map[string]bool{}
	queue := []string{pkg}
	for len(queue) > 0 {
		p := queue[0]
		queue = queue[1:]
		if seen[p] {
			continue
		}
		seen[p] = true
		rel := strings.TrimPrefix(strings.TrimPrefix(p, modulePath), "/")
		bp, err := ctx.ImportDir(filepath.Join(root, filepath.FromSlash(rel)), 0)
		if err != nil {
			t.Fatalf("read package %s for GOOS=%s: %v", p, goos, err)
		}
		for _, imp := range bp.Imports {
			if imp == modulePath || strings.HasPrefix(imp, modulePath+"/") {
				queue = append(queue, imp)
			}
		}
	}
	deps := make([]string, 0, len(seen))
	for p := range seen {
		deps = append(deps, p)
	}
	slices.Sort(deps)
	return deps
}
