package wire

import (
	"encoding/json"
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
