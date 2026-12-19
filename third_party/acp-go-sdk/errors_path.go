package acp

import (
	"bytes"
	"encoding/json"
	"reflect"
	"strings"
)

// qualifyNested names, in e, the struct that v points to and the path from it,
// when e comes from the UnmarshalJSON of a struct nested in it. encoding/json
// adds that context only to errors it reports itself, not to an error that an
// Unmarshaler returns, so a missing or repeated member of a nested struct
// would name only the innermost struct.
//
// It runs only after a decode failed. It decodes each member of b, the JSON
// object that v failed to decode, that a field of v's type with a struct in it
// takes, in the order of b, into a new value of that field's type, and takes
// the first member whose decode fails with the same error. A nested
// UnmarshalJSON qualifies its own errors the same way, so the path holds every
// level. When no member reproduces e, e is left as it is.
func qualifyNested(e *json.UnmarshalTypeError, v any, b []byte) {
	t := reflect.TypeOf(v)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || e.Struct == "" || e.Struct == t.Name() {
		return
	}
	fields := map[string]reflect.Type{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		prop, _, _ := strings.Cut(f.Tag.Get("json"), ",")
		if !f.IsExported() || prop == "" || prop == "-" || !holdsStruct(f.Type) {
			continue
		}
		fields[prop] = f.Type
	}
	if len(fields) == 0 {
		return
	}
	for _, m := range orderedMembers(b) {
		ft, ok := fields[m.key]
		if !ok {
			for prop, typ := range fields {
				if strings.EqualFold(prop, m.key) {
					ft, ok = typ, true
					break
				}
			}
		}
		if !ok {
			continue
		}
		var inner *json.UnmarshalTypeError
		if err := json.Unmarshal(m.value, reflect.New(ft).Interface()); !asTypeError(err, &inner) {
			continue
		}
		if inner.Value != e.Value || inner.Type != e.Type || !strings.HasSuffix("."+inner.Field, "."+e.Field) {
			continue
		}
		e.Struct = t.Name()
		if inner.Field == "" {
			e.Field = m.key
		} else {
			e.Field = m.key + "." + inner.Field
		}
		return
	}
}

// holdsStruct reports whether a value of t can hold a struct, through
// pointers, slices, arrays and maps.
func holdsStruct(t reflect.Type) bool {
	for t.Kind() == reflect.Pointer || t.Kind() == reflect.Slice || t.Kind() == reflect.Array || t.Kind() == reflect.Map {
		t = t.Elem()
	}
	return t.Kind() == reflect.Struct
}

func asTypeError(err error, out **json.UnmarshalTypeError) bool {
	typeErr, ok := err.(*json.UnmarshalTypeError)
	if ok {
		*out = typeErr
	}
	return ok
}

type orderedMember struct {
	key   string
	value json.RawMessage
}

// orderedMembers returns the members of the JSON object b in their order, or
// nothing when b is not a well-formed object.
func orderedMembers(b []byte) []orderedMember {
	dec := json.NewDecoder(bytes.NewReader(b))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return nil
	}
	var out []orderedMember
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			return out
		}
		key, ok := tok.(string)
		if !ok {
			return out
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return out
		}
		out = append(out, orderedMember{key: key, value: value})
	}
	return out
}
