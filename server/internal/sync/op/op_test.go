package op

import (
	"encoding/json"
	"errors"
	"math"
	"testing"
)

// Numbers beyond float64 (issue #423) are rejected when read, never turned
// into ±Inf, which EncodeValue could not write again.
func TestNonFiniteNumbersRejected(t *testing.T) {
	for _, s := range []string{"1e700", "-1e700", "123456789e999"} {
		if v, err := DecodeValue(s); !errors.Is(err, ErrNumber) {
			t.Errorf("DecodeValue(%s) = %v, %v; want ErrNumber", s, v, err)
		}
		if pk, err := DecodePK(`{"id":` + s + `}`); !errors.Is(err, ErrNumber) {
			t.Errorf("DecodePK with %s = %v, %v; want ErrNumber", s, pk, err)
		}
		if _, err := NormalizeChecked(json.Number(s)); !errors.Is(err, ErrNumber) {
			t.Errorf("NormalizeChecked(%s): %v; want ErrNumber", s, err)
		}
	}
	for _, f := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if s, err := EncodeValue(f); !errors.Is(err, ErrNumber) {
			t.Errorf("EncodeValue(%v) = %q, %v; want ErrNumber", f, s, err)
		}
		m := map[string]any{"a": "x", "b": f}
		if err := NormalizeMap(m); !errors.Is(err, ErrNumber) {
			t.Errorf("NormalizeMap with %v: %v; want ErrNumber", f, err)
		}
	}
}

// Large numbers inside int64 and the finite float64 range still read and
// write again unchanged.
func TestLargeFiniteNumbersAccepted(t *testing.T) {
	for _, tc := range []struct {
		text string
		want any
	}{
		{"9223372036854775807", int64(math.MaxInt64)},
		{"-9223372036854775808", int64(math.MinInt64)},
		{"9223372036854775808", 9223372036854775808.0},
		{"1e300", 1e300},
		{"-1e300", -1e300},
		{"1.7976931348623157e+308", math.MaxFloat64},
		{"5e-324", math.SmallestNonzeroFloat64},
	} {
		got, err := DecodeValue(tc.text)
		if err != nil || got != tc.want {
			t.Errorf("DecodeValue(%s) = %v (%T), %v; want %v", tc.text, got, got, err, tc.want)
			continue
		}
		text, err := EncodeValue(got)
		if err != nil {
			t.Errorf("EncodeValue(%v): %v", got, err)
			continue
		}
		back, err := DecodeValue(text)
		if err != nil || back != got {
			t.Errorf("%s: round trip via %s = %v, %v", tc.text, text, back, err)
		}
		pk, err := DecodePK(`{"k":` + tc.text + `}`)
		if err != nil || pk["k"] != tc.want {
			t.Errorf("DecodePK with %s = %v, %v", tc.text, pk, err)
		}
	}
}

func TestOpJSONFormat(t *testing.T) {
	o := Op{
		T:   "members",
		PK:  map[string]any{"id": "0190f5d0"},
		HLC: "0000019a1b2c-0003",
		Set: map[string]any{"number": int64(1042), "last_name": "Mustermann", "comment": nil},
	}
	b, err := json.Marshal(o)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"t":"members","pk":{"id":"0190f5d0"},"hlc":"0000019a1b2c-0003","set":{"comment":null,"last_name":"Mustermann","number":1042}}`
	if string(b) != want {
		t.Errorf("got  %s\nwant %s", b, want)
	}
}

func TestPKAndValueRoundTrip(t *testing.T) {
	pk := map[string]any{"role_id": "r", "member_id": "m"}
	text := EncodePK(pk)
	if text != `{"member_id":"m","role_id":"r"}` {
		t.Errorf("EncodePK = %s, want sorted keys", text)
	}
	back, err := DecodePK(text)
	if err != nil || back["member_id"] != "m" || back["role_id"] != "r" {
		t.Errorf("DecodePK = %v, %v", back, err)
	}

	for _, v := range []any{int64(7), 7, "x@example.org", nil, 1.5, true} {
		text, err := EncodeValue(v)
		if err != nil {
			t.Fatalf("EncodeValue(%v): %v", v, err)
		}
		got, err := DecodeValue(text)
		if err != nil || got != Normalize(v) {
			t.Errorf("round trip %v (%T) = %v (%T), %v", v, v, got, got, err)
		}
	}
	if Normalize([]byte("a")) != "a" || Normalize(int32(3)) != int64(3) {
		t.Error("Normalize")
	}
}
