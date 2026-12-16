package largetext

import (
	"bytes"
	"slices"
	"unicode/utf8"
)

// storePage keeps a page; the least used pages leave first.
func (d *Doc) storePage(off int64, data []byte) {
	if off%PageSize != 0 || len(data) == 0 {
		return
	}
	d.tick++
	d.pages[off] = &page{data: data, used: d.tick}
	delete(d.wanted, off)
	delete(d.inflight, off)
	for len(d.pages) > maxPages {
		var oldest int64 = -1
		var used uint64
		for k, p := range d.pages {
			if oldest < 0 || p.used < used {
				oldest, used = k, p.used
			}
		}
		delete(d.pages, oldest)
	}
}

// fileBytes reads the file from s to e out of the pages, and asks for the
// pages that are missing.
func (d *Doc) fileBytes(dst []byte, s, e int64) ([]byte, bool) {
	ok := true
	for p := s - s%PageSize; p < e; p += PageSize {
		pg := d.pages[p]
		if pg == nil {
			if !d.inflight[p] && !d.wanted[p] {
				d.wanted[p] = true
				if d.notify != nil {
					d.notify()
				}
			}
			ok = false
			continue
		}
		d.tick++
		pg.used = d.tick
		if !ok {
			continue
		}
		lo, hi := max(s, p)-p, min(e, p+int64(len(pg.data)))-p
		if lo >= hi {
			ok = false
			continue
		}
		dst = append(dst, pg.data[lo:hi]...)
	}
	return dst, ok
}

// Read returns the text from s to e, or false when pages are missing.
// The missing pages are asked for.
func (d *Doc) Read(s, e int64) ([]byte, bool) {
	return d.readInto(nil, s, e)
}

// readInto is Read that reuses the room of dst.
func (d *Doc) readInto(dst []byte, s, e int64) ([]byte, bool) {
	s, e = max(0, s), min(e, d.length)
	out := slices.Grow(dst[:0], int(max(0, e-s)))
	ok := true
	pos := int64(0)
	for _, p := range d.pieces {
		ps, pe := pos, pos+p.n
		pos = pe
		if pe <= s || ps >= e {
			continue
		}
		lo, hi := max(s, ps)-ps+p.off, min(e, pe)-ps+p.off
		if p.add {
			out = append(out, d.add[lo:hi]...)
			continue
		}
		var got bool
		out, got = d.fileBytes(out, lo, hi)
		ok = ok && got
	}
	return out, ok
}

// refresh moves the part on show when the view asked for another part, a
// jump waits or an undo changed the text. Missing pages are asked for.
func (d *Doc) refresh() {
	target := d.want
	if target < 0 && !d.stale {
		return
	}
	if target < 0 {
		target = d.caret
	}
	start := d.start
	n := int64(len(d.text))
	if d.stale || target < start+partSize/8 && start > 0 || target > start+n-partSize/8 && start+n < d.length || target < start || target > start+n {
		var ok bool
		if start, ok = d.safeStart(max(0, target-partSize/2)); !ok {
			return
		}
	}
	end := min(d.length, start+partSize)
	text, ok := d.Read(start, end)
	if !ok {
		return
	}
	if end < d.length {
		// End the part after a whole line.
		if i := bytes.LastIndexByte(text, '\n'); i >= len(text)*7/8 {
			text = text[:i+1]
		} else {
			// An exceptionally long line can straddle the window boundary.
			for i := max(0, len(text)-utf8.UTFMax+1); i < len(text); i++ {
				if utf8.RuneStart(text[i]) && !utf8.FullRune(text[i:]) {
					text = text[:i]
					break
				}
			}
		}
	}
	moved := start != d.start || d.stale || !bytes.Equal(text, d.text)
	if start != d.start || d.stale {
		d.startLine, d.lineKnown = d.lineAt(start, text)
	}
	d.start, d.text, d.stale, d.want = start, text, false, -1
	if d.jump >= 0 {
		d.anchor, d.caret, d.jump = d.jumpAnchor, d.jump, -1
	}
	d.anchor = max(0, min(d.anchor, d.length))
	d.caret = max(0, min(d.caret, d.length))
	if moved {
		d.rev++
	}
}

// lineAt finds the line of a new part start, whose text is text: from the
// old part when the two overlap, or from a checkpoint before any edit.
func (d *Doc) lineAt(start int64, text []byte) (int64, bool) {
	if start == 0 {
		return 0, true
	}
	if d.lineKnown && !d.stale {
		switch old := d.start; {
		case start > old && start <= old+int64(len(d.text)):
			return d.startLine + int64(bytes.Count(d.text[:start-old], newline)), true
		case start < old && old <= start+int64(len(text)):
			return d.startLine - int64(bytes.Count(text[:old-start], newline)), true
		}
	}
	// A checkpoint counts lines of the file: it holds when the text up to
	// it is the file's own. The lines from the last checkpoint before the
	// start are counted when that text is in memory.
	if len(d.pieces) == 0 || d.pieces[0].add || d.pieces[0].off != 0 || d.pieces[0].n < start {
		return 0, false
	}
	i, found := slices.BinarySearchFunc(d.index, start, func(c Checkpoint, t int64) int { return cmp64(c.Offset, t) })
	if found {
		return d.index[i].Line, true
	}
	if i == 0 || start-d.index[i-1].Offset > PageSize {
		return 0, false
	}
	cp := d.index[i-1]
	between, ok := d.Read(cp.Offset, start)
	if !ok {
		return 0, false
	}
	return cp.Line + int64(bytes.Count(between, newline)), true
}

var newline = []byte{'\n'}

// safeStart finds where a part that starts near off begins: at the start
// of a block outside code and math, when the index knows one, or else at
// the start of a line.
func (d *Doc) safeStart(off int64) (int64, bool) {
	if off <= 0 {
		return 0, true
	}
	i, _ := slices.BinarySearchFunc(d.index, off, func(c Checkpoint, t int64) int { return cmp64(d.toText(c.Offset), t) })
	for lower := max(0, i-64); i > lower; {
		i--
		at := d.toText(d.index[i].Offset)
		if at >= 0 && at <= off && off-at <= partSize/4 {
			return at, true
		}
		if at >= 0 && off-at > partSize/4 {
			break
		}
	}
	from := max(0, off-partSize/4)
	text, ok := d.Read(from, off)
	if !ok {
		return 0, false
	}
	if i := bytes.LastIndex(text, []byte("\n\n")); i >= 0 {
		return from + int64(i) + 2, true
	}
	if i := bytes.LastIndexByte(text, '\n'); i >= 0 {
		return from + int64(i) + 1, true
	}
	for len(text) > 0 && !utf8.RuneStart(text[0]) {
		from++
		text = text[1:]
	}
	return from, true
}

// toText finds where a file offset is in the text, or -1 when an edit
// took it out.
func (d *Doc) toText(off int64) int64 {
	pos := int64(0)
	for _, p := range d.pieces {
		if !p.add && off >= p.off && off < p.off+p.n {
			return pos + off - p.off
		}
		pos += p.n
	}
	if off == d.size {
		return d.length
	}
	return -1
}

func cmp64(a, b int64) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	}
	return 0
}

// Requests returns the pages to read and marks them as being read.
func (d *Doc) Requests() []int64 {
	if len(d.wanted) == 0 {
		return nil
	}
	out := make([]int64, 0, len(d.wanted))
	for p := range d.wanted {
		out = append(out, p)
		d.inflight[p] = true
	}
	clear(d.wanted)
	slices.Sort(out)
	return out
}

// ApplyPage takes a page that was read. A page of another version of the
// file stops the document: the file changed on the disk.
func (d *Doc) ApplyPage(off int64, data []byte, version string, err error) {
	delete(d.inflight, off)
	if err != nil {
		d.err = err
		return
	}
	if version != d.version {
		d.err = ErrChanged
		return
	}
	d.storePage(off, data)
	d.refresh()
}
