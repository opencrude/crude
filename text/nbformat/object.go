package nbformat

import (
	"encoding/json"
)

// Object is an ordered JSON object stored in a notebook, such as notebook,
// cell or output metadata. It keeps the original key order, unknown keys
// and exact values (numbers keep their original text).
//
// An Object is a view: copies of an Object value, and the nested views that
// Object returns, share storage with the notebook. The zero value is an
// empty object that allocates storage on its first Set.
type Object struct {
	n    *node
	root *node // the outermost object of the view, which records changes
}

func objectView(n *node) Object { return Object{n: n, root: n} }

func (o *Object) touch() {
	if o.root != nil {
		o.root.dirty = true
	}
	if o.n != nil {
		o.n.dirty = true
	}
}

// node returns the object's storage, allocating it for a zero Object.
func (o *Object) ensure() *node {
	if o.n == nil {
		o.n = objectNode(nil)
		o.root = o.n
	}
	return o.n
}

// changed reports whether the view no longer shows the original node or
// was changed through a setter.
func (o *Object) changed(orig *node) bool {
	return o.n != orig || (o.n != nil && o.n.dirty)
}

// Len returns the number of keys.
func (o *Object) Len() int {
	if o.n == nil {
		return 0
	}
	return len(o.n.pairs)
}

// Keys returns the keys in stored order. A duplicated key is listed once.
func (o *Object) Keys() []string {
	if o.n == nil {
		return nil
	}
	keys := make([]string, 0, len(o.n.pairs))
	seen := make(map[string]bool, len(o.n.pairs))
	for _, p := range o.n.pairs {
		if !seen[p.key] {
			seen[p.key] = true
			keys = append(keys, p.key)
		}
	}
	return keys
}

// Has reports whether key is present.
func (o *Object) Has(key string) bool { return o.n.lookup(key) != nil }

// Value returns the value of key as compact JSON. Numbers keep their
// original text, which may be NaN or Infinity as Python writes them.
func (o *Object) Value(key string) (json.RawMessage, bool) {
	v := o.n.lookup(key)
	if v == nil {
		return nil, false
	}
	return compactJSON(v), true
}

// String returns the value of key when it is a JSON string.
func (o *Object) String(key string) (string, bool) {
	v := o.n.lookup(key)
	if v == nil || v.kind != kindString {
		return "", false
	}
	return v.text(), true
}

// Object returns a view of the value of key when it is a JSON object.
// Changes through the view change o.
func (o *Object) Object(key string) (Object, bool) {
	v := o.n.lookup(key)
	if v == nil || v.kind != kindObject {
		return Object{}, false
	}
	root := o.root
	if root == nil {
		root = o.n
	}
	return Object{n: v, root: root}, true
}

// Set sets key to a JSON value. An existing key keeps its position; a new
// key is added at the end (or in sorted position when the notebook sorts
// keys).
func (o *Object) Set(key string, value json.RawMessage) error {
	v, err := parseJSON(string(value))
	if err != nil {
		return err
	}
	o.set(key, v)
	return nil
}

// SetString sets key to a JSON string.
func (o *Object) SetString(key, value string) { o.set(key, stringNode(value)) }

func (o *Object) set(key string, v *node) {
	n := o.ensure()
	o.touch()
	for i := len(n.pairs) - 1; i >= 0; i-- {
		if n.pairs[i].key == key {
			n.pairs[i].val = v
			return
		}
	}
	n.pairs = append(n.pairs, pair{key: key, val: v})
}

// Delete removes every occurrence of key and reports whether it was present.
func (o *Object) Delete(key string) bool {
	if o.n == nil {
		return false
	}
	kept := o.n.pairs[:0:0]
	for _, p := range o.n.pairs {
		if p.key != key {
			kept = append(kept, p)
		}
	}
	if len(kept) == len(o.n.pairs) {
		return false
	}
	o.n.pairs = kept
	o.touch()
	return true
}

// MarshalJSON returns the object as compact JSON.
func (o *Object) MarshalJSON() ([]byte, error) {
	if o.n == nil {
		return []byte("{}"), nil
	}
	return compactJSON(o.n), nil
}

// clone returns an independent deep copy.
func (o *Object) clone() Object {
	if o.n == nil {
		return objectView(objectNode(nil))
	}
	return objectView(o.n.clone())
}
