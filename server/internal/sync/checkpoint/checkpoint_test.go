package checkpoint_test

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/checkpoint"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/identity"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/layout"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/wire"
)

// key returns a fixed Ed25519 key and its device id for tests.
func key(label string) (ed25519.PrivateKey, string) {
	seed := sha256.Sum256([]byte("checkpoint test " + label))
	priv := ed25519.NewKeyFromSeed(seed[:])
	return priv, identity.DeviceID(priv.Public().(ed25519.PublicKey))
}

func sum(label string) [32]byte { return sha256.Sum256([]byte(label)) }

func sumPtr(label string) *[32]byte {
	s := sum(label)
	return &s
}

// sample returns a valid checkpoint: a snapshot scope with two streams and
// a streams scope with one.
func sample(t testing.TB) *checkpoint.Checkpoint {
	t.Helper()
	root, _ := key("root")
	_, admin := key("admin")
	_, joiner := key("joiner")
	_, other := key("other")
	return &checkpoint.Checkpoint{
		ClubID:      "0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21",
		RootSignPub: root.Public().(ed25519.PublicKey),
		DeviceID:    joiner,
		RequestHash: sum("request"),
		Author:      admin,
		CreatedHLC:  "0000019a1b2c-0005",
		Nonce:       sum("nonce"),
		ACL:         checkpoint.ACLRef{Version: 4, Hash: sum("acl")},
		Scopes: map[db.Scope]checkpoint.Scope{
			db.ScopeMembersCore: {
				Kind:     checkpoint.KindSnapshot,
				Snapshot: &checkpoint.SnapshotRef{Path: layout.SnapshotPath(db.ScopeMembersCore, 2, "0000019a1b2c-0003", admin), Hash: sum("snapshot")},
				Frontiers: map[string]checkpoint.Floor{
					admin: {Seq: 42, Hash: sumPtr("segment 42")},
					other: {Seq: 0},
				},
			},
			db.ScopeFinance: {
				Kind:      checkpoint.KindStreams,
				Frontiers: map[string]checkpoint.Floor{admin: {Seq: 3, Hash: sumPtr("segment 3")}},
			},
		},
	}
}

func sampleBody(t testing.TB) string {
	t.Helper()
	body, err := sample(t).MarshalBody()
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

func TestBodyRoundTrip(t *testing.T) {
	c := sample(t)
	body, err := c.MarshalBody()
	if err != nil {
		t.Fatal(err)
	}
	got, err := checkpoint.DecodeBody(body)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, c) {
		t.Fatalf("decoded %+v, want %+v", got, c)
	}
	again, err := got.MarshalBody()
	if err != nil || string(again) != string(body) {
		t.Fatalf("encoding is not stable: %s vs %s (%v)", again, body, err)
	}
	for _, want := range []string{`"type":"ocm.checkpoint"`, `"v":1`, `"request_hash":"sha256:`, `"snapshot":null`, `"hash":null`} {
		if !strings.Contains(string(body), want) {
			t.Errorf("body lacks %s: %s", want, body)
		}
	}
}

func TestBodyWithoutScopes(t *testing.T) {
	c := sample(t)
	c.Scopes = nil
	body, err := c.MarshalBody()
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), `"scopes":{}`) {
		t.Fatalf("scopes not written as an empty object: %s", body)
	}
	if _, err := checkpoint.DecodeBody(body); err != nil {
		t.Fatal(err)
	}
}

func TestMarshalBodyRefusesInvalidContent(t *testing.T) {
	_, admin := key("admin")
	cases := map[string]func(c *checkpoint.Checkpoint){
		"snapshot kind without snapshot": func(c *checkpoint.Checkpoint) {
			s := c.Scopes[db.ScopeMembersCore]
			s.Snapshot = nil
			c.Scopes[db.ScopeMembersCore] = s
		},
		"streams kind with snapshot": func(c *checkpoint.Checkpoint) {
			s := c.Scopes[db.ScopeFinance]
			s.Snapshot = &checkpoint.SnapshotRef{Path: layout.SnapshotPath(db.ScopeFinance, 1, "0000019a1b2c-0003", admin)}
			c.Scopes[db.ScopeFinance] = s
		},
		"unknown kind": func(c *checkpoint.Checkpoint) {
			s := c.Scopes[db.ScopeFinance]
			s.Kind = "full"
			c.Scopes[db.ScopeFinance] = s
		},
		"seq 0 with a hash": func(c *checkpoint.Checkpoint) {
			c.Scopes[db.ScopeFinance].Frontiers[admin] = checkpoint.Floor{Seq: 0, Hash: sumPtr("x")}
		},
		"seq without a hash": func(c *checkpoint.Checkpoint) { c.Scopes[db.ScopeFinance].Frontiers[admin] = checkpoint.Floor{Seq: 3} },
		"snapshot of another scope": func(c *checkpoint.Checkpoint) {
			c.Scopes[db.ScopeMembersCore].Snapshot.Path = layout.SnapshotPath(db.ScopeFinance, 2, "0000019a1b2c-0003", admin)
		},
		"unknown scope":     func(c *checkpoint.Checkpoint) { c.Scopes["photos"] = c.Scopes[db.ScopeFinance] },
		"invalid stream id": func(c *checkpoint.Checkpoint) { c.Scopes[db.ScopeFinance].Frontiers["dev"] = checkpoint.Floor{} },
		"invalid device id": func(c *checkpoint.Checkpoint) { c.DeviceID = "x" },
		"invalid author":    func(c *checkpoint.Checkpoint) { c.Author = "" },
		"invalid club id":   func(c *checkpoint.Checkpoint) { c.ClubID = "club" },
		"invalid hlc":       func(c *checkpoint.Checkpoint) { c.CreatedHLC = "now" },
		"ACL version 0":     func(c *checkpoint.Checkpoint) { c.ACL.Version = 0 },
		"short root key":    func(c *checkpoint.Checkpoint) { c.RootSignPub = c.RootSignPub[:31] },
	}
	for name, mutate := range cases {
		t.Run(name, func(t *testing.T) {
			c := sample(t)
			mutate(c)
			if _, err := c.MarshalBody(); err == nil {
				t.Fatal("invalid checkpoint was encoded")
			}
		})
	}
}

// replace returns body with the first old replaced by new and fails if old
// is not there, so a case never tests the unchanged body by accident.
func replace(t *testing.T, body, old, new string) string {
	t.Helper()
	if !strings.Contains(body, old) {
		t.Fatalf("%q not in body %s", old, body)
	}
	return strings.Replace(body, old, new, 1)
}

func TestDecodeBodyRejects(t *testing.T) {
	_, admin := key("admin")
	_, other := key("other")
	nonce := sum("nonce")
	nonceB64 := wire.EncodeB64(nonce[:])
	req := sum("request")
	reqB64 := wire.EncodeB64(req[:])
	cases := map[string][2]string{
		// Encoding level (§3).
		"invalid UTF-8":           {`"type":"ocm.checkpoint"`, "\"type\":\"ocm.checkpoint\xff\""},
		"duplicate top key":       {`{"type":"ocm.checkpoint"`, `{"type":"ocm.checkpoint","type":"ocm.checkpoint"`},
		"duplicate nested key":    {`"acl":{"version":4`, `"acl":{"version":4,"version":4`},
		"duplicate scope":         {`"scopes":{`, `"scopes":{"finance":{"kind":"streams","snapshot":null,"frontiers":{}},`},
		"duplicate stream":        {`"frontiers":{"` + admin, `"frontiers":{"` + admin + `":{"seq":3,"hash":null},"` + admin},
		"unknown top key":         {`{"type"`, `{"extra":1,"type"`},
		"key in other case":       {`"club_id"`, `"Club_ID"`},
		"unknown key in acl":      {`"acl":{`, `"acl":{"x":1,`},
		"unknown key in scope":    {`"kind":"streams"`, `"kind":"streams","x":1`},
		"unknown key in ref":      {`"snapshot":{"path"`, `"snapshot":{"x":1,"path"`},
		"unknown key in floor":    {`{"seq":0,"hash":null}`, `{"seq":0,"hash":null,"x":1}`},
		"type":                    {`"type":"ocm.checkpoint"`, `"type":"ocm.checkpoint-done"`},
		"type as number":          {`"type":"ocm.checkpoint"`, `"type":1`},
		"v 2":                     {`"v":1`, `"v":2`},
		"v 0":                     {`"v":1`, `"v":0`},
		"v as string":             {`"v":1`, `"v":"1"`},
		"v as fraction":           {`"v":1`, `"v":1.0`},
		"v with exponent":         {`"v":1`, `"v":1e0`},
		"v negative":              {`"v":1`, `"v":-1`},
		"v null":                  {`"v":1`, `"v":null`},
		"v too large":             {`"v":1`, `"v":18446744073709551617`},
		"club_id":                 {`"club_id":"0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21"`, `"club_id":"tsv"`},
		"club_id null":            {`"club_id":"0190f5c2-7b1e-7c3a-9d2e-4b8a1f6e3c21"`, `"club_id":null`},
		"device_id":               {`"device_id":"`, `"device_id":"A`},
		"author":                  {`"author":"`, `"author":"x`},
		"created_hlc":             {`"created_hlc":"0000019a1b2c-0005"`, `"created_hlc":"0000019A1B2C-0005"`},
		"nonce short":             {`"nonce":"` + nonceB64 + `"`, `"nonce":"` + wire.EncodeB64(nonce[:31]) + `"`},
		"nonce padded":            {`"nonce":"` + nonceB64 + `"`, `"nonce":"` + nonceB64 + `="`},
		"nonce with line break":   {`"nonce":"` + nonceB64 + `"`, `"nonce":"` + nonceB64[:20] + `\n` + nonceB64[20:] + `"`},
		"root_sign_pub":           {`"root_sign_pub":"`, `"root_sign_pub":"AA`},
		"acl version 0":           {`"acl":{"version":4`, `"acl":{"version":0`},
		"acl version string":      {`"acl":{"version":4`, `"acl":{"version":"4"`},
		"acl version leading 0":   {`"acl":{"version":4`, `"acl":{"version":04`},
		"unknown scope":           {`"scopes":{`, `"scopes":{"photos":{"kind":"streams","snapshot":null,"frontiers":{}},`},
		"kind":                    {`"kind":"streams"`, `"kind":"Streams"`},
		"kind null":               {`"kind":"streams"`, `"kind":null`},
		"streams with snapshot":   {`"kind":"streams","snapshot":null`, `"kind":"streams","snapshot":{"path":"x","hash":"y"}`},
		"snapshot of other scope": {`"path":"snapshots/members.core/`, `"path":"snapshots/finance/`},
		"snapshot conflict copy":  {`.snap"`, ` (1).snap"`},
		"snapshot path a segment": {`"path":"snapshots/members.core/2/0000019a1b2c-0003-` + admin + `.snap"`, `"path":"segments/` + admin + `/members.core/000000000001.seg"`},
		"stream id":               {`"frontiers":{"` + admin, `"frontiers":{"` + strings.ToUpper(admin)},
		"seq 0 with hash":         {`"` + other + `":{"seq":0,"hash":null}`, `"` + other + `":{"seq":0,"hash":"` + wire.FormatHash(sum("x")) + `"}`},
		"seq without hash":        {`"` + other + `":{"seq":0,"hash":null}`, `"` + other + `":{"seq":1,"hash":null}`},
		"seq negative":            {`"` + other + `":{"seq":0,`, `"` + other + `":{"seq":-0,`},
		"seq as string":           {`"` + other + `":{"seq":0,`, `"` + other + `":{"seq":"0",`},
		"seq missing":             {`"` + other + `":{"seq":0,"hash":null}`, `"` + other + `":{"hash":null}`},
		"hash missing":            {`"` + other + `":{"seq":0,"hash":null}`, `"` + other + `":{"seq":0}`},
		"floor not an object":     {`"` + other + `":{"seq":0,"hash":null}`, `"` + other + `":0`},
		// Hash forms (§3, §11.1).
		"hash prefix case":    {`"request_hash":"sha256:`, `"request_hash":"SHA256:`},
		"hash without prefix": {`"request_hash":"sha256:`, `"request_hash":"`},
		"hash as hex":         {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"sha256:` + strings.Repeat("ab", 32) + `"`},
		"hash short":          {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"` + wire.HashPrefix + wire.EncodeB64(req[:31]) + `"`},
		"hash long":           {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"` + wire.HashPrefix + wire.EncodeB64(append(req[:], 0)) + `"`},
		"hash std alphabet":   {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"sha256:` + strings.NewReplacer("-", "+", "_", "/").Replace(reqB64) + `+"`},
		"hash padded":         {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"sha256:` + reqB64 + `="`},
		"hash line break":     {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":"sha256:` + reqB64[:10] + `\r\n` + reqB64[10:] + `"`},
		"hash as number":      {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":1`},
		"hash null":           {`"request_hash":"sha256:` + reqB64 + `"`, `"request_hash":null`},
	}
	body := sampleBody(t)
	if _, err := checkpoint.DecodeBody([]byte(body)); err != nil {
		t.Fatalf("sample body rejected: %v", err)
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			bad := replace(t, body, c[0], c[1])
			_, err := checkpoint.DecodeBody([]byte(bad))
			if !errors.Is(err, checkpoint.ErrMalformed) {
				t.Fatalf("got %v, want ErrMalformed for %s", err, bad)
			}
			t.Log(err)
		})
	}
}

func TestDecodeBodyRejectsTrailingDataAndOtherValues(t *testing.T) {
	body := sampleBody(t)
	for name, bad := range map[string]string{
		"trailing object":  body + "{}",
		"trailing garbage": body + " x",
		"two bodies":       body + body,
		"empty":            "",
		"null":             "null",
		"array":            "[" + body + "]",
		"string":           `"ocm.checkpoint"`,
		"truncated":        body[:len(body)-1],
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := checkpoint.DecodeBody([]byte(bad)); !errors.Is(err, checkpoint.ErrMalformed) {
				t.Fatalf("got %v, want ErrMalformed", err)
			}
		})
	}
	// Surrounding white space is not data.
	if _, err := checkpoint.DecodeBody([]byte(" " + body + "\n")); err != nil {
		t.Fatalf("white space rejected: %v", err)
	}
}

// TestDecodeBodyRejectsMissingAndNullKeys removes each key, and sets it to
// null, at every level of the body.
func TestDecodeBodyRejectsMissingAndNullKeys(t *testing.T) {
	_, admin := key("admin")
	_, other := key("other")
	body := sampleBody(t)
	// path names an object inside the body; nil is the top level.
	paths := [][]string{
		nil,
		{"acl"},
		{"scopes", "members.core"},
		{"scopes", "members.core", "snapshot"},
		{"scopes", "finance"},
		{"scopes", "members.core", "frontiers", admin},
		{"scopes", "finance", "frontiers", admin},
	}
	nullable := map[string]bool{
		"scopes/finance/snapshot":                          true,
		"scopes/members.core/frontiers/" + other + "/hash": true,
	}
	for _, path := range paths {
		var keys map[string]json.RawMessage
		if err := json.Unmarshal(lookup(t, []byte(body), path), &keys); err != nil {
			t.Fatal(err)
		}
		for k := range keys {
			name := strings.Join(append(append([]string{}, path...), k), "/")
			t.Run("missing "+name, func(t *testing.T) {
				bad := edit(t, []byte(body), path, func(m map[string]json.RawMessage) { delete(m, k) })
				if _, err := checkpoint.DecodeBody(bad); !errors.Is(err, checkpoint.ErrMalformed) {
					t.Fatalf("got %v, want ErrMalformed", err)
				}
			})
			// No key takes a boolean or an array; null only where allowed.
			values := []string{"true", "[]"}
			if !nullable[name] {
				values = append(values, "null")
			}
			for _, v := range values {
				t.Run(v+" "+name, func(t *testing.T) {
					bad := edit(t, []byte(body), path, func(m map[string]json.RawMessage) { m[k] = json.RawMessage(v) })
					if _, err := checkpoint.DecodeBody(bad); !errors.Is(err, checkpoint.ErrMalformed) {
						t.Fatalf("got %v, want ErrMalformed for %s", err, bad)
					}
				})
			}
		}
	}
}

func lookup(t *testing.T, doc []byte, path []string) []byte {
	t.Helper()
	for _, p := range path {
		var m map[string]json.RawMessage
		if err := json.Unmarshal(doc, &m); err != nil {
			t.Fatal(err)
		}
		doc = m[p]
	}
	return doc
}

// edit applies fn to the object at path and returns the re-encoded body.
func edit(t *testing.T, doc []byte, path []string, fn func(map[string]json.RawMessage)) []byte {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(doc, &m); err != nil {
		t.Fatal(err)
	}
	if len(path) == 0 {
		fn(m)
	} else {
		m[path[0]] = edit(t, m[path[0]], path[1:], fn)
	}
	out, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestNewIDAndNonce(t *testing.T) {
	a, err := checkpoint.NewID()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := checkpoint.NewID()
	if !layout.ValidCheckpointID(a) || a == b {
		t.Fatalf("ids %q, %q", a, b)
	}
	n1, err := checkpoint.NewNonce()
	if err != nil {
		t.Fatal(err)
	}
	n2, _ := checkpoint.NewNonce()
	if n1 == n2 || n1 == [32]byte{} {
		t.Fatal("nonces are not random")
	}
}
