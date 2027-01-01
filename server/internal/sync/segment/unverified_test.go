package segment

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// snapshotOf returns a snapshot file whose header has the given type, with what
// is needed to check it.
func snapshotOf(t *testing.T, typ string) (raw []byte, hdr SnapshotHeader, f *Frame, key []byte, verify func(*Frame) error) {
	t.Helper()
	pub, priv, key, h := fixture(t)
	hash := "sha256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	hdr = SnapshotHeader{Type: typ, ClubID: h.ClubID, DeviceID: h.DeviceID, Scope: h.Scope,
		Streams: map[string]Frontier{device: {Seq: 3, Hash: &hash}}, Epoch: 1, ACLVersion: 1, Schema: 1, Nonce: h.Nonce, HLC: h.HLCMin}
	raw, err := Seal(hdr, hdr.Nonce, []byte(`{"rows":[]}`), key, priv)
	if err != nil {
		t.Fatal(err)
	}
	if f, err = Parse(raw); err != nil {
		t.Fatal(err)
	}
	return raw, hdr, f, key, func(f *Frame) error { return f.Verify(pub) }
}

// Each type of snapshot is read by its own function only, and by no other reader.
func TestSnapshotTypes(t *testing.T) {
	ordinary, unverified := (*Frame).SnapshotHeader, (*Frame).UnverifiedSnapshotHeader
	for _, tc := range []struct {
		typ   string
		read  func(*Frame) (*SnapshotHeader, error) // nil: none
		wrong []func(*Frame) (*SnapshotHeader, error)
	}{
		{"snapshot", ordinary, []func(*Frame) (*SnapshotHeader, error){unverified}},
		{"snapshot-unverified", unverified, []func(*Frame) (*SnapshotHeader, error){ordinary}},
		{"snapshot-of-a-later-app", nil, []func(*Frame) (*SnapshotHeader, error){ordinary, unverified}},
		{"", nil, []func(*Frame) (*SnapshotHeader, error){ordinary, unverified}},
	} {
		t.Run(tc.typ, func(t *testing.T) {
			_, hdr, f, key, verify := snapshotOf(t, tc.typ)
			if err := verify(f); err != nil {
				t.Fatal(err)
			}
			for _, read := range tc.wrong {
				if h, err := read(f); h != nil || !errors.Is(err, ErrMalformed) {
					t.Errorf("read by the wrong function: %+v, %v", h, err)
				}
			}
			if h, err := f.SegmentHeader(); h != nil || !errors.Is(err, ErrMalformed) {
				t.Errorf("read as a segment: %+v, %v", h, err)
			}
			if tc.read == nil {
				return
			}
			h, err := tc.read(f)
			if err != nil || !reflect.DeepEqual(*h, hdr) {
				t.Fatalf("header %+v, %v, want %+v", h, err, hdr)
			}
			if plain, err := f.Open(key, h.Nonce); err != nil || string(plain) != `{"rows":[]}` {
				t.Errorf("content %q, %v", plain, err)
			}
		})
	}
}

// Apart from the type, the header of an unverified snapshot is checked like any other.
func TestUnverifiedHeaderStrict(t *testing.T) {
	_, hdr, _, _, _ := snapshotOf(t, UnverifiedSnapshotType)
	good, err := json.Marshal(hdr)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := (&Frame{Header: good}).UnverifiedSnapshotHeader(); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string][2]string{
		"unknown field":    {`{"type"`, `{"extra":1,"type"`},
		"unknown scope":    {`"scope":"finance"`, `"scope":"secret"`},
		"no streams":       {`"streams":{`, `"streams":null,"x":{`},
		"streams null":     {string(mustJSON(t, hdr.Streams)), `null`},
		"frontier no hash": {`"seq":3`, `"seq":0`},
		"epoch 0":          {`"epoch":1`, `"epoch":0`},
		"bad nonce":        {hdr.Nonce, "x"},
		"bad hlc":          {hdr.HLC, "x"},
	} {
		bad := strings.Replace(string(good), change[0], change[1], 1)
		if bad == string(good) {
			t.Fatalf("%s: nothing changed", name)
		}
		if h, err := (&Frame{Header: []byte(bad)}).UnverifiedSnapshotHeader(); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: %+v, %v", name, h, err)
		}
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// Whoever changes the type in a file breaks its signature, its hash and the binding of
// the header to the content, in both directions.
func TestSnapshotTypeChanged(t *testing.T) {
	for _, tc := range [][2]string{{SnapshotType, UnverifiedSnapshotType}, {UnverifiedSnapshotType, SnapshotType}} {
		raw, hdr, f, key, verify := snapshotOf(t, tc[0])
		head := bytes.Replace(f.Header, []byte(`"type":"`+tc[0]+`"`), []byte(`"type":"`+tc[1]+`"`), 1)
		changed := binary.BigEndian.AppendUint32([]byte(Magic), uint32(len(head)))
		changed = append(append(changed, head...), raw[prefixLen+len(f.Header):]...)
		got, err := Parse(changed)
		if err != nil {
			t.Fatal(err)
		}
		read := got.SnapshotHeader
		if tc[1] == UnverifiedSnapshotType {
			read = got.UnverifiedSnapshotHeader
		}
		if h, err := read(); err != nil || h.Type != tc[1] {
			t.Fatalf("the changed header does not read: %+v, %v", h, err)
		}
		if err := verify(got); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s to %s: signature %v", tc[0], tc[1], err)
		}
		if got.Hash() == f.Hash() {
			t.Errorf("%s to %s: same hash", tc[0], tc[1])
		}
		if _, err := got.Open(key, hdr.Nonce); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s to %s: content %v", tc[0], tc[1], err)
		}
	}
}
