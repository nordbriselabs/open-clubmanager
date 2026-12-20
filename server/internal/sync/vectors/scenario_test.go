package vectors_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/acl"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/keys"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/replica"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/segment"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/vectors"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// This file holds the frozen inputs of the vectors in testdata/folder. Every
// value is a literal on purpose: a later change of a default (roles, schema
// version, ...) must not change what the vectors expect.

var ctx = context.Background()

var (
	root      = vectors.KeyPair(vectors.Root)
	admin     = vectors.Device(vectors.Admin)
	treasurer = vectors.Device(vectors.Treasurer)
)

// createdAt is the creation time of club.json.
var createdAt = time.Date(2026, 10, 11, 8, 0, 0, 0, time.UTC)

// HLC values of the scenario.
const (
	hlcACL1     = "019a00000000-0000"
	hlcACL2     = "019a00020000-0000"
	hlcACL3     = "019a00050000-0000"
	hlcSnapshot = "019a00060000-0000"
)

// schema is the sync schema version written into segment and snapshot
// headers when the vectors were made (segment.SchemaVersion at the time).
const schema = 9

// folder returns the path of a vector file in the sync folder.
func folder(path string) string { return "folder/" + path }

// roles is a copy of the default roles of §4.2 as they were when the
// vectors were made.
func roles() map[string]acl.Role {
	return map[string]acl.Role{
		"board": {
			db.ScopeMembersCore: acl.ReadWrite, db.ScopeMembersContact: acl.ReadWrite, db.ScopeMembersBank: acl.ReadWrite,
			db.ScopeFinance: acl.ReadWrite, db.ScopeInventory: acl.ReadWrite, db.ScopeAdmin: acl.ReadWrite,
		},
		"treasurer": {
			db.ScopeMembersCore: acl.Read, db.ScopeMembersContact: acl.Read, db.ScopeMembersBank: acl.ReadWrite,
			db.ScopeFinance: acl.ReadWrite, db.ScopeInventory: acl.Read,
		},
		"secretary": {
			db.ScopeMembersCore: acl.ReadWrite, db.ScopeMembersContact: acl.ReadWrite, db.ScopeInventory: acl.Read,
		},
		"coach": {
			db.ScopeMembersCore: acl.Read, db.ScopeInventory: acl.Read,
		},
		"equipment_manager": {
			db.ScopeMembersCore: acl.Read, db.ScopeInventory: acl.ReadWrite,
		},
	}
}

// allScopes lists the scopes of protocol version 1.
var allScopes = []db.Scope{
	db.ScopeMembersCore, db.ScopeMembersContact, db.ScopeMembersBank, db.ScopeFinance, db.ScopeInventory, db.ScopeAdmin,
}

// perScope returns a map with value v for every scope.
func perScope(v uint64) map[db.Scope]uint64 {
	m := map[db.Scope]uint64{}
	for _, s := range allScopes {
		m[s] = v
	}
	return m
}

// keyChecks returns the key_checks for the given epochs, from the fixed
// scope keys.
func keyChecks(epochs map[db.Scope]uint64) map[db.Scope][]string {
	m := map[db.Scope][]string{}
	for s, n := range epochs {
		for e := uint64(1); e <= n; e++ {
			m[s] = append(m[s], keys.Check(s, e, vectors.ScopeKey(s, e)))
		}
	}
	return m
}

func adminEntry() acl.Device {
	return acl.Device{
		DeviceID: admin.ID, SignPub: admin.SignPubB64(), AgeRecipient: admin.AgeRecipient(),
		Person: "Testperson A", DeviceName: "Laptop", Role: "board", Status: acl.StatusActive, AddedIn: 1,
	}
}

func treasurerEntry() acl.Device {
	return acl.Device{
		DeviceID: treasurer.ID, SignPub: treasurer.SignPubB64(), AgeRecipient: treasurer.AgeRecipient(),
		Person: "Testperson B", Role: "treasurer", Status: acl.StatusActive, AddedIn: 2,
	}
}

func ptr(s string) *string { return &s }

// aclVersions returns ACL versions 1 to 3: version 1 by root lists the
// admin device, version 2 by the admin adds the
// treasurer, version 3 by the admin revokes the treasurer with a cutoff and
// raises the epochs of the scopes it could read.
func aclVersions(t testing.TB) []*acl.ACL {
	t.Helper()
	v1 := &acl.ACL{
		Type: "ocm.acl", ClubID: vectors.ClubID, Version: 1, Author: acl.AuthorRoot, CreatedHLC: hlcACL1,
		Roles: roles(), Devices: []acl.Device{adminEntry()},
		Epochs: perScope(1), ClockEpochs: perScope(1), KeyChecks: keyChecks(perScope(1)), MinSchema: 1,
	}
	v2 := &acl.ACL{
		Type: "ocm.acl", ClubID: vectors.ClubID, Version: 2, Prev: ptr(wire.Hash(encodeACL(t, v1))), Author: admin.ID, CreatedHLC: hlcACL2,
		Roles: roles(), Devices: []acl.Device{adminEntry(), treasurerEntry()},
		Epochs: perScope(1), ClockEpochs: perScope(1), KeyChecks: keyChecks(perScope(1)), MinSchema: 1,
	}
	revoked := treasurerEntry()
	revoked.Status = acl.StatusRevoked
	revoked.RevokedIn = 3
	revoked.Cutoff = map[db.Scope]acl.Cutoff{
		db.ScopeMembersBank: {Seq: 0, Hash: nil},
		db.ScopeFinance:     {Seq: 1, Hash: ptr(wire.Hash(sealSegment(t, segmentVectors(t)[2])))},
	}
	epochs3 := perScope(2)
	epochs3[db.ScopeAdmin] = 1
	v3 := &acl.ACL{
		Type: "ocm.acl", ClubID: vectors.ClubID, Version: 3, Prev: ptr(wire.Hash(encodeACL(t, v2))), Author: admin.ID, CreatedHLC: hlcACL3,
		Roles: roles(), Devices: []acl.Device{adminEntry(), revoked},
		Epochs: epochs3, ClockEpochs: perScope(1), KeyChecks: keyChecks(epochs3), MinSchema: 1,
	}
	return []*acl.ACL{v1, v2, v3}
}

func encodeACL(t testing.TB, a *acl.ACL) []byte {
	t.Helper()
	raw, err := a.Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// segVector is one change segment of the scenario.
type segVector struct {
	device *identity.Device
	scope  db.Scope
	seq    uint64
	epoch  uint64
	aclVer uint64
	nonce  string
	ops    []op.Op
}

func (v segVector) path() string { return layout.SegmentPath(v.device.ID, v.scope, v.seq) }

// member returns the ops of a new member row.
func member(id string, number int64, first, last, hlc string) op.Op {
	return op.Op{T: "members", PK: map[string]any{"id": id}, HLC: hlc, Set: map[string]any{
		"id": id, "number": number, "first_name": first, "last_name": last, "created_at": "2026-10-12T10:00:00.000Z",
	}}
}

const (
	memberErika = "0199d2a4-0000-7000-8000-000000000001"
	memberMax   = "0199d2a4-0000-7000-8000-000000000002"
	feeModel    = "0199d2a4-0000-7000-8000-0000000000f1"
)

// segmentVectors returns the change segments: two of the admin in
// members.core (the second chained to the first) and one of the treasurer
// in finance.
func segmentVectors(t testing.TB) []segVector {
	t.Helper()
	return []segVector{
		{device: admin, scope: db.ScopeMembersCore, seq: 1, epoch: 1, aclVer: 1, nonce: "segment admin members.core 1", ops: []op.Op{
			member(memberErika, 1, "Erika", "Musterfrau", "019a00010000-0000"),
			member(memberMax, 2, "Max", "Mustermann", "019a00010000-0001"),
		}},
		{device: admin, scope: db.ScopeMembersCore, seq: 2, epoch: 1, aclVer: 2, nonce: "segment admin members.core 2", ops: []op.Op{
			{T: "members", PK: map[string]any{"id": memberMax}, HLC: "019a00030000-0000", Set: map[string]any{"comment": "Übungsleiter, Ä Ö Ü ß €"}},
			{T: "members", PK: map[string]any{"id": memberErika}, HLC: "019a00030000-0001", Set: map[string]any{"deleted_at": "2026-10-13T09:00:00.000Z"}},
		}},
		{device: treasurer, scope: db.ScopeFinance, seq: 1, epoch: 1, aclVer: 2, nonce: "segment treasurer finance 1", ops: []op.Op{
			{T: "fee_models", PK: map[string]any{"id": feeModel}, HLC: "019a00040000-0000", Set: map[string]any{
				"id": feeModel, "name": "Erwachsene", "amount_cents": int64(12000), "interval": "yearly",
				"min_age": int64(18), "max_age": nil, "pro_rata": int64(1), "created_at": "2026-10-12T11:00:00.000Z",
			}},
		}},
	}
}

// header returns the segment header of v; prev is the complete-file hash of
// the previous segment of the stream, or nil for seq 1.
func (v segVector) header(prev *string) segment.Header {
	return segment.Header{
		ClubID: vectors.ClubID, DeviceID: v.device.ID, Scope: v.scope, Seq: v.seq, Prev: prev,
		Epoch: v.epoch, ACLVersion: v.aclVer, Schema: schema, Nonce: vectors.Nonce(v.nonce),
		HLCMin: v.ops[0].HLC, HLCMax: v.ops[len(v.ops)-1].HLC,
	}
}

// prevOf returns the prev hash of v, computed from the written segments.
func prevOf(t testing.TB, v segVector) *string {
	t.Helper()
	if v.seq == 1 {
		return nil
	}
	for _, o := range segmentVectors(t) {
		if o.device.ID == v.device.ID && o.scope == v.scope && o.seq == v.seq-1 {
			return ptr(wire.Hash(sealSegment(t, o)))
		}
	}
	t.Fatalf("no segment before %s", v.path())
	return nil
}

// sealSegment writes v with the production writer.
func sealSegment(t testing.TB, v segVector) []byte {
	t.Helper()
	plain, err := segment.EncodeOps(v.ops)
	if err != nil {
		t.Fatal(err)
	}
	hdr := v.header(prevOf(t, v))
	data, err := segment.Seal(hdr, hdr.Nonce, plain, vectors.ScopeKey(v.scope, v.epoch), v.device.Sign)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// snapshotVector returns the snapshot of members.core in epoch 2 after the
// two admin segments: both member rows with field clocks, and one pending
// change, so every field of the plaintext occurs.
func snapshotVector(t testing.TB) (segment.SnapshotHeader, *replica.Snapshot) {
	t.Helper()
	clk := func(h string) replica.Clock { return replica.Clock{Epoch: 1, HLC: h, Device: admin.ID} }
	row := func(id string, cells map[string]replica.Cell) replica.Row {
		return replica.Row{T: "members", PK: map[string]any{"id": id}, Cells: cells}
	}
	c1, c2, c3, c4 := clk("019a00010000-0000"), clk("019a00010000-0001"), clk("019a00030000-0000"), clk("019a00030000-0001")
	snap := &replica.Snapshot{
		Rows: []replica.Row{
			row(memberErika, map[string]replica.Cell{
				"id": {V: memberErika, Clock: c1}, "number": {V: int64(1), Clock: c1}, "first_name": {V: "Erika", Clock: c1},
				"last_name": {V: "Musterfrau", Clock: c1}, "created_at": {V: "2026-10-12T10:00:00.000Z", Clock: c1},
				"deleted_at": {V: "2026-10-13T09:00:00.000Z", Clock: c4}, "comment": {V: nil, Clock: replica.Clock{}},
			}),
			row(memberMax, map[string]replica.Cell{
				"id": {V: memberMax, Clock: c2}, "number": {V: int64(2), Clock: c2}, "first_name": {V: "Max", Clock: c2},
				"last_name": {V: "Mustermann", Clock: c2}, "created_at": {V: "2026-10-12T10:00:00.000Z", Clock: c2},
				"deleted_at": {V: nil, Clock: c2}, "comment": {V: "Übungsleiter, Ä Ö Ü ß €", Clock: c3},
			}),
		},
		Pending: []replica.Change{{
			T: "member_groups", PK: map[string]any{"member_id": memberMax, "group_id": "0199d2a4-0000-7000-8000-0000000000a1"},
			Set:   map[string]any{"member_id": memberMax, "group_id": "0199d2a4-0000-7000-8000-0000000000a1"},
			Clock: clk("019a00030000-0002"), Clocks: map[string]replica.Clock{"group_id": clk("019a00030000-0003")},
		}},
	}
	segs := segmentVectors(t)
	hdr := segment.SnapshotHeader{
		Type: segment.SnapshotType, ClubID: vectors.ClubID, DeviceID: admin.ID, Scope: db.ScopeMembersCore,
		Streams: map[string]segment.Frontier{
			admin.ID:     {Seq: 2, Hash: ptr(wire.Hash(sealSegment(t, segs[1])))},
			treasurer.ID: {Seq: 0, Hash: nil},
		},
		Epoch: 2, ACLVersion: 3, Schema: schema, Nonce: vectors.Nonce("snapshot members.core 2"), HLC: hlcSnapshot,
	}
	return hdr, snap
}

func snapshotPath(hdr segment.SnapshotHeader) string {
	return layout.SnapshotPath(hdr.Scope, hdr.Epoch, hdr.HLC, hdr.DeviceID)
}

// keyFile is one wrapped scope key of the scenario.
type keyFile struct {
	scope     db.Scope
	epoch     uint64
	recipient string // device name of package vectors, or vectors.Root
}

func (k keyFile) path() string {
	id := layout.RootRecipient
	if k.recipient != vectors.Root {
		id = vectors.Device(k.recipient).ID
	}
	return layout.KeyPath(k.scope, k.epoch, id)
}

// keyFiles lists a representative set of key files: for the root key and
// for devices, before and after the epoch change of ACL version 3.
var keyFiles = []keyFile{
	{db.ScopeMembersCore, 1, vectors.Root},
	{db.ScopeMembersCore, 1, vectors.Admin},
	{db.ScopeFinance, 1, vectors.Treasurer},
	{db.ScopeMembersCore, 2, vectors.Root},
	{db.ScopeMembersCore, 2, vectors.Admin},
}

// openDB returns a migrated throwaway database for the checks that need the
// local schema.
func openDB(t *testing.T) *sql.DB {
	t.Helper()
	conn, err := db.Open(ctx, filepath.Join(t.TempDir(), "vectors.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}
