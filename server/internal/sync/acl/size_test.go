package acl

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// The sizes MaxFile is derived from: a removed device with a cutoff in every scope, and a
// new epoch in every scope, as the largest change of rights causes.
func TestMaxFileHoldsEveryClub(t *testing.T) {
	f := newFixture(t)
	size := func(a *ACL) int {
		raw, err := a.Encode()
		if err != nil {
			t.Fatal(err)
		}
		return len(raw)
	}
	small := f.v1.ACL.Clone()
	hash := wire.Hash(nil)
	device := small.Devices[0]
	device.Person, device.DeviceName = "", "x" // the field is left out if empty
	device.Status, device.RevokedIn, device.AddedIn = StatusRevoked, 99_999_999, 99_999_999
	device.Cutoff = map[db.Scope]Cutoff{}
	for _, s := range db.Scopes {
		device.Cutoff[s] = Cutoff{Seq: math.MaxInt64, Hash: &hash}
	}
	before := size(small)
	with := small.Clone()
	with.Devices = append(with.Devices, device)
	if got := size(with) - before; got > 3<<9 {
		t.Errorf("a device takes %d bytes, more than the derivation says", got)
	}
	with = small.Clone()
	for _, s := range db.Scopes {
		with.KeyChecks[s] = append(with.KeyChecks[s], hash)
	}
	if got := size(with) - before; got > 400 {
		t.Errorf("a change of rights takes %d bytes, more than the derivation says", got)
	}
	// With 64 skipped epochs in every scope (club.maxSkippedEpochs).
	for _, s := range db.Scopes {
		with.KeyChecks[s] = append(with.KeyChecks[s], slices.Repeat([]string{hash}, 64)...)
	}
	if got := size(with) - before; got > 24<<10 {
		t.Errorf("a change of rights with skipped epochs takes %d bytes, more than the derivation says", got)
	}
	// The names, with characters that JSON writes with six.
	named := small.Clone()
	named.Devices[0].Person, named.Devices[0].DeviceName = strings.Repeat("<", MaxName), strings.Repeat("&", MaxName)
	if got := size(named) - before; got > 13<<10 {
		t.Errorf("the names take %d bytes, more than the derivation says", got)
	}

	// Far more than any small club has: 1,000 removed devices with long names, and 5,000
	// changes of rights in every scope. It stays below a third of the limit.
	device.Person, device.DeviceName = strings.Repeat("ä", 100), strings.Repeat("ü", 100)
	with = small.Clone()
	with.Devices = append(with.Devices, slices.Repeat([]Device{device}, 1000)...)
	for _, s := range db.Scopes {
		with.KeyChecks[s] = slices.Repeat([]string{hash}, 5000)
	}
	if got := size(with); got > MaxFile/3 {
		t.Errorf("a very large club takes %d of %d bytes", got, MaxFile)
	}
}

// No device signs a list that the others would not read. One that has just the largest
// size is fine.
func TestSignLimit(t *testing.T) {
	f := newFixture(t)
	a := f.v1.ACL.Clone()
	raw, err := a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	a.Devices[0].Person += strings.Repeat("x", MaxFile-len(raw))
	if raw, sig, err := Sign(a, f.root.Sign); err != nil || len(raw) != MaxFile {
		t.Fatalf("largest list: %d bytes, %v", len(raw), err)
	} else if _, err := Verify(f.g, nil, raw, sig); err != nil {
		t.Errorf("largest list: %v", err)
	}
	a.Devices[0].Person += "x"
	if raw, sig, err := Sign(a, f.root.Sign); !errors.Is(err, ErrTooLarge) || raw != nil || sig != nil {
		t.Errorf("one byte more: %d bytes, %v", len(raw), err)
	}
}

// A file that is too large is rejected like a damaged one and hides no valid version,
// also not one of the same name.
func TestResolveTooLarge(t *testing.T) {
	f := newFixture(t)
	other := layout.ACLPath(2, [32]byte{1})
	c := append([]Candidate{{Path: f.v2.Path(), TooLarge: true}, {Path: other, TooLarge: true}}, cands(f.v1, f.v2)...)
	res := f.resolve(nil, c)
	if !same(res.Chain, []*Version{f.v1, f.v2}) || len(res.Rejected) != 2 {
		t.Fatalf("chain %v, rejected %v", res.Chain, res.Rejected)
	}
	for _, r := range res.Rejected {
		if !errors.Is(r.Err, ErrMalformed) || !errors.Is(r.Err, ErrTooLarge) {
			t.Error(fmt.Errorf("%s: %w", r.Path, r.Err))
		}
	}
}
