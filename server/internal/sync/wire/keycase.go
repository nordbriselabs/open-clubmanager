package wire

import (
	"bytes"
	"encoding"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"sync"
	"unicode"
)

// checkExactKeys fails if an object decoded into a struct has a key that is
// not exactly the JSON name of one of its fields (issue #422). encoding/json
// also matches keys case-insensitively, so {"nAme":…} would fill the field
// "name", and {"epochs":…,"Epochs":…} would pass the duplicate check and keep
// the last value. A strict reader of §3 rejects both.
//
// The JSON value is walked alongside the type of out. Map keys are data and
// are compared exactly by encoding/json already, so only struct objects are
// checked; values of interface types and of types with their own
// UnmarshalJSON or UnmarshalText (json.RawMessage) are left to their readers.
func checkExactKeys(data []byte, t reflect.Type) error {
	if t == nil {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return err
	}
	return walkExactKeys(v, t)
}

var (
	jsonUnmarshalerType = reflect.TypeFor[json.Unmarshaler]()
	textUnmarshalerType = reflect.TypeFor[encoding.TextUnmarshaler]()
)

func walkExactKeys(v any, t reflect.Type) error {
	if t.Implements(jsonUnmarshalerType) || t.Implements(textUnmarshalerType) ||
		(t.Kind() != reflect.Pointer && (reflect.PointerTo(t).Implements(jsonUnmarshalerType) ||
			reflect.PointerTo(t).Implements(textUnmarshalerType))) {
		return nil
	}
	switch t.Kind() {
	case reflect.Pointer:
		return walkExactKeys(v, t.Elem())
	case reflect.Struct:
		obj, ok := v.(map[string]any)
		if !ok {
			return nil // a type mismatch, reported by the decoder
		}
		fields := jsonFields(t)
		for k, sub := range obj {
			ft, ok := fields[k]
			if !ok {
				return fmt.Errorf("object key %q is not exactly a field name", k)
			}
			if err := walkExactKeys(sub, ft); err != nil {
				return err
			}
		}
	case reflect.Map:
		obj, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		for _, sub := range obj {
			if err := walkExactKeys(sub, t.Elem()); err != nil {
				return err
			}
		}
	case reflect.Slice, reflect.Array:
		arr, ok := v.([]any)
		if !ok {
			return nil
		}
		for _, sub := range arr {
			if err := walkExactKeys(sub, t.Elem()); err != nil {
				return err
			}
		}
	}
	return nil
}

var jsonFieldCache sync.Map // reflect.Type -> map[string]reflect.Type

// jsonField is one candidate for a JSON name of a struct, as typeFields in
// encoding/json collects them.
type jsonField struct {
	name   string
	typ    reflect.Type
	depth  int
	tagged bool
}

// jsonFields returns the JSON names of the fields of struct type t with the
// type of each field, following the rules of encoding/json (typeFields and
// dominantField in encoding/json/encode.go): the tag name if it is valid,
// else the Go field name; "-" skips a field; unexported fields are skipped;
// fields of embedded structs without a tag name are promoted. Per name only
// the shallowest fields count, and among them a field with a tag name beats
// fields without one. If several fields remain, or the same embedded struct
// is reached more than once at that depth, the name is ambiguous: encoding/json
// drops it, deeper fields with that name included, and so is it left out
// here.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	if f, ok := jsonFieldCache.Load(t); ok {
		return f.(map[string]reflect.Type)
	}
	var fields []jsonField
	var current []reflect.Type
	next := []reflect.Type{t}
	count := map[reflect.Type]int{}
	nextCount := map[reflect.Type]int{t: 1}
	visited := map[reflect.Type]bool{}
	for depth := 0; len(next) > 0; depth++ {
		current, next = next, nil
		count, nextCount = nextCount, map[reflect.Type]int{}
		for _, st := range current {
			if visited[st] {
				continue
			}
			visited[st] = true
			for i := range st.NumField() {
				f := st.Field(i)
				if f.Anonymous {
					ft := f.Type
					if ft.Kind() == reflect.Pointer {
						ft = ft.Elem()
					}
					if !f.IsExported() && ft.Kind() != reflect.Struct {
						continue
					}
				} else if !f.IsExported() {
					continue
				}
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, _, _ := strings.Cut(tag, ",")
				if !isValidTag(name) {
					name = ""
				}
				ft := f.Type
				if ft.Name() == "" && ft.Kind() == reflect.Pointer {
					ft = ft.Elem()
				}
				if name != "" || !f.Anonymous || ft.Kind() != reflect.Struct {
					jf := jsonField{name: name, typ: f.Type, depth: depth, tagged: name != ""}
					if name == "" {
						jf.name = f.Name
					}
					fields = append(fields, jf)
					if count[st] > 1 {
						// st is reached more than once at this depth, so
						// its fields annihilate each other.
						fields = append(fields, jf)
					}
					continue
				}
				nextCount[ft]++
				if nextCount[ft] == 1 {
					next = append(next, ft)
				}
			}
		}
	}
	out := map[string]reflect.Type{}
	for name, cands := range groupByName(fields) {
		if f, ok := dominantField(cands); ok {
			out[name] = f.typ
		}
	}
	jsonFieldCache.Store(t, out)
	return out
}

func groupByName(fields []jsonField) map[string][]jsonField {
	byName := map[string][]jsonField{}
	for _, f := range fields {
		byName[f.name] = append(byName[f.name], f)
	}
	return byName
}

// dominantField picks the field encoding/json uses for one name: among the
// shallowest candidates the only one with a tag name, or else the only one.
// Anything else is ambiguous and reports false.
func dominantField(cands []jsonField) (jsonField, bool) {
	minDepth := cands[0].depth
	for _, f := range cands {
		minDepth = min(minDepth, f.depth)
	}
	var tagged, plain []jsonField
	for _, f := range cands {
		switch {
		case f.depth != minDepth:
		case f.tagged:
			tagged = append(tagged, f)
		default:
			plain = append(plain, f)
		}
	}
	switch {
	case len(tagged) == 1:
		return tagged[0], true
	case len(tagged) == 0 && len(plain) == 1:
		return plain[0], true
	}
	return jsonField{}, false
}

// isValidTag mirrors the tag name check of encoding/json: a tag name it does
// not accept falls back to the Go field name.
func isValidTag(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case strings.ContainsRune("!#$%&()*+-./:;<=>?@[]^_{|}~ ", c):
		case !unicode.IsLetter(c) && !unicode.IsDigit(c):
			return false
		}
	}
	return true
}
