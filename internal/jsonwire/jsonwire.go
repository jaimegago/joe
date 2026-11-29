// Package jsonwire is the encoder for every JSON body joe's HTTP server emits
// under /api/: internal/api's writeJSON, internal/auth's writeJSON and
// writeError, and the task-stream SSE payloads all marshal through it.
//
// It exists to hold one contract: every array-typed field is present and is a
// JSON array, and an empty list is [] — never null. encoding/json marshals a
// nil slice as null, and a handler that builds a list with `var out []T` and
// appends nothing hands every client a field that is sometimes a list and
// sometimes not. Rather than ask each route's author to remember, the encoder
// replaces every nil slice it can reach with an empty one before marshaling,
// so a route added later inherits the contract by calling writeJSON.
//
// The guard test in this package (guard_test.go) fails the gate if a handler
// file writes a response body without going through here.
package jsonwire

import (
	"encoding"
	"encoding/json"
	"io"
	"reflect"
	"unsafe"
)

// Marshal is json.Marshal with nil slices rendered as [].
func Marshal(v any) ([]byte, error) {
	return json.Marshal(Normalize(v))
}

// Encode is json.NewEncoder(w).Encode with nil slices rendered as [].
func Encode(w io.Writer, v any) error {
	return json.NewEncoder(w).Encode(Normalize(v))
}

// Normalize returns v with every nil slice reachable through a JSON-visible
// position replaced by an empty slice of the same type. The caller's value is
// never mutated: a container is copied only on the path to a replacement, and
// v is returned as is when there is nothing to replace.
//
// What it does not descend into, because encoding/json does not either:
// unexported non-embedded struct fields, fields tagged `json:"-"`, and any
// value whose type implements json.Marshaler or encoding.TextMarshaler (such a
// type owns its own encoding, json.RawMessage included). A []byte is a base64
// string on the wire, not an array, and is left alone.
func Normalize(v any) any {
	if v == nil {
		return nil
	}
	out, changed := normalize(reflect.ValueOf(v), 0)
	if !changed {
		return v
	}
	return out.Interface()
}

// maxDepth bounds the walk so a cyclic value cannot recurse forever;
// encoding/json reports the cycle itself once the walk gives up.
const maxDepth = 1000

var (
	marshalerType     = reflect.TypeFor[json.Marshaler]()
	textMarshalerType = reflect.TypeFor[encoding.TextMarshaler]()
)

func ownsEncoding(t reflect.Type) bool {
	if t.Implements(marshalerType) || t.Implements(textMarshalerType) {
		return true
	}
	if t.Kind() != reflect.Pointer {
		pt := reflect.PointerTo(t)
		return pt.Implements(marshalerType) || pt.Implements(textMarshalerType)
	}
	return false
}

func isByteSlice(t reflect.Type) bool {
	return t.Kind() == reflect.Slice && t.Elem().Kind() == reflect.Uint8 && !ownsEncoding(t.Elem())
}

func normalize(v reflect.Value, depth int) (reflect.Value, bool) {
	if depth > maxDepth {
		return v, false
	}
	t := v.Type()
	if ownsEncoding(t) {
		return v, false
	}
	switch v.Kind() {
	case reflect.Slice:
		if isByteSlice(t) {
			return v, false
		}
		if v.IsNil() {
			return reflect.MakeSlice(t, 0, 0), true
		}
		return normalizeElems(v, depth, func() reflect.Value {
			out := reflect.MakeSlice(t, v.Len(), v.Len())
			reflect.Copy(out, v)
			return out
		})
	case reflect.Array:
		return normalizeElems(v, depth, func() reflect.Value {
			out := reflect.New(t).Elem()
			out.Set(v)
			return out
		})
	case reflect.Pointer:
		if v.IsNil() {
			return v, false
		}
		e, changed := normalize(v.Elem(), depth+1)
		if !changed {
			return v, false
		}
		p := reflect.New(t.Elem())
		p.Elem().Set(e)
		return p, true
	case reflect.Interface:
		if v.IsNil() {
			return v, false
		}
		e, changed := normalize(v.Elem(), depth+1)
		if !changed {
			return v, false
		}
		out := reflect.New(t).Elem()
		out.Set(e)
		return out, true
	case reflect.Map:
		return normalizeMap(v, depth)
	case reflect.Struct:
		return normalizeStruct(v, depth)
	}
	return v, false
}

// normalizeElems walks a slice's or array's elements, copying the container
// (via clone) only when an element changes.
func normalizeElems(v reflect.Value, depth int, clone func() reflect.Value) (reflect.Value, bool) {
	var out reflect.Value
	for i := 0; i < v.Len(); i++ {
		e, changed := normalize(v.Index(i), depth+1)
		if !changed {
			continue
		}
		if !out.IsValid() {
			out = clone()
		}
		out.Index(i).Set(e)
	}
	if !out.IsValid() {
		return v, false
	}
	return out, true
}

func normalizeMap(v reflect.Value, depth int) (reflect.Value, bool) {
	if v.IsNil() {
		return v, false
	}
	var out reflect.Value
	iter := v.MapRange()
	for iter.Next() {
		e, changed := normalize(iter.Value(), depth+1)
		if !changed {
			continue
		}
		if !out.IsValid() {
			out = reflect.MakeMapWithSize(v.Type(), v.Len())
			copyIter := v.MapRange()
			for copyIter.Next() {
				out.SetMapIndex(copyIter.Key(), copyIter.Value())
			}
		}
		out.SetMapIndex(iter.Key(), e)
	}
	if !out.IsValid() {
		return v, false
	}
	return out, true
}

func normalizeStruct(v reflect.Value, depth int) (reflect.Value, bool) {
	t := v.Type()
	// Work from an addressable copy so an embedded unexported field — whose
	// exported fields encoding/json promotes — can be read and written.
	src := v
	if !src.CanAddr() {
		src = reflect.New(t).Elem()
		src.Set(v)
	}
	var out reflect.Value
	for i := 0; i < t.NumField(); i++ {
		sf := t.Field(i)
		if !sf.IsExported() && !sf.Anonymous {
			continue
		}
		if sf.Tag.Get("json") == "-" {
			continue
		}
		f, changed := normalize(writable(src.Field(i)), depth+1)
		if !changed {
			continue
		}
		if !out.IsValid() {
			out = reflect.New(t).Elem()
			out.Set(src)
		}
		writable(out.Field(i)).Set(f)
	}
	if !out.IsValid() {
		return v, false
	}
	return out, true
}

// writable returns an addressable field with reflect's read-only flag cleared.
// Only an embedded unexported field carries the flag here, and encoding/json
// marshals the exported fields promoted from it, so the walk must reach them.
func writable(f reflect.Value) reflect.Value {
	if f.CanSet() {
		return f
	}
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
}
