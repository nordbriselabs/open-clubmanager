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

// jsonFields returns the JSON names of the fields of struct type t with the
// type of each field, following the naming rules of encoding/json: the tag
// name if it is valid, else the Go field name; "-" skips a field; unexported
// fields are skipped; fields of embedded structs without a tag name are
// promoted unless a shallower field has the same name. Names that
// encoding/json drops as ambiguous may be listed; the decoder still rejects
// them as unknown fields.
func jsonFields(t reflect.Type) map[string]reflect.Type {
	if f, ok := jsonFieldCache.Load(t); ok {
		return f.(map[string]reflect.Type)
	}
	out := map[string]reflect.Type{}
	level := []reflect.Type{t}
	seen := map[reflect.Type]bool{}
	for len(level) > 0 {
		var next []reflect.Type
		found := map[string]reflect.Type{}
		for _, st := range level {
			if seen[st] {
				continue
			}
			seen[st] = true
			for i := range st.NumField() {
				f := st.Field(i)
				tag := f.Tag.Get("json")
				if tag == "-" {
					continue
				}
				name, _, _ := strings.Cut(tag, ",")
				if !isValidTag(name) {
					name = ""
				}
				ft := f.Type
				if f.Anonymous {
					if ft.Kind() == reflect.Pointer {
						ft = ft.Elem()
					}
					if !f.IsExported() && ft.Kind() != reflect.Struct {
						continue
					}
					if name == "" && ft.Kind() == reflect.Struct {
						next = append(next, ft)
						continue
					}
				} else if !f.IsExported() {
					continue
				}
				if name == "" {
					name = f.Name
				}
				found[name] = f.Type
			}
		}
		for name, ft := range found {
			if _, ok := out[name]; !ok {
				out[name] = ft
			}
		}
		level = next
	}
	jsonFieldCache.Store(t, out)
	return out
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
