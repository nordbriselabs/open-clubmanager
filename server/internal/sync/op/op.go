// Package op defines the plaintext change operation of the sync protocol
// (docs/sync-protocol.md §10).
package op

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
)

// ErrNumber is returned for a number that is neither an int64 nor a finite
// float64 (§10): 1e700 overflows to infinity when read, and NaN or infinity
// cannot be written as JSON again.
var ErrNumber = errors.New("op: number is neither an int64 nor a finite float64")

// Op changes one row.
type Op struct {
	// T is the table name.
	T string `json:"t"`
	// PK holds the primary key columns and their values.
	PK map[string]any `json:"pk"`
	// HLC is the timestamp of the change (hlc.Timestamp.String()).
	HLC string `json:"hlc"`
	// Set holds the columns with their new values. It never contains
	// updated_at, which every device derives locally.
	Set map[string]any `json:"set"`
	// Purge lists columns to erase (§15.3). Not written yet.
	Purge []string `json:"purge,omitempty"`
}

// EncodePK returns the canonical text form of a primary key: a JSON object
// with sorted keys. It identifies a row in the local sync tables.
func EncodePK(pk map[string]any) string {
	b, err := json.Marshal(pk)
	if err != nil {
		// Primary keys are strings; this cannot happen.
		panic(fmt.Sprintf("op: encode pk %v: %v", pk, err))
	}
	return string(b)
}

// DecodePK parses the form written by EncodePK.
func DecodePK(s string) (map[string]any, error) {
	var pk map[string]any
	if err := decode(s, &pk); err != nil {
		return nil, fmt.Errorf("op: decode pk %q: %w", s, err)
	}
	if err := NormalizeMap(pk); err != nil {
		return nil, fmt.Errorf("op: decode pk %q: %w", s, err)
	}
	return pk, nil
}

// EncodeValue returns the JSON text of a column value. A value that is not
// an op value (NaN or an infinite float, which a REAL column can hold) is an
// error, never a panic.
func EncodeValue(v any) (string, error) {
	n, err := NormalizeChecked(v)
	if err != nil {
		return "", err
	}
	b, err := json.Marshal(n)
	if err != nil {
		return "", fmt.Errorf("op: encode value %v: %w", v, err)
	}
	return string(b), nil
}

// DecodeValue parses the form written by EncodeValue. Integral numbers come
// back as int64; other numbers must be finite float64 values (ErrNumber).
func DecodeValue(s string) (any, error) {
	var v any
	if err := decode(s, &v); err != nil {
		return nil, fmt.Errorf("op: decode value %q: %w", s, err)
	}
	n, err := NormalizeChecked(v)
	if err != nil {
		return nil, fmt.Errorf("op: decode value %q: %w", s, err)
	}
	return n, nil
}

// NormalizeChecked is Normalize for values read from outside (segments,
// snapshots, stored JSON): it also fails with ErrNumber for a number that is
// neither an int64 nor a finite float64, such as 1e700, which Normalize
// would turn into +Inf.
func NormalizeChecked(v any) (any, error) {
	n := Normalize(v)
	if f, ok := n.(float64); ok && (math.IsInf(f, 0) || math.IsNaN(f)) {
		return nil, fmt.Errorf("%w: %v", ErrNumber, v)
	}
	return n, nil
}

// NormalizeMap applies NormalizeChecked to every value of m in place.
func NormalizeMap(m map[string]any) error {
	for k, v := range m {
		n, err := NormalizeChecked(v)
		if err != nil {
			return fmt.Errorf("%s: %w", k, err)
		}
		m[k] = n
	}
	return nil
}

func decode(s string, out any) error {
	d := json.NewDecoder(bytes.NewReader([]byte(s)))
	d.UseNumber()
	return d.Decode(out)
}

// Normalize maps a Go or SQLite column value to the types ops carry: nil,
// string, int64, float64 or bool. Two values are equal in the protocol iff
// their normalized forms are ==. It does not check the range of numbers: a
// json.Number beyond float64 becomes ±Inf. Values read from outside go
// through NormalizeChecked.
func Normalize(v any) any {
	switch x := v.(type) {
	case int:
		return int64(x)
	case int32:
		return int64(x)
	case int64:
		return x
	case uint16:
		return int64(x)
	case uint32:
		return int64(x)
	case []byte:
		return string(x)
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		f, _ := x.Float64()
		return f
	}
	return v
}
