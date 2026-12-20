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

// targets are the systems the server is built for. The first four are the
// release matrix in .github/workflows/release.yml; linux/arm64 and
// windows/arm64 are cheap extra coverage.
var targets = []struct{ goos, goarch string }{
	{"linux", "amd64"},
	{"windows", "amd64"},
	{"darwin", "amd64"},
	{"darwin", "arm64"},
	{"linux", "arm64"},
	{"windows", "arm64"},
}

// TestNotInServerBinary keeps package vectors out of the shipped server
// binary (issue #427). The package holds keys derived from public labels
// and registers the flag -write-vectors, so only test code may import it.
//
// It computes what go list -deps ./cmd/server would list from this module,
// for each GOOS/GOARCH pair in targets, because a file behind a build
// constraint could import the package on one system or architecture only.
// The walk uses CGO_ENABLED=0 like the release build; local builds use the
// default cgo setting, so a cgo-only file importing vectors would slip
// through, but the module has no cgo files today. The walk uses go/build in this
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
	for _, tg := range targets {
		t.Run(tg.goos+"_"+tg.goarch, func(t *testing.T) {
			deps := moduleDeps(t, root, tg.goos, tg.goarch, serverPkg)
			for _, want := range []string{serverPkg, dbPkg} {
				if !slices.Contains(deps, want) {
					t.Fatalf("dependencies of %s do not include %s; the check would prove nothing. Found: %v", serverPkg, want, deps)
				}
			}
			if slices.Contains(deps, vectorsPkg) {
				t.Errorf("%s (GOOS=%s GOARCH=%s) depends on %s. That package holds test keys derived from public labels and registers the flag -write-vectors, so it must never be part of the server binary: import it from _test.go files only.", serverPkg, tg.goos, tg.goarch, vectorsPkg)
			}
		})
	}
}

// moduleDeps returns pkg and the packages of this module it imports
// directly or indirectly for goos/goarch, leaving out _test.go files.
func moduleDeps(t *testing.T, root, goos, goarch, pkg string) []string {
	t.Helper()
	ctx := build.Default
	ctx.GOOS = goos
	ctx.GOARCH = goarch
	ctx.CgoEnabled = false
	// build.Default carries the tool tags of the Go toolchain running the
	// test (GOEXPERIMENT tags, GOAMD64 levels such as amd64.v1). They
	// belong to the host, not to the target, so they are dropped.
	ctx.ToolTags = nil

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
