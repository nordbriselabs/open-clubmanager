package club

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/transport"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// These tests cover the files anybody who can write to the folder can make very large.

// smallReads fails the test when a file of a key or a join is read without a small limit.
type smallReads struct {
	*transport.Memory
	t *testing.T
}

func (r smallReads) small(path string) bool {
	return strings.HasPrefix(path, "keys/") || strings.HasPrefix(path, "requests/") || strings.HasPrefix(path, "invites/")
}

func (r smallReads) Get(ctx context.Context, path string) ([]byte, error) {
	if r.small(path) {
		r.t.Errorf("%s read without a limit", path)
	}
	return r.Memory.Get(ctx, path)
}

func (r smallReads) GetLimited(ctx context.Context, path string, limit int64) ([]byte, error) {
	if r.small(path) && limit > 16<<10 {
		r.t.Errorf("%s read up to %d bytes", path, limit)
	}
	return r.Memory.GetLimited(ctx, path, limit)
}

// grown returns raw with so much white space that it is larger than every limit for the
// files of keys and joins. JSON stays well-formed.
func grown(raw []byte) []byte { return append(slices.Clone(raw), bytes.Repeat([]byte(" "), 1<<20)...) }

// grow makes the file at path too large and returns what it held.
func grow(t *testing.T, mem *transport.Memory, path string) []byte {
	t.Helper()
	raw, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	mem.Put(path, grown(raw))
	return raw
}

// A key file that is too large is one with a wrong key: the sync goes on, the copy is used
// if there is one, and the right file may still arrive.
func TestKeyFileTooLarge(t *testing.T) {
	s := newForkSetup(t)
	s.b.club.tr = smallReads{s.mem, t}
	ref := KeyRef{db.Scopes[0], 1}
	forget := func() {
		t.Helper()
		if _, err := s.b.conn.Exec(`DELETE FROM sync_keys WHERE scope = ?`, ref.Scope); err != nil {
			t.Fatal(err)
		}
	}
	path := layout.KeyPath(ref.Scope, ref.Epoch, s.b.dev.ID)
	good := grow(t, s.mem, path)
	forget()
	if res := s.b.refresh(); !slices.Equal(res.BadKeys, []KeyRef{ref}) || len(res.MissingKeys) != 0 {
		t.Fatalf("bad %v, missing %v", res.BadKeys, res.MissingKeys)
	}
	check := s.base.KeyChecks[ref.Scope][0]
	if _, err := s.b.club.LostKey(ctx, ref.Scope, ref.Epoch, check); !errors.Is(err, ErrMissingKey) || errors.Is(err, ErrKeyUnreadable) {
		t.Errorf("lost key: %v", err)
	}
	second, err := copyPath(ref.Scope, ref.Epoch, s.b.dev.ID, check)
	if err != nil {
		t.Fatal(err)
	}
	s.mem.Put(second, good)
	if res := s.b.refresh(); len(res.BadKeys) != 0 {
		t.Errorf("with the copy: bad %v", res.BadKeys)
	}
	forget()
	s.mem.Put(second, grown(good))
	s.mem.Put(path, good)
	if res := s.b.refresh(); len(res.BadKeys) != 0 {
		t.Errorf("with the right file: bad %v", res.BadKeys)
	}
	// Something too large has the name of the copy this device would write.
	if err := s.b.club.parkKey(ctx, ref.Scope, ref.Epoch, good); !errors.Is(err, ErrKeyConflict) {
		t.Errorf("park: %v", err)
	}
}

// padding adds a large stanza that no identity reads to an age file.
type padding struct{}

func (padding) Wrap([]byte) ([]*age.Stanza, error) {
	return []*age.Stanza{{Type: "padding", Body: make([]byte, 64<<10)}}, nil
}

// An earlier app version may have stored a key from a larger file. Its copy in the folder
// is one this device reads again.
func TestParkedKeyIsReadable(t *testing.T) {
	s := newForkSetup(t)
	scope := db.Scopes[0]
	k := s.b.key(scope, 1)
	var wrapped bytes.Buffer
	w, err := age.Encrypt(&wrapped, s.b.dev.Age.Recipient(), padding{})
	if err == nil {
		_, err = w.Write(k)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		t.Fatal(err)
	}
	if got, err := keys.Unwrap(wrapped.Bytes(), s.b.dev.Age); err != nil || !bytes.Equal(got, k) {
		t.Fatalf("setup: %v", err)
	}
	if err := s.b.club.parkKey(ctx, scope, 1, wrapped.Bytes()); err != nil {
		t.Fatal(err)
	}
	second, err := copyPath(scope, 1, s.b.dev.ID, s.base.KeyChecks[scope][0])
	if err != nil {
		t.Fatal(err)
	}
	if have, err := s.mem.Get(ctx, second); err != nil || len(have) > 4<<10 {
		t.Errorf("copy of %d bytes, %v", len(have), err)
	}
	if err := s.mem.Delete(ctx, layout.KeyPath(scope, 1, s.b.dev.ID)); err != nil {
		t.Fatal(err)
	}
	if _, err := s.b.conn.Exec(`DELETE FROM sync_keys WHERE scope = ?`, scope); err != nil {
		t.Fatal(err)
	}
	if res := s.b.refresh(); len(res.BadKeys) != 0 || len(res.MissingKeys) != 0 {
		t.Errorf("bad %v, missing %v", res.BadKeys, res.MissingKeys)
	}
}

// manyInvalid is a folder with many large invalid ACL files, made only when they are read.
// It notes the most memory in use at a read.
type manyInvalid struct {
	transport.Transport
	files map[string]func() []byte
	start uint64
	most  uint64
}

func inUse() uint64 {
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return m.HeapAlloc
}

func (m *manyInvalid) List(c context.Context, prefix string) ([]transport.FileInfo, error) {
	out, err := m.Transport.List(c, prefix)
	if prefix == layout.ACLDir {
		for p := range m.files {
			out = append(out, transport.FileInfo{Path: p}, transport.FileInfo{Path: layout.SigPath(p)})
		}
	}
	return out, err
}

func (m *manyInvalid) GetLimited(c context.Context, path string, limit int64) ([]byte, error) {
	if now := inUse(); now > m.start {
		m.most = max(m.most, now-m.start)
	}
	if file := m.files[path]; file != nil {
		return file(), nil
	}
	if m.files[strings.TrimSuffix(path, layout.SigSuffix)] != nil {
		return []byte("no signature"), nil
	}
	return m.Transport.GetLimited(c, path, limit)
}

// Invalid ACL files are dropped one by one. What is left of each is its name and a short
// reason, also if the reason quotes the file.
func TestManyInvalidACLFiles(t *testing.T) {
	s := newForkSetup(t)
	const size, each = 1 << 20, 16
	m := &manyInvalid{Transport: s.mem, files: map[string]func() []byte{}}
	start := `{"prev": "` + s.base.Hash() + `", `
	for kind, format := range map[string]string{
		"type":   start + `"type": "%d%s"}`,
		"field":  start + `"%d%s": 1}`,
		"author": start + `"type": "ocm.acl", "club_id": "` + s.a.club.Genesis().ClubID + `", "version": 4, "created_hlc": "%d", "author": "%s"}`,
	} {
		for i := range each {
			file := func() []byte { return fmt.Appendf(nil, format, i, strings.Repeat(kind[:1], size)) }
			m.files[layout.ACLPath(4, sha256.Sum256(file()))] = file
		}
	}
	next := s.signed(s.a, s.base, 100, nil)
	s.publish(next)
	m.start = inUse()
	s.b.club.tr = m
	res := s.b.refresh()
	if s.b.club.Head().Sum != next.Sum {
		t.Errorf("head %d", s.b.club.Head().ACL.Version)
	}
	if len(res.Rejected) != len(m.files) {
		t.Errorf("%d rejected of %d", len(res.Rejected), len(m.files))
	}
	for _, r := range res.Rejected {
		if m.files[r.Path] == nil || len(r.Err.Error()) > 500 || !errors.Is(r.Err, acl.ErrMalformed) && !errors.Is(r.Err, acl.ErrNotAuthorized) {
			t.Errorf("%s: %d bytes: %.200v", r.Path, len(r.Err.Error()), r.Err)
		}
	}
	after := max(inUse(), m.start) - m.start
	runtime.KeepAlive(res)
	if limit := uint64(8 * size); m.most > limit || after > limit {
		t.Errorf("%d MiB in use while reading, %d MiB afterwards, for %d MiB of invalid files", m.most>>20, after>>20, len(m.files)*size>>20)
	}
	st, err := s.b.club.PreviewRecovery(ctx, s.kit)
	if err != nil || st.Gaps != (Gaps{InvalidFile: true}) || st.Head.Sum != next.Sum {
		t.Errorf("preview %+v, %v", st, err)
	}
}

// Versions whose files arrive in the wrong order count as soon as the one before them is
// there, whether it is in the folder or only on this device.
func TestACLFilesInWrongOrder(t *testing.T) {
	s := newForkSetup(t)
	v4 := s.signed(s.a, s.base, 100, nil)
	v5, rival := s.signed(s.a, v4, 200, nil), s.signed(s.c, v4, 201, nil)
	s.publish(v5)
	if res := s.b.refresh(); len(res.Rejected) != 1 || !errors.Is(res.Rejected[0].Err, acl.ErrMissingPrev) || s.b.club.Head().Sum != s.base.Sum {
		t.Fatalf("without the one before: %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
	}
	s.publish(v4)
	if res := s.b.refresh(); len(res.Rejected) != 0 || s.b.club.Head().Sum != v5.Sum {
		t.Fatalf("with it: %v, head %d", res.Rejected, s.b.club.Head().ACL.Version)
	}
	s.remove(v4)
	s.publish(rival)
	s.b.refresh()
	s.b.mustFork(v5)
}

// joinSetup is a club with a request of b, on a folder that checks the limits.
func joinSetup(t *testing.T) (mem *transport.Memory, a, b *node) {
	t.Helper()
	mem = transport.NewMemory()
	a, b = newNode(t, "a", smallReads{mem, t}), newNode(t, "b", smallReads{mem, t})
	a.create("TSV").Wipe()
	b.join(a.invite(acl.RoleCoach))
	return mem, a, b
}

// A request or signature that is too large is a malformed request, which the admin can
// still remove.
func TestJoinRequestTooLarge(t *testing.T) {
	for _, file := range []string{"request", "signature"} {
		t.Run(file, func(t *testing.T) {
			mem, a, b := joinSetup(t)
			path := layout.RequestPath(b.dev.ID)
			if file == "signature" {
				path = layout.SigPath(path)
			}
			good := grow(t, mem, path)
			if r := a.requests(); len(r) != 1 || !errors.Is(r[0].Err, ErrBadRequest) || r[0].DeviceID != b.dev.ID {
				t.Fatalf("requests %+v", r)
			}
			mem.Put(path, good)
			if r := a.requests(); len(r) != 1 || r[0].Err != nil {
				t.Fatalf("with the right file: %+v", r)
			}
			grow(t, mem, path)
			if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
				t.Fatal(err)
			}
			if r := a.requests(); len(r) != 0 {
				t.Errorf("after the rejection: %+v", r)
			}
		})
	}
}

// The largest request an app writes: both names have the largest size and consist of
// characters that JSON writes with six.
func TestLargestJoinRequest(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", mem), newNode(t, "b", mem)
	a.create("TSV").Wipe()
	name := strings.Repeat("<", acl.MaxName)
	if _, err := Join(ctx, b.conn, b.dev, mem, a.invite(acl.RoleCoach), name, name); err != nil {
		t.Fatal(err)
	}
	if r := a.requests(); len(r) != 1 || r[0].Err != nil || r[0].Person != name {
		t.Errorf("%d requests, first: %v", len(r), r[0].Err)
	}
	if raw, err := mem.Get(ctx, layout.RequestPath(b.dev.ID)); err != nil || len(raw) > 13<<10 {
		t.Errorf("request of %d bytes, more than the derivation of maxRequestFile says, %v", len(raw), err)
	}
}

// The sizes maxJoinFile is derived from.
func TestJoinFilesStaySmall(t *testing.T) {
	mem, a, b := joinSetup(t)
	a.requests()
	b.refresh()
	a.requests()
	sizes := map[layout.Kind]int{}
	note := func() {
		t.Helper()
		files, err := mem.List(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range files {
			if e, ok := layout.Parse(f.Path); ok {
				sizes[e.Kind] = max(sizes[e.Kind], int(f.Size))
			}
		}
	}
	note()
	if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
		t.Fatal(err)
	}
	note()
	for _, k := range []layout.Kind{layout.KindChallenge, layout.KindReveal, layout.KindInvite, layout.KindRejection} {
		if sizes[k] == 0 || sizes[k] >= 400 {
			t.Errorf("kind %v: %d bytes", k, sizes[k])
		}
	}
}

// Challenge and reveal that are too large are foreign files, as no device writes them.
func TestHandshakeFileTooLarge(t *testing.T) {
	t.Run("challenge before the new device read it", func(t *testing.T) {
		mem, a, b := joinSetup(t)
		a.requests()
		grow(t, mem, layout.ChallengePath(b.dev.ID))
		if r := a.requests(); len(r) != 1 || !errors.Is(r[0].Err, ErrForeignFile) {
			t.Errorf("admin: %+v", r)
		}
		if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinForeignChallenge) {
			t.Errorf("new device: %v", err)
		}
	})
	t.Run("challenge afterwards", func(t *testing.T) {
		mem, a, b := joinSetup(t)
		a.requests()
		b.refresh()
		grow(t, mem, layout.ChallengePath(b.dev.ID))
		b.refresh()
		if st := b.joinState(); !st.Warning || st.Code == "" {
			t.Errorf("state %+v", st)
		}
	})
	t.Run("reveal", func(t *testing.T) {
		mem, a, b := joinSetup(t)
		a.requests()
		b.refresh()
		grow(t, mem, layout.RevealPath(b.dev.ID))
		b.refresh()
		if st := b.joinState(); !st.Warning {
			t.Errorf("state %+v", st)
		}
		if r := a.requests(); len(r) != 1 || !errors.Is(r[0].Err, ErrForeignFile) || r[0].Ready {
			t.Errorf("admin: %+v", r)
		}
	})
	t.Run("challenge of a request that is gone", func(t *testing.T) {
		mem, a, b := joinSetup(t)
		a.requests()
		path := layout.ChallengePath(b.dev.ID)
		grow(t, mem, path)
		if err := mem.Delete(ctx, layout.RequestPath(b.dev.ID)); err != nil {
			t.Fatal(err)
		}
		a.requests()
		if _, err := mem.Get(ctx, path); err != nil {
			t.Errorf("the foreign file was deleted: %v", err)
		}
	})
}

// putStranger writes a request of a new device for the invite of code, which the device
// signed. The code need not belong to an invite. It returns the id of the device.
func putStranger(t *testing.T, mem *transport.Memory, a *node, code string) string {
	t.Helper()
	k, err := identity.Generate()
	if err != nil {
		t.Fatal(err)
	}
	n := &node{dev: identity.NewDevice(k)}
	putNames(t, mem, a, n, code, [2]string{"Stranger", strings.Repeat("x", acl.MaxName)})
	return n.dev.ID
}

// Anybody who can write to the folder can write any number of faulty requests. Only some are
// shown, of none the content is kept, and they displace neither a valid request nor one that
// has the right proof but comes too late. Rejecting the shown ones makes room for the others.
func TestManyFaultyRequests(t *testing.T) {
	mem := transport.NewMemory()
	a, b, late := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "late", mem)
	a.create("TSV").Wipe()
	inv, err := a.club.CreateInvite(ctx, acl.RoleCoach, "", time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	late.join(inv.Code)
	a.club.Now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	unknown := FormatInviteCode([]byte("12345"), bytes.Repeat([]byte{7}, inviteSecretSize))
	faulty := map[string]bool{}
	for i := range 2*maxShownRequests + 3 {
		id := putStranger(t, mem, a, unknown)
		if i%2 == 0 {
			mem.Put(layout.RequestPath(id), []byte("{}"))
		}
		faulty[id] = true
	}
	b.join(a.invite(acl.RoleCoach))

	for len(faulty) > 0 {
		reqs, shown, listed := a.requests(), 0, map[string]error{}
		for _, r := range reqs {
			listed[r.DeviceID] = r.Err
			if r.Err != nil && (r.raw != nil || r.commit != nil) {
				t.Errorf("content of a faulty request kept: %v", r.Err)
			}
			if faulty[r.DeviceID] {
				shown++
			}
		}
		if want := min(len(faulty), maxShownRequests); shown != want {
			t.Fatalf("%d of %d faulty requests shown, want %d", shown, len(faulty), want)
		}
		if err, ok := listed[b.dev.ID]; !ok || err != nil {
			t.Errorf("valid request: listed %v, %v", ok, err)
		}
		if !errors.Is(listed[late.dev.ID], ErrInviteExpired) {
			t.Errorf("request with an expired invite: %v", listed[late.dev.ID])
		}
		for id := range listed {
			if faulty[id] {
				if err := a.club.RejectRequest(ctx, id); err != nil {
					t.Fatal(err)
				}
				delete(faulty, id)
			}
		}
	}
	a.approveOnly(b)
}

// Somebody who knows a code can write any number of valid requests for it. They contest the
// invite, whichever is read first, and only some are shown. Other invites are not affected.
func TestManyRequestsOfOneInvite(t *testing.T) {
	for _, pinned := range []bool{false, true} {
		t.Run(fmt.Sprintf("pinned %v", pinned), func(t *testing.T) {
			mem := transport.NewMemory()
			a, b, other := newNode(t, "a", mem), newNode(t, "b", mem), newNode(t, "other", mem)
			a.create("TSV").Wipe()
			code := a.invite(acl.RoleCoach)
			b.join(code)
			if pinned {
				a.exchange(b)
			}
			for range maxShownRequests + 5 {
				putStranger(t, mem, a, code)
			}
			other.join(a.invite(acl.RoleCoach))
			contested := 0
			for _, r := range a.requests() {
				switch {
				case r.DeviceID == other.dev.ID:
					if r.Err != nil {
						t.Errorf("request of another invite: %v", r.Err)
					}
				case !errors.Is(r.Err, ErrContested) || r.raw != nil || r.commit != nil:
					t.Errorf("request %s: %v, content of %d bytes", r.DeviceID, r.Err, len(r.raw))
				default:
					contested++
				}
			}
			if contested != maxShownRequests {
				t.Errorf("%d contested requests shown", contested)
			}
			if _, err := a.club.Approve(ctx, b.dev.ID, "000000"); !errors.Is(err, ErrContested) && !errors.Is(err, ErrNoRequest) {
				t.Errorf("approve: %v", err)
			}
			a.approveOnly(other)
		})
	}
}

// An invite marker that is too large is none, and the admin device replaces it.
func TestInviteMarkerTooLarge(t *testing.T) {
	mem := transport.NewMemory()
	a, b := newNode(t, "a", smallReads{mem, t}), newNode(t, "b", smallReads{mem, t})
	a.create("TSV").Wipe()
	code := a.invite(acl.RoleCoach)
	id, secret, err := ParseInviteCode(code)
	if err != nil {
		t.Fatal(err)
	}
	path := layout.InvitePath(InviteMarker(InviteVersion, id, secret))
	good := grow(t, mem, path)
	if err := CheckJoin(ctx, b.conn, b.tr, code); !errors.Is(err, ErrInviteUnknown) {
		t.Errorf("join: %v", err)
	}
	a.refresh()
	if have, err := mem.Get(ctx, path); err != nil || !bytes.Equal(have, good) {
		t.Errorf("marker after a refresh: %d bytes, %v", len(have), err)
	}
	if err := CheckJoin(ctx, b.conn, b.tr, code); err != nil {
		t.Errorf("join with the new marker: %v", err)
	}
}

// A rejection or signature that is too large is none. The real one still counts.
func TestRejectionTooLarge(t *testing.T) {
	for _, file := range []string{"rejection", "signature"} {
		t.Run(file, func(t *testing.T) {
			mem, a, b := joinSetup(t)
			if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
				t.Fatal(err)
			}
			path := layout.RejectionPath(b.dev.ID)
			if file == "signature" {
				path = layout.SigPath(path)
			}
			good := grow(t, mem, path)
			if _, err := b.club.Refresh(ctx); err != nil {
				t.Fatalf("with the large file: %v", err)
			}
			mem.Put(path, good)
			if _, err := b.club.Refresh(ctx); !errors.Is(err, ErrJoinRejected) {
				t.Errorf("with the right file: %v", err)
			}
		})
	}
}

// A request can name an invite id of any length. The rejection does not repeat it, or it
// would be larger than a device reads.
func TestRejectionStaysSmall(t *testing.T) {
	mem, a, b := joinSetup(t)
	mem.Put(layout.RequestPath(b.dev.ID), []byte(`{"invite_id": "`+strings.Repeat("<", 10<<10)+`"}`))
	if err := a.club.RejectRequest(ctx, b.dev.ID); err != nil {
		t.Fatal(err)
	}
	path := layout.RejectionPath(b.dev.ID)
	notice, err := mem.Get(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	sig, err := mem.Get(ctx, layout.SigPath(path))
	if err != nil || len(notice) > 1<<10 || wire.Verify(a.dev.SignPub(), notice, sig) != nil {
		t.Errorf("notice of %d bytes, %v", len(notice), err)
	}
}
