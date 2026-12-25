package nbformat

import (
	"encoding/json"
	"slices"
	"strings"
)

// Bundle is an ordered MIME bundle: the data of a display_data or
// execute_result output, or one cell attachment. Text values are strings
// joined from their saved lines. Values of JSON MIME types
// (application/json and any application/*+json, such as Plotly's
// application/vnd.plotly.v1+json) and any other non-text values stay JSON.
//
// Copies of a Bundle value share their entries.
type Bundle struct {
	entries []*bundleEntry
	orig    *node // the document object the bundle was read from
	dirty   bool  // an entry was added or removed
}

type bundleEntry struct {
	mime     string
	keyRaw   string
	json     *node  // value of a JSON or other non-text entry
	doc      *node  // document node of a text entry (string or list of lines)
	text     string // text of a text entry, valid when textOK
	textOK   bool
	modified bool // text was set after reading
}

// isJSONMIME reports whether nbformat keeps values of mime as JSON.
func isJSONMIME(mime string) bool {
	return mime == "application/json" ||
		(strings.HasPrefix(mime, "application/") && strings.HasSuffix(mime, "+json"))
}

// isSplitMIME reports whether nbformat writes text of mime as a list of
// lines.
func isSplitMIME(mime string) bool {
	return strings.HasPrefix(mime, "text/") || mime == "application/javascript" || mime == "image/svg+xml"
}

// bundleFromNode reads a MIME bundle object.
func bundleFromNode(n *node) Bundle {
	b := Bundle{orig: n, entries: make([]*bundleEntry, len(n.pairs))}
	for i, p := range n.pairs {
		e := &bundleEntry{mime: p.key, keyRaw: p.keyRaw}
		if !isJSONMIME(p.key) && (p.val.kind == kindString || p.val.stringList()) {
			e.doc = p.val
		} else {
			e.json = p.val
		}
		b.entries[i] = e
	}
	return b
}

// freshBundle reads a MIME bundle that did not come from the notebook file,
// such as a kernel message. Its text is written in the notebook's style.
func freshBundle(n *node) Bundle {
	b := bundleFromNode(n)
	b.orig = nil
	for _, e := range b.entries {
		e.keyRaw = ""
		if e.doc != nil {
			e.text, e.textOK, e.modified = e.doc.joined(), true, true
			e.doc = nil
		}
	}
	return b
}

func (b *Bundle) entry(mime string) *bundleEntry {
	for _, e := range slices.Backward(b.entries) {
		if e.mime == mime {
			return e
		}
	}
	return nil
}

func (e *bundleEntry) value() string {
	if !e.textOK {
		e.text, e.textOK = e.doc.joined(), true
	}
	return e.text
}

// Len returns the number of entries.
func (b *Bundle) Len() int { return len(b.entries) }

// MIMETypes returns the MIME types in stored order.
func (b *Bundle) MIMETypes() []string {
	out := make([]string, 0, len(b.entries))
	for i, e := range b.entries {
		if b.entry(e.mime) == b.entries[i] {
			out = append(out, e.mime)
		}
	}
	return out
}

// Has reports whether the bundle has a value for mime.
func (b *Bundle) Has(mime string) bool { return b.entry(mime) != nil }

// Text returns the value of a text entry, such as text/plain or the base64
// data of image/png. It reports false for a missing or JSON entry.
func (b *Bundle) Text(mime string) (string, bool) {
	e := b.entry(mime)
	if e == nil || e.json != nil {
		return "", false
	}
	return e.value(), true
}

// JSON returns the value of a JSON entry, such as application/json, as
// compact JSON. It reports false for a missing or text entry.
func (b *Bundle) JSON(mime string) (json.RawMessage, bool) {
	read := b.JSONSource(mime)
	if read == nil {
		return nil, false
	}
	return read(), true
}

// JSONSource captures an immutable JSON value for later encoding, or nil
// for a missing or text entry. Replacing the bundle cannot retarget a read.
func (b *Bundle) JSONSource(mime string) func() json.RawMessage {
	e := b.entry(mime)
	if e == nil || e.json == nil {
		return nil
	}
	value := e.json
	return func() json.RawMessage { return compactJSON(value) }
}

// JSONPreview returns the first lines of a pretty-printed JSON entry and
// the number of hidden lines. A nonpositive limit shows the entire entry.
// The preview is display text, not a JSON value to save.
func (b *Bundle) JSONPreview(mime string, limit int) (text string, hidden int, ok bool) {
	e := b.entry(mime)
	if e == nil || e.json == nil {
		return "", 0, false
	}
	w := writer{st: &style{pretty: true, indent: "  ", newline: "\n", keySep: ": "}, lineLimit: limit}
	w.value(e.json, 0)
	return string(w.b), w.hidden, true
}

// SetText sets a text value. For a JSON MIME type the text is stored as a
// JSON string.
func (b *Bundle) SetText(mime, text string) {
	if isJSONMIME(mime) {
		b.setJSON(mime, stringNode(text))
		return
	}
	e := b.entry(mime)
	if e == nil {
		e = &bundleEntry{mime: mime}
		b.entries = append(b.entries, e)
		b.dirty = true
	}
	e.json = nil
	e.text, e.textOK, e.modified = text, true, true
}

// SetJSON sets a JSON value.
func (b *Bundle) SetJSON(mime string, value json.RawMessage) error {
	v, err := parseJSON(string(value))
	if err != nil {
		return err
	}
	b.setJSON(mime, v)
	return nil
}

func (b *Bundle) setJSON(mime string, v *node) {
	e := b.entry(mime)
	if e == nil {
		e = &bundleEntry{mime: mime}
		b.entries = append(b.entries, e)
	}
	*e = bundleEntry{mime: e.mime, keyRaw: e.keyRaw, json: v, modified: true}
	b.dirty = true
}

// Delete removes the value for mime and reports whether it was present.
func (b *Bundle) Delete(mime string) bool {
	kept := b.entries[:0:0]
	for _, e := range b.entries {
		if e.mime != mime {
			kept = append(kept, e)
		}
	}
	if len(kept) == len(b.entries) {
		return false
	}
	b.entries = kept
	b.dirty = true
	return true
}

// Preferred returns the first MIME type in order that the bundle has.
func (b *Bundle) Preferred(order []string) (string, bool) {
	for _, mime := range order {
		if b.Has(mime) {
			return mime, true
		}
	}
	return "", false
}

// clone returns a copy whose entries are independent.
func (b *Bundle) clone() Bundle {
	c := Bundle{orig: nil, dirty: true, entries: make([]*bundleEntry, len(b.entries))}
	for i, e := range b.entries {
		ce := *e
		ce.json = e.json.clone()
		if ce.doc != nil {
			ce.text, ce.textOK, ce.modified, ce.doc = e.value(), true, true, nil
		}
		ce.keyRaw = ""
		c.entries[i] = &ce
	}
	return c
}

// toNode returns the bundle as a JSON object and whether it differs from
// orig, the document object it was read from.
func (b *Bundle) toNode(ctx *marshalCtx, orig *node) (*node, bool) {
	changed := b.dirty || b.orig != orig
	if !changed {
		for _, e := range b.entries {
			if e.modified && (e.json != nil || e.doc == nil || e.text != e.doc.joined()) {
				changed = true
				break
			}
		}
		if !changed && orig != nil {
			return orig, false
		}
	}
	pairs := make([]pair, len(b.entries))
	for i, e := range b.entries {
		var v *node
		switch {
		case e.json != nil:
			v = e.json
		case e.doc != nil && (!e.modified || e.text == e.doc.joined()):
			v = e.doc
		default:
			v = ctx.textNode(e.text, isSplitMIME(e.mime))
		}
		pairs[i] = pair{key: e.mime, keyRaw: e.keyRaw, val: v}
	}
	return objectNode(pairs), changed
}
