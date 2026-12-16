package largetext

import (
	"bytes"
	"slices"
	"unicode"
	"unicode/utf8"

	"crude/tui/rendering"
	"crude/workspace/document"
)

// MaxCopy is the most text that a copy takes.
const MaxCopy = 64 << 20

// Selection returns the selected text, and false when it is too long or
// its pages are not in memory yet.
func (d *Doc) Selection() (string, bool) {
	lo, hi := min(d.anchor, d.caret), max(d.anchor, d.caret)
	if hi-lo > MaxCopy {
		return "", false
	}
	b, ok := d.Read(lo, hi)
	return string(b), ok
}

// HasSelection reports whether text is selected.
func (d *Doc) HasSelection() bool { return d.anchor != d.caret }

// Type puts text in place of the selection.
func (d *Doc) Type(text string) error {
	lo, hi := min(d.anchor, d.caret), max(d.anchor, d.caret)
	if lo < d.start || hi > d.start+int64(len(d.text)) {
		return d.replaceFar(lo, hi, text)
	}
	s, e := int(lo-d.start), int(hi-d.start)
	return d.ReplaceSources([]document.Edit{{Start: s, End: e, Text: text}}, s+len(text))
}

// replaceFar replaces a selection that goes past the part on show.
func (d *Doc) replaceFar(lo, hi int64, text string) error {
	if d.ReadOnly() {
		return ErrBusy
	}
	d.undo = append(d.undo, d.snapshot())
	d.redo = d.redo[:0]
	d.joinable = false
	d.replace(lo, hi, text)
	d.edits++
	d.anchor, d.caret = lo+int64(len(text)), lo+int64(len(text))
	d.jumpAnchor, d.jump, d.want, d.stale = d.caret, d.caret, d.caret, true
	d.refresh()
	return nil
}

// DeleteBack deletes the selection, or the character before the caret.
func (d *Doc) DeleteBack() error {
	if d.HasSelection() {
		return d.Type("")
	}
	c := d.local(d.caret)
	if c == 0 {
		return nil
	}
	from := max(0, c-64)
	at := from
	for at < c {
		_, size := firstCluster(d.text[at:c])
		if at+size >= c {
			break
		}
		at += size
	}
	return d.ReplaceSources([]document.Edit{{Start: at, End: c}}, at)
}

// DeleteForward deletes the selection, or the character after the caret.
func (d *Doc) DeleteForward() error {
	if d.HasSelection() {
		return d.Type("")
	}
	c := d.local(d.caret)
	if c >= len(d.text) {
		return nil
	}
	_, size := firstCluster(d.text[c:])
	return d.ReplaceSources([]document.Edit{{Start: c, End: c + size}}, c)
}

// firstCluster is the first character of b with its marks.
func firstCluster(b []byte) ([]byte, int) {
	if len(b) > 0 && b[0] == '\r' && len(b) > 1 && b[1] == '\n' {
		return b[:2], 2
	}
	g, _ := rendering.FirstGrapheme(b)
	if len(g) == 0 {
		_, n := utf8.DecodeRune(b)
		return b[:max(1, n)], max(1, n)
	}
	return g, len(g)
}

// SelectAll selects the whole text.
func (d *Doc) SelectAll() {
	d.anchor, d.caret = 0, d.length
	d.joinable = false
}

// findState is a search that runs over the text a chunk at a time.
type findState struct {
	query   []byte
	fold    bool
	forward bool
	at      int64 // where the next chunk starts (forward) or ends
	done    int64 // how much of the text the search covered
	chunk   []byte
	folded  []byte
}

// foldInto writes text with each rune in lower case to dst. A rune whose
// lower case has another UTF-8 length stays as it is, so each byte offset in
// dst is the offset of the same byte in text.
func foldInto(dst, text []byte) []byte {
	dst = slices.Grow(dst[:0], len(text))
	for i := 0; i < len(text); {
		c := text[i]
		if c < utf8.RuneSelf {
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			dst = append(dst, c)
			i++
			continue
		}
		r, n := utf8.DecodeRune(text[i:])
		if l := unicode.ToLower(r); l != r && utf8.RuneLen(l) == n {
			dst = utf8.AppendRune(dst, l)
		} else {
			dst = append(dst, text[i:i+n]...)
		}
		i += n
	}
	return dst
}

// FindStatus is where a search stands.
type FindStatus int

const (
	// FindNone means that no search runs.
	FindNone FindStatus = iota
	// FindRunning means that the search waits for pages.
	FindRunning
	// FindFound means that the search selected a match.
	FindFound
	// FindMissing means that the text has no match.
	FindMissing
)

// Find starts a search for query from the caret. Without capital letters
// in the query, case does not matter.
func (d *Doc) Find(query string, forward bool) FindStatus {
	if query == "" {
		d.find = nil
		return FindNone
	}
	q := []byte(query)
	fold := bytes.Equal(foldInto(nil, q), q)
	at := max(d.anchor, d.caret)
	if !forward {
		at = min(d.anchor, d.caret)
	}
	d.find = &findState{query: q, fold: fold, forward: forward, at: at}
	return d.FindStep()
}

// FindStep goes on with the search as far as the pages in memory allow.
func (d *Doc) FindStep() FindStatus {
	f := d.find
	if f == nil {
		return FindNone
	}
	q := f.query
	span := PageSize + int64(len(q)) - 1
	for range 32 {
		if f.done >= d.length+PageSize {
			d.find = nil
			return FindMissing
		}
		s, e := f.at, min(d.length, f.at+span)
		if !f.forward {
			s, e = max(0, f.at-span), f.at
		}
		chunk, ok := d.readInto(f.chunk, s, e)
		f.chunk = chunk
		if !ok {
			return FindRunning
		}
		if f.fold {
			f.folded = foldInto(f.folded, chunk)
			chunk = f.folded
		}
		var i int
		if f.forward {
			i = bytes.Index(chunk, q)
		} else {
			i = bytes.LastIndex(chunk, q)
		}
		if i >= 0 {
			at := s + int64(i)
			d.find = nil
			d.JumpSelect(at, at+int64(len(q)))
			return FindFound
		}
		f.done += PageSize
		if f.forward {
			if f.at += PageSize; f.at >= d.length {
				f.at = 0
			}
		} else if f.at -= PageSize; f.at <= 0 {
			f.at = d.length
		}
	}
	return FindRunning
}
