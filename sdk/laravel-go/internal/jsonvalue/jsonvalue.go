// Package jsonvalue turns what an application records into plain values that are
// safe to keep, mask and store.
package jsonvalue

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
)

// maxDepth limits how deeply nested a stored value may be. MongoDB rejects a
// whole document that nests too far.
const maxDepth = 24

// Snapshot copies v so the application may keep changing it after the call.
// Recording only happens later, on another goroutine, and reading a map there
// while the application writes to it would crash the process.
func Snapshot(v any) (copied any) {
	defer func() {
		if recover() != nil { // a MarshalJSON method that panics
			copied = Unserializable(v)
		}
	}()
	switch v := v.(type) {
	case nil, string, bool, int, int32, int64, float64:
		return v
	case json.RawMessage:
		return slices.Clone(v)
	}
	data, err := Marshal(v)
	if err != nil {
		return Unserializable(v)
	}
	return json.RawMessage(data)
}

// Unserializable returns what is stored instead of a value that JSON can't hold.
func Unserializable(v any) string { return fmt.Sprintf("<%T: not serializable>", v) }

// Plain converts v to nil, bool, string, int64, float64, []any and
// map[string]any, the only types that masks and the store have to handle.
func Plain(v any) any {
	switch v := v.(type) {
	case nil, bool, int64, float64:
		return v
	case string:
		return strings.ToValidUTF8(v, "\uFFFD")
	case int:
		return int64(v)
	case int32:
		return int64(v)
	}
	raw, ok := v.(json.RawMessage)
	if !ok {
		switch s := Snapshot(v).(type) {
		case json.RawMessage:
			raw = s
		default:
			return s
		}
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber() // keeps large integers exact
	var decoded any
	if err := d.Decode(&decoded); err != nil {
		return Unserializable(v)
	}
	return simplify(decoded, 0)
}

// simplify replaces json.Number with int64 or float64 and cuts off deep nesting.
func simplify(v any, depth int) any {
	if depth > maxDepth {
		return "<max depth>"
	}
	switch v := v.(type) {
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return v.String()
	case []any:
		for i := range v {
			v[i] = simplify(v[i], depth+1)
		}
	case map[string]any:
		for k := range v {
			v[k] = simplify(v[k], depth+1)
		}
	}
	return v
}

// Marshal encodes v without turning <, > and & into \u003c escapes.
func Marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(b.Bytes(), []byte("\n")), nil
}
