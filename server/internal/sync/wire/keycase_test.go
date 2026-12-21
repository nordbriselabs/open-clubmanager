package wire

import (
	"bytes"
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
)

// Types of the key spelling tests (issue #422). They cover the shapes the
// readers of signed files use: nested structs, pointers, structs in maps and
// slices, maps keyed by scope names, raw values and an embedded struct.
type caseInner struct {
	X bool `json:"x"`
}

type caseBase struct {
	Type    string `json:"type"`
	Version int    `json:"version"`
}

type caseFile struct {
	caseBase
	Name    string                     `json:"name"`
	Kind    string                     `json:"kind"`
	Epochs  map[string]uint64          `json:"epochs"`
	Inner   *caseInner                 `json:"inner"`
	ByScope map[string]caseInner       `json:"by_scope"`
	List    []caseInner                `json:"list"`
	Ptrs    []*caseInner               `json:"ptrs"`
	Fixed   [1]caseInner               `json:"fixed"`
	Raw     json.RawMessage            `json:"raw"`
	Any     any                        `json:"any"`
	Nested  map[string]map[string]bool `json:"nested"`
	NoTag   int
	Ignored int `json:"-"`
	Dash    int `json:"-,"`
	Opts    int `json:",omitempty"`
	hidden  int // unexported fields are not JSON fields
}

func TestDecodeStrictRejectsInexactKeys(t *testing.T) {
	for _, in := range []string{
		// The fuzz finding of #420.
		`{"nAme":"","inner":{}}`,
		`{"Name":"a"}`,
		`{"NAME":"a"}`,
		`{"EPOCHS":{}}`,
		`{"epochs":{"members.core":1},"Epochs":{"finance":2}}`,
		`{"inner":{"X":true}}`,
		`{"by_scope":{"members.core":{"X":true}}}`,
		`{"list":[{"x":true},{"X":false}]}`,
		`{"ptrs":[{"X":true}]}`,
		`{"fixed":[{"X":true}]}`,
		// Fields of an embedded struct are promoted with their exact names.
		`{"Type":"a"}`,
		`{"caseBase":{"type":"a"}}`,
		// A field without a tag is named exactly like the Go field.
		`{"notag":1}`,
		`{"opts":1}`,
		`{"hidden":1}`,
		// A key that differs only in a non-ASCII fold (k and the Kelvin sign).
		"{\"\u212aind\":\"a\"}",
	} {
		var v caseFile
		if err := DecodeStrict([]byte(in), &v); err == nil {
			t.Errorf("DecodeStrict(%q) accepted", in)
		}
	}
}

func TestDecodeStrictAcceptsExactKeys(t *testing.T) {
	for _, in := range []string{
		`{}`,
		`null`,
		`{"type":"ocm.x","version":1,"name":"a","inner":null}`,
		`{"inner":{"x":true}}`,
		// Map keys are data: spellings that differ in case are different keys.
		`{"epochs":{"a":1,"A":2,"members.core":3,"Members.Core":4}}`,
		`{"by_scope":{"a":{"x":true},"A":{"x":false}}}`,
		`{"nested":{"a":{"b":true,"B":false},"A":{}}}`,
		`{"list":[{"x":true},{}],"ptrs":[null,{"x":false}],"fixed":[{"x":true}]}`,
		// Raw and interface values are not struct fields; their keys stay as written.
		`{"raw":{"X":1,"x":2},"any":{"Y":[{"Z":1}]}}`,
		`{"NoTag":1,"-":2,"Opts":3}`,
	} {
		var v caseFile
		if err := DecodeStrict([]byte(in), &v); err != nil {
			t.Errorf("DecodeStrict(%q): %v", in, err)
		}
	}
}

func TestDecodeStrictStillRejectsExactDuplicateMapKeys(t *testing.T) {
	var v caseFile
	if err := DecodeStrict([]byte(`{"epochs":{"a":1,"a":2}}`), &v); err == nil {
		t.Fatal("accepted a duplicate map key")
	}
}

// Everything the app writes goes through json.Marshal, which always uses the
// exact field names, so it must keep decoding.
func TestDecodeStrictReadsMarshalOutput(t *testing.T) {
	in := caseFile{
		caseBase: caseBase{Type: "ocm.x", Version: 1},
		Name:     "a",
		Epochs:   map[string]uint64{"members.core": 1, "finance": 2},
		Inner:    &caseInner{X: true},
		ByScope:  map[string]caseInner{"members.core": {X: true}},
		List:     []caseInner{{X: true}, {}},
		Ptrs:     []*caseInner{nil, {X: true}},
		Fixed:    [1]caseInner{{X: true}},
		Raw:      json.RawMessage(`{"K":1}`),
		Any:      map[string]any{"Q": []any{1.5}},
		Nested:   map[string]map[string]bool{"a": {"B": true}},
		NoTag:    3,
		Dash:     4,
		Opts:     5,
		hidden:   6,
	}
	data, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	var out caseFile
	if err := DecodeStrict(data, &out); err != nil {
		t.Fatalf("DecodeStrict(%s): %v", data, err)
	}
	if out.Name != "a" || out.Epochs["finance"] != 2 || !out.Fixed[0].X || out.Dash != 4 || out.Type != "ocm.x" {
		t.Fatalf("decoded %+v", out)
	}
}

// Types of the dominant field tests (issue #426). encoding/json picks one
// field per JSON name: the shallowest one, a field with a tag over fields
// without; several equally dominant fields make the name ambiguous and it is
// dropped, deeper fields with that name included. A field without a tag is
// named like its exported Go field, so these names start with a capital.
type domTagged struct {
	Sub caseInner `json:"Sub"`
}

type domTagged2 struct {
	Sub int `json:"Sub"`
}

type domPlain struct {
	Sub bool
}

type domPlain2 struct {
	Sub string
}

type domDeep struct {
	domTagged
}

// The tagged field wins whatever the order of the embedded structs.
type domTagFirst struct {
	domTagged
	domPlain
}

type domTagLast struct {
	domPlain
	domTagged
}

// Two fields without a tag, or two with a tag, at the same depth.
type domAmbiguousPlain struct {
	domPlain
	domPlain2
}

// The pointer keeps go vet from flagging the repeated tag; encoding/json
// follows it like a plain embedded struct.
type domAmbiguousTagged struct {
	domTagged
	*domTagged2
}

// An ambiguous name also hides a deeper field with that name.
type domAmbiguousHidesDeeper struct {
	domPlain
	domPlain2
	domDeep
}

// The same struct reached twice at one depth makes its fields ambiguous.
type domTwiceA struct{ caseBase }
type domTwiceB struct{ caseBase }
type domSameTypeTwice struct {
	domTwiceA
	domTwiceB
	Name string `json:"name"`
}

func TestDecodeStrictUsesDominantField(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  func() any
	}{
		{"tagged first", func() any { return new(domTagFirst) }},
		{"tagged last", func() any { return new(domTagLast) }},
	} {
		if err := DecodeStrict([]byte(`{"Sub":{"X":true}}`), tc.out()); err == nil {
			t.Errorf("%s: accepted a misspelt key in the dominant sub-object", tc.name)
		}
		if err := DecodeStrict([]byte(`{"Sub":{"x":true}}`), tc.out()); err != nil {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
}

// jsonFields lists exactly the names encoding/json writes, and DecodeStrict
// agrees with encoding/json on which exact names are fields.
func TestJSONFieldsMatchEncodingJSON(t *testing.T) {
	for _, v := range []any{
		caseFile{Opts: 1}, // omitempty would drop a zero Opts from the output
		domTagFirst{},
		domTagLast{},
		domAmbiguousPlain{},
		domAmbiguousTagged{domTagged2: &domTagged2{}},
		domAmbiguousHidesDeeper{},
		domSameTypeTwice{},
	} {
		typ := reflect.TypeOf(v)
		data, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		var obj map[string]json.RawMessage
		if err := json.Unmarshal(data, &obj); err != nil {
			t.Fatal(err)
		}
		want := slices.Sorted(maps.Keys(obj))
		got := slices.Sorted(maps.Keys(jsonFields(typ)))
		if !slices.Equal(got, want) {
			t.Errorf("%v: jsonFields = %q, encoding/json = %q", typ, got, want)
		}
		for _, key := range []string{"Sub", "type", "version", "name"} {
			in := []byte(`{"` + key + `":null}`)
			d := json.NewDecoder(bytes.NewReader(in))
			d.DisallowUnknownFields()
			wantErr := d.Decode(reflect.New(typ).Interface()) != nil
			gotErr := DecodeStrict(in, reflect.New(typ).Interface()) != nil
			if gotErr != wantErr {
				t.Errorf("%v %s: DecodeStrict error %v, encoding/json error %v", typ, in, gotErr, wantErr)
			}
		}
	}
}
