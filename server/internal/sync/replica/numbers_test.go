package replica

import (
	"errors"
	"math"
	"testing"

	"github.com/nordbriselabs/open-clubmanager/server/internal/db"
	"github.com/nordbriselabs/open-clubmanager/server/internal/sync/op"
)

// Validate rejects NaN and infinite floats, which no JSON reader yields but
// ops built elsewhere could carry (issue #423); large finite numbers pass.
func TestValidateNumberRange(t *testing.T) {
	conn := open(t)
	mk := func(v any) *op.Op {
		return &op.Op{T: "members", PK: map[string]any{"id": "m"}, HLC: "0000019a1b2c-0001", Set: map[string]any{"comment": v}}
	}
	for _, v := range []float64{math.Inf(1), math.Inf(-1), math.NaN()} {
		if err := Validate(ctx, conn, PurgeSchema, db.ScopeMembersCore, mk(v)); !errors.Is(err, ErrInvalidOp) {
			t.Errorf("Validate with %v: %v; want ErrInvalidOp", v, err)
		}
	}
	for _, v := range []any{1e300, -1e300, math.MaxFloat64, int64(math.MaxInt64), int64(math.MinInt64)} {
		if err := Validate(ctx, conn, PurgeSchema, db.ScopeMembersCore, mk(v)); err != nil {
			t.Errorf("Validate with %v: %v", v, err)
		}
	}
}

// DecodeSnapshot rejects a number beyond float64 in a row's key or cell and
// in a pending change (issue #423); 1e300 still reads and encodes again.
func TestDecodeSnapshotNumberRange(t *testing.T) {
	conn := open(t)
	const clock = `"clock":{"e":1,"h":"0000019a1b2c-0001","d":"` + devA + `"}`
	row := func(pk, v string) []byte {
		return []byte(`{"rows":[{"t":"members","pk":{"id":` + pk + `},"cells":{"comment":{"v":` + v + `,"e":0,"h":"","d":""}}}],"pending":[]}`)
	}
	pending := func(v string) []byte {
		return []byte(`{"rows":[],"pending":[{"t":"members","pk":{"id":"m"},"set":{"comment":` + v + `},` + clock + `}]}`)
	}
	for name, plain := range map[string][]byte{
		"cell 1e700":     row(`"m"`, `1e700`),
		"cell -1e700":    row(`"m"`, `-1e700`),
		"pk 1e700":       row(`1e700`, `"x"`),
		"pending 1e700":  pending(`1e700`),
		"pending -1e700": pending(`-1e700`),
	} {
		if s, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, plain); !errors.Is(err, ErrInvalidOp) {
			t.Errorf("%s: %+v, %v; want ErrInvalidOp", name, s, err)
		}
	}
	for name, plain := range map[string][]byte{
		"cell 1e300":    row(`"m"`, `1e300`),
		"pending 1e300": pending(`1e300`),
	} {
		s, err := DecodeSnapshot(ctx, conn, PurgeSchema, db.ScopeMembersCore, plain)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if _, err := s.Encode(); err != nil {
			t.Errorf("%s: encode: %v", name, err)
		}
	}
}
