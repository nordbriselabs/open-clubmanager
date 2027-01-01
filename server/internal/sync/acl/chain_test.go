package acl

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"slices"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
)

func cand(v *Version) Candidate { return Candidate{Path: v.Path(), Raw: v.Raw, Sig: v.Sig} }

func cands(vs ...*Version) []Candidate {
	var out []Candidate
	for _, v := range vs {
		out = append(out, cand(v))
	}
	return out
}

// next signs a valid version after prev with a's key, or with the root key.
func (f *fixture) next(prev *Version, ms uint64, root bool) *Version {
	f.t.Helper()
	a, key := prev.Next(f.a.ID, hlc.Timestamp{MS: ms}), f.a.Sign
	if root {
		a.Author, key = AuthorRoot, f.root.Sign
	}
	return f.mustVerify(prev, a, key)
}

// competing returns two valid versions following prev, ordered by hash.
func (f *fixture) competing(prev *Version) (small, large *Version) {
	f.t.Helper()
	x, y := f.next(prev, 100, false), f.next(prev, 101, false)
	if bytes.Compare(x.Sum[:], y.Sum[:]) < 0 {
		return x, y
	}
	return y, x
}

// resolve runs Resolve in both orders of c and checks that the order does
// not matter.
func (f *fixture) resolve(accepted *Version, c []Candidate) *Resolution {
	f.t.Helper()
	var pin *[32]byte
	if accepted != nil {
		pin = &accepted.Sum
	}
	res, err := Resolve(f.g, c, pin)
	if err != nil {
		f.t.Fatal(err)
	}
	reversed := slices.Clone(c)
	slices.Reverse(reversed)
	other, err := Resolve(f.g, reversed, pin)
	if err != nil {
		f.t.Fatal(err)
	}
	if !same(res.Chain, other.Chain) || (res.Fork == nil) != (other.Fork == nil) || !same(res.Remember, other.Remember) {
		f.t.Fatal("the result depends on the order of arrival")
	}
	return res
}

func same(a, b []*Version) bool {
	return slices.EqualFunc(a, b, func(x, y *Version) bool { return x.Sum == y.Sum })
}

func lost(res *Resolution) []*Version {
	var out []*Version
	for _, r := range res.Rejected {
		if r.Lost != nil && errors.Is(r.Err, ErrLostConcurrent) {
			out = append(out, r.Lost)
		}
	}
	return out
}

func TestResolveLinear(t *testing.T) {
	f := newFixture(t)
	v3 := f.next(f.v2, 100, false)
	for _, accepted := range []*Version{nil, f.v1, f.v2, v3} {
		// Duplicates are the same file from the folder and the local cache.
		res := f.resolve(accepted, cands(v3, f.v2, f.v1, f.v2, f.v1))
		if !same(res.Chain, []*Version{f.v1, f.v2, v3}) || res.Fork != nil || len(res.Rejected) != 0 || len(res.Remember) != 0 {
			t.Fatalf("chain %d, fork %v, rejected %v", len(res.Chain), res.Fork, res.Rejected)
		}
	}
}

// Two valid successors: the chain ends before them, whatever their hashes,
// and a device that accepted one of them keeps exactly that one.
func TestResolveStopsAtFork(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	onSmall, onLarge := f.next(small, 200, false), f.next(large, 201, false)
	all := cands(f.v1, f.v2, small, large, onSmall, onLarge)
	base := []*Version{f.v1, f.v2}
	for _, tc := range []struct {
		name     string
		accepted *Version
		chain    []*Version
		own      *Version // Tip("")
	}{
		{"new device", nil, base, nil},
		{"device behind the fork", f.v1, base, nil},
		{"device at the fork", f.v2, base, nil},
		{"accepted the smaller hash", small, append(slices.Clone(base), small), onSmall},
		{"accepted the larger hash", large, append(slices.Clone(base), large), onLarge},
		{"accepted a later version", onLarge, append(slices.Clone(base), large, onLarge), onLarge},
	} {
		res := f.resolve(tc.accepted, all)
		if !same(res.Chain, tc.chain) || res.Fork == nil || res.Fork.Version != 3 || res.Fork.RootConflict || len(res.Fork.Tips) != 2 || len(res.Rejected) != 0 {
			t.Errorf("%s: chain %d, fork %+v, rejected %v", tc.name, len(res.Chain), res.Fork, res.Rejected)
			continue
		}
		if res.Fork.Base == nil || res.Fork.Base.Sum != f.v2.Sum {
			t.Errorf("%s: common state %+v", tc.name, res.Fork.Base)
		}
		if own := res.Fork.Tip(""); (own == nil) != (tc.own == nil) || own != nil && own.Sum != tc.own.Sum {
			t.Errorf("%s: own branch %+v", tc.name, own)
		}
		if tip := res.Fork.Tip(onSmall.Hash()); tip == nil || !same(tip.Branch, []*Version{small, onSmall}) {
			t.Errorf("%s: tip by hash %+v", tc.name, tip)
		}
		if res.Fork.Tip(small.Hash()) != nil {
			t.Errorf("%s: a version with a successor is offered", tc.name)
		}
	}
}

// Only a root-signed version that extends one of the branches decides a
// fork; the branch with the higher one wins if the root key extended both.
func TestResolveRootDecides(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	onSmall, onLarge := f.next(small, 200, false), f.next(large, 201, false)
	rootSmall, rootLarge := f.next(small, 202, true), f.next(large, 203, true)
	rootAtFork := f.next(f.v2, 300, true)
	for _, tc := range []struct {
		name     string
		more     []*Version
		want     *Version // head, nil: undecided
		conflict bool
	}{
		{"none", []*Version{small, large, onSmall}, nil, false},
		{"on the smaller hash", []*Version{small, large, rootSmall}, rootSmall, false},
		{"on the larger hash", []*Version{small, large, onSmall, rootLarge}, rootLarge, false},
		{"further up", []*Version{small, large, onLarge, f.next(onLarge, 204, true)}, f.next(onLarge, 204, true), false},
		{"on both, equally high", []*Version{small, large, rootSmall, rootLarge}, nil, true},
		{"on both, one higher", []*Version{small, large, rootSmall, rootLarge, f.next(rootLarge, 205, true)}, f.next(rootLarge, 205, true), false},
		{"on both, admin versions do not count", []*Version{small, large, rootSmall, rootLarge, f.next(rootLarge, 206, false)}, nil, true},
		{"as one of the competitors", []*Version{rootAtFork, large}, nil, false},
	} {
		res := f.resolve(nil, cands(append([]*Version{f.v1, f.v2}, tc.more...)...))
		if tc.want == nil {
			if res.Fork == nil || res.Fork.RootConflict != tc.conflict || len(res.Chain) != 2 {
				t.Errorf("%s: chain %d, fork %+v", tc.name, len(res.Chain), res.Fork)
			}
			continue
		}
		if res.Fork != nil || res.Chain[len(res.Chain)-1].Sum != tc.want.Sum || len(lost(res)) == 0 {
			t.Errorf("%s: chain %d, fork %+v, lost %d", tc.name, len(res.Chain), res.Fork, len(lost(res)))
		}
	}
}

// The root decision is final: it moves a device off the branch it accepted,
// and later successors of the losing branch are rejected.
func TestResolveDecisionIsFinal(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	onLarge := f.next(large, 200, false)
	root := f.next(small, 201, true)
	late := f.next(onLarge, 202, false)
	res := f.resolve(onLarge, cands(f.v1, f.v2, small, large, onLarge, root, late))
	if !same(res.Chain, []*Version{f.v1, f.v2, small, root}) || res.Fork != nil {
		t.Fatalf("chain %d, fork %+v", len(res.Chain), res.Fork)
	}
	if !same(lost(res), []*Version{late, onLarge, large}) {
		t.Fatalf("lost %d versions", len(lost(res)))
	}
	// An admin revoked by the winning branch cannot reopen the fork with yet
	// another version, but one next to the root-signed version is a new fork.
	res = f.resolve(root, cands(f.v1, f.v2, small, large, onLarge, root, late, f.next(f.v2, 203, false)))
	if res.Fork != nil || res.Chain[len(res.Chain)-1].Sum != root.Sum {
		t.Fatal("a further competitor of the decided version reopened the fork")
	}
	res = f.resolve(root, cands(f.v1, f.v2, small, large, root, f.next(small, 204, false)))
	if res.Fork == nil || res.Fork.Version != 4 || res.Chain[len(res.Chain)-1].Sum != root.Sum {
		t.Fatalf("competitor of the root-signed version: fork %+v", res.Fork)
	}
}

// A second fork above the first: one root-signed version at the end of a
// branch decides both.
func TestResolveNestedFork(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	x, y := f.next(small, 200, false), f.next(small, 201, false)
	all := []*Version{f.v1, f.v2, small, large, x, y}
	res := f.resolve(small, cands(all...))
	if res.Fork == nil || res.Fork.Version != 3 || len(res.Fork.Tips) != 3 || res.Fork.Tip("") != nil {
		t.Fatalf("fork %+v", res.Fork)
	}
	root := f.next(y, 202, true)
	if res = f.resolve(small, cands(append(all, root)...)); res.Fork != nil || res.Chain[len(res.Chain)-1].Sum != root.Sum {
		t.Fatalf("after the decision: fork %+v", res.Fork)
	}
	// The device follows the decision up to an open fork above it.
	z := f.next(large, 203, true)
	p, q := f.next(z, 204, false), f.next(z, 205, false)
	res = f.resolve(small, cands(append(all, z, p, q)...))
	if res.Fork == nil || res.Fork.Version != 5 || !same(res.Chain, []*Version{f.v1, f.v2, large, z}) {
		t.Fatalf("fork above the decision: chain %d, fork %+v", len(res.Chain), res.Fork)
	}
	// Root-signed versions on both sides of the inner fork choose the outer
	// branch, but no chain up to them: the accepted one stays.
	inner := []*Version{f.v1, f.v2, small, large, f.next(large, 206, false), f.next(large, 207, false)}
	inner = append(inner, f.next(inner[4], 208, true), f.next(inner[5], 209, true))
	res = f.resolve(small, cands(inner...))
	if res.Fork == nil || !res.Fork.RootConflict || !same(res.Chain, []*Version{f.v1, f.v2, small}) {
		t.Fatalf("undecided inner fork: chain %d, fork %+v", len(res.Chain), res.Fork)
	}
}

// Tip.Rival is what a resolution has to exceed.
func TestForkRival(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	rootSmall, rootLarge := f.next(small, 200, true), f.next(large, 201, true)
	higher := f.next(rootLarge, 202, false)
	res := f.resolve(small, cands(f.v1, f.v2, small, large, rootSmall, rootLarge, higher))
	if own := res.Fork.Tip(""); own == nil || own.Sum != rootSmall.Sum || own.Rival != 4 {
		t.Fatalf("own tip %+v", own)
	}
	if other := res.Fork.Tip(higher.Hash()); other == nil || other.Rival != 4 {
		t.Fatalf("other tip %+v", other)
	}
}

// With the remembered versions alone a fork stays known, and undecided,
// after every file but the accepted chain is gone.
func TestResolveRemember(t *testing.T) {
	f := newFixture(t)
	small, large := f.competing(f.v2)
	onLarge := f.next(large, 200, false)
	for _, tc := range []struct {
		name   string
		more   []*Version
		rooted bool
	}{
		{"competitor", []*Version{small, large, onLarge}, false},
		{"root-signed on both", []*Version{small, large, onLarge, f.next(small, 201, true), f.next(onLarge, 202, true), f.next(f.next(small, 201, true), 203, true)}, true},
	} {
		all := append([]*Version{f.v1, f.v2}, tc.more...)
		first := f.resolve(small, cands(all...))
		again := f.resolve(first.Chain[len(first.Chain)-1], cands(append(slices.Clone(first.Chain), first.Remember...)...))
		if first.Fork == nil || again.Fork == nil || !same(first.Chain, again.Chain) || first.Fork.RootConflict != tc.rooted || again.Fork.RootConflict != tc.rooted {
			t.Errorf("%s: before %+v, after %+v", tc.name, first.Fork, again.Fork)
		}
	}

	// All are kept, also later ones of a branch: one left out would hide the rights
	// it gave. That holds while the fork is open and once it is decided.
	many := []*Version{f.v1, f.v2}
	for ms := range uint64(20) {
		v := f.next(f.v2, 300+ms, false)
		many = append(many, v, f.next(v, 400+ms, false))
	}
	if res := f.resolve(nil, cands(many...)); len(res.Remember) != 40 || len(res.Fork.Tips) != 20 {
		t.Errorf("%d remembered, %d tips", len(res.Remember), len(res.Fork.Tips))
	}
	many = append(many, f.next(many[3], 500, true))
	if res := f.resolve(nil, cands(many...)); len(res.Remember) != 38 || res.Fork != nil || len(res.Chain) != 5 {
		t.Errorf("%d remembered, %d in the chain, fork %v", len(res.Remember), len(res.Chain), res.Fork)
	}
}

func TestResolveIgnoresForgeries(t *testing.T) {
	f := newFixture(t)
	forger := newDevice(t)
	valid := f.mustVerify(f.v2, f.v2.Next(f.a.ID, hlc.Timestamp{MS: 300}), f.a.Sign)

	// A forged version 3 by an unknown key, with a hash that may be smaller.
	forged := f.v2.Next(f.a.ID, hlc.Timestamp{MS: 301})
	forged.Roles[RoleCoach] = DefaultRoles()[RoleBoard]
	fRaw, fSig := f.sign(forged, forger.Sign)
	// An unsigned version 3 (signature of other content).
	unsigned := f.v2.Next(f.a.ID, hlc.Timestamp{MS: 302})
	uRaw, _ := f.sign(unsigned, f.a.Sign)
	// The revoked admin C tries to undo its revocation.
	byRevoked := f.v2.Next(f.c.ID, hlc.Timestamp{MS: 303})
	rRaw, rSig := f.sign(byRevoked, f.c.Sign)
	// The coach B, a member without admin rights, signs a version.
	byMember := f.v2.Next(f.b.ID, hlc.Timestamp{MS: 304})
	mRaw, mSig := f.sign(byMember, f.b.Sign)

	cands := []Candidate{
		// The valid file under a wrong version, listed before the real one:
		// it must not shadow it.
		{Path: layout.ACLPath(4, valid.Sum), Raw: valid.Raw, Sig: valid.Sig},
		// Nor must a copy with a broken signature, as anyone with access to
		// the folder can cause.
		{Path: f.v2.Path(), Raw: f.v2.Raw, Sig: f.v1.Sig},
		cand(f.v1), cand(f.v2), cand(valid),
		{Path: layout.ACLPath(3, sum(fRaw)), Raw: fRaw, Sig: fSig},
		{Path: layout.ACLPath(3, sum(uRaw)), Raw: uRaw, Sig: valid.Sig},
		{Path: layout.ACLPath(3, sum(rRaw)), Raw: rRaw, Sig: rSig},
		{Path: layout.ACLPath(3, sum(mRaw)), Raw: mRaw, Sig: mSig},
		{Path: "acl/00000003-0000000000000000.json", Raw: valid.Raw, Sig: valid.Sig},
		{Path: "acl/00000003-abc (conflicted copy).json", Raw: valid.Raw, Sig: valid.Sig},
	}
	res := f.resolve(f.v2, cands)
	if len(res.Chain) != 3 || res.Chain[2].Sum != valid.Sum || res.Fork != nil {
		t.Fatalf("chain has %d versions, fork %+v", len(res.Chain), res.Fork)
	}
	want := map[error]int{ErrBadSignature: 3, ErrNotAuthorized: 2, ErrMalformed: 2, ErrBadPrev: 1}
	got := map[error]int{}
	for _, r := range res.Rejected {
		for e := range want {
			if errors.Is(r.Err, e) {
				got[e]++
			}
		}
	}
	for e, n := range want {
		if got[e] != n && e != ErrBadSignature {
			t.Errorf("%v: %d rejections, want %d (all: %v)", e, got[e], n, res.Rejected)
		}
	}
	if got[ErrBadSignature] < 2 {
		t.Errorf("bad signatures: %v", res.Rejected)
	}
}

func TestResolveRequiresGenesisRoot(t *testing.T) {
	f := newFixture(t)
	other := newFixture(t) // another club's root, same club id
	res, err := Resolve(other.g, cands(f.v1, f.v2), nil)
	if err != nil || len(res.Chain) != 0 || len(res.Rejected) != 2 {
		t.Fatalf("%+v, %v", res, err)
	}
}

// The accepted version must be in the chain (§8.4).
func TestResolveRollback(t *testing.T) {
	f := newFixture(t)
	for _, c := range [][]Candidate{nil, cands(f.v1), cands(f.v2)} {
		if _, err := Resolve(f.g, c, &f.v2.Sum); !errors.Is(err, ErrRollback) {
			t.Errorf("%d files: %v", len(c), err)
		}
	}
	if res, err := Resolve(f.g, nil, nil); err != nil || len(res.Chain) != 0 || res.Fork != nil {
		t.Errorf("nothing accepted, no files: %+v, %v", res, err)
	}
}

func sum(b []byte) [32]byte { return sha256.Sum256(b) }
