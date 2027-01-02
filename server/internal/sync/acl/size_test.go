package acl

import (
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/hlc"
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

// A list that is too large gets shorter names, only as short as needed, and is then a valid
// next version. Without names to shorten it is refused.
func TestSignShortened(t *testing.T) {
	f := newFixture(t)
	device := f.v2.ACL.Devices[0]
	draft := func(devices ...Device) *ACL {
		next := f.v2.Next(AuthorRoot, hlc.Timestamp{MS: 500})
		next.Devices = append(next.Devices, devices...)
		return next
	}
	t.Run("fits", func(t *testing.T) {
		next := draft()
		next.Devices[0].Person = strings.Repeat("x", 2*MaxName)
		raw, _, err := SignShortened(next, f.root.Sign)
		if err != nil || len(next.Devices[0].Person) != 2*MaxName || len(raw) < 2*MaxName {
			t.Errorf("list of %d bytes with a name of %d, %v", len(raw), len(next.Devices[0].Person), err)
		}
	})
	t.Run("one long name", func(t *testing.T) {
		next := draft()
		next.Devices[0].Person = "x" + strings.Repeat("ü", MaxFile/2)
		raw, sig, err := SignShortened(next, f.root.Sign)
		if err != nil {
			t.Fatal(err)
		}
		v, err := Verify(f.g, f.v2, raw, sig)
		if err != nil {
			t.Fatal(err)
		}
		// Cut before the character that would not fit as a whole.
		if got := v.Devices[0].Person; got != "x"+strings.Repeat("ü", MaxName/2-1) {
			t.Errorf("name of %d bytes", len(got))
		}
		if v.Devices[1].Person != f.v2.Devices[1].Person || v.Devices[0].DeviceName != f.v2.Devices[0].DeviceName {
			t.Error("a short name changed")
		}
	})
	t.Run("many names", func(t *testing.T) {
		// Each name is allowed, and they take a multiple of the limit in JSON.
		device := device
		device.Person, device.DeviceName = strings.Repeat("<", MaxName), strings.Repeat("ab", 50)
		next := draft(slices.Repeat([]Device{device}, 5000)...)
		raw, _, err := SignShortened(next, f.root.Sign)
		if err != nil || len(raw) > MaxFile {
			t.Fatalf("%d bytes, %v", len(raw), err)
		}
		last := next.Devices[len(next.Devices)-1]
		if len(last.Person) != 256 || len(last.DeviceName) != 100 {
			t.Errorf("names of %d and %d bytes", len(last.Person), len(last.DeviceName))
		}
	})
	t.Run("role of a removed device", func(t *testing.T) {
		device := device
		device.Status, device.Role = StatusRevoked, strings.Repeat("x", MaxFile)
		next := draft(device)
		if _, _, err := SignShortened(next, f.root.Sign); err != nil || len(next.Devices[len(next.Devices)-1].Role) != MaxName {
			t.Errorf("removed: %v", err)
		}
		device.Status = StatusActive
		if _, _, err := SignShortened(draft(device), f.root.Sign); !errors.Is(err, ErrTooLarge) {
			t.Errorf("active: %v", err)
		}
	})
}

// It makes no difference which files come from the folder and which are known already, nor
// in which order the folder lists them.
func TestResolveFolderLikeResolve(t *testing.T) {
	f := newFixture(t)
	x, y := f.competing(f.v2)
	decided := f.next(y, 400, true)
	damaged := cand(f.v2)
	damaged.Sig = f.v1.Sig
	for name, versions := range map[string][]*Version{"fork": {f.v1, f.v2, x, y}, "decided": {f.v1, f.v2, x, y, decided}} {
		want := f.resolve(nil, cands(versions...))
		for split := range 1 << len(versions) {
			folder := Folder{}
			files := map[string]Candidate{}
			var local []Candidate
			for i, v := range versions {
				if split&(1<<i) == 0 {
					local = append(local, cand(v))
					continue
				}
				files[v.Path()] = cand(v)
				folder.Paths = append([]string{v.Path()}, folder.Paths...)
			}
			rejected := len(want.Rejected)
			if split&2 == 0 {
				// The version is known, and the folder has a damaged copy.
				files[damaged.Path] = damaged
				folder.Paths = append(folder.Paths, damaged.Path)
				rejected++
			}
			gone := layout.ACLPath(3, [32]byte{1}) // between listing and reading
			folder.Paths = append(folder.Paths, gone)
			folder.Read = func(path string) (*Candidate, error) {
				if c, ok := files[path]; ok {
					return &c, nil
				}
				return nil, nil
			}
			got, err := ResolveFolder(f.g, folder, local, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !same(got.Chain, want.Chain) || !same(got.Remember, want.Remember) || !same(lost(got), lost(want)) ||
				(got.Fork == nil) != (want.Fork == nil) || len(got.Rejected) != rejected {
				t.Errorf("%s, split %b: chain of %d, fork %v, rejected %v", name, split, len(got.Chain), got.Fork, got.Rejected)
			}
		}
	}
	broken := errors.New("not readable")
	_, err := ResolveFolder(f.g, Folder{Paths: []string{f.v1.Path()}, Read: func(string) (*Candidate, error) { return nil, broken }}, nil, nil)
	if !errors.Is(err, broken) {
		t.Errorf("unreadable file: %v", err)
	}
}

// The reason of a rejection does not grow with the file, and still says which rule it is.
func TestShortReason(t *testing.T) {
	long := strings.Repeat("ü", MaxFile/2)
	for _, rule := range []error{ErrMalformed, ErrNotAuthorized, ErrMissingPrev} {
		err := shortened(fmt.Errorf("%w: %s", rule, long))
		if !errors.Is(err, rule) || len(err.Error()) > maxReason+10 || !strings.HasPrefix(err.Error(), rule.Error()) {
			t.Errorf("%d bytes: %.100v", len(err.Error()), err)
		}
		if short := fmt.Errorf("%w: short", rule); shortened(short) != short {
			t.Errorf("changed %v", short)
		}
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
