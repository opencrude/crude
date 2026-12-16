package markdownlive

import (
	"strings"

	"crude/text/mdsyntax"
	"crude/tui/cell"
)

// item is one element of a paragraph before it wraps into rows: a cell, a
// line break or an inline picture.
type item struct {
	c vcell
	// brk ends a source line here; c.src is the offset of the line end.
	brk bool
	// rows and base describe an inline picture: its height in rows and the
	// row of its baseline, where the text beside it goes.
	rows, base int
}

// inliner turns the inline nodes of one paragraph, heading or table cell
// into items. Markup that the caret is near shows as source; elsewhere it
// is hidden and only its effect shows.
type inliner struct {
	c     *layoutCtx
	items []item
	// lines are the source lines of the block. Source between nodes is
	// shown only where it lies inside a line, never a container prefix.
	lines []mdsyntax.Line
	// active breaks rows at every source line ending, so that each source
	// line is its own row while the caret is in the block.
	active bool
}

// inline borrows the view's scratch for a run that wraps immediately.
// Tables keep all their cells until column sizing, so use owned items there.
func (c *layoutCtx) inline(lines []mdsyntax.Line, active bool) inliner {
	items := c.scratch
	c.scratch = nil
	return inliner{c: c, lines: lines, active: active, items: items}
}

func (in *inliner) wrap(spec wrapSpec) []row {
	rows := wrap(in.items, spec)
	// Rows own their cells. Release source strings and pictures before
	// reuse, and don't keep an unusually large paragraph alive.
	if cap(in.items) <= 8192 {
		clear(in.items)
		in.c.scratch = in.items[:0]
	}
	return rows
}

// add appends cells as items.
func (in *inliner) add(cells []vcell) {
	for _, c := range cells {
		in.items = append(in.items, item{c: c})
	}
}

// text shows source bytes [start, end) as themselves.
func (in *inliner) text(start, end int, st style) {
	if start >= end {
		return
	}
	emitText(in.c.src[start:end], in.c.rel(start), st, 0, func(c vcell) {
		in.items = append(in.items, item{c: c})
	})
}

// literal shows decoded text that stands for source [start, end): each of
// its graphemes maps to the whole range.
func (in *inliner) literal(text string, start, end int, st style) {
	lo, hi := int32(in.c.rel(start)), int32(in.c.rel(end))
	before := len(in.items)
	emitText(text, -1, st, 0, func(c vcell) {
		c.src, c.end = lo, hi
		in.items = append(in.items, item{c: c})
	})
	if len(in.items) == before && end > start {
		in.items = append(in.items, item{c: vcell{text: "·", width: 1, fg: in.c.pal.muted, src: lo, end: hi}})
	}
}

// markup shows markup source [start, end) quietly, clipped to the block's
// lines.
func (in *inliner) markup(start, end int) {
	in.source(start, end, style{fg: in.c.pal.muted})
}

// source shows source [start, end) in a style, clipped to the block's lines.
func (in *inliner) source(start, end int, st style) {
	if start >= end {
		return
	}
	if len(in.lines) == 0 {
		in.text(start, end, st)
		return
	}
	for _, ln := range in.lines {
		a, b := max(start, ln.Start), min(end, ln.End)
		if a < b {
			in.text(a, b, st)
		}
	}
}

// brk ends a row at a source line end.
func (in *inliner) brk(at int) {
	in.items = append(in.items, item{brk: true, c: vcell{src: int32(in.c.rel(at)), end: int32(in.c.rel(at))}})
}

// nodes shows a list of inline nodes. pos is where the previous node ended;
// source between nodes shows where the caret reveals it.
func (in *inliner) nodes(list []*mdsyntax.Node, st style, pos int) {
	for _, n := range list {
		if in.c.revealed(pos, n.Start) {
			in.source(pos, n.Start, style{fg: in.c.pal.muted})
		}
		in.node(n, st)
		pos = n.End
	}
}

// node shows one inline node.
func (in *inliner) node(n *mdsyntax.Node, st style) {
	c, pal := in.c, in.c.pal
	shown := c.revealed(n.Start, n.End)
	switch n.Kind {
	case mdsyntax.Text:
		switch {
		case n.Marker.Len() > 0: // a backslash escape
			if shown {
				in.markup(n.Marker.Start, n.Marker.End)
			}
			in.text(n.Content.Start, n.Content.End, st)
		case c.src[n.Start:n.End] == n.Literal:
			in.text(n.Start, n.End, st)
		case shown:
			in.text(n.Start, n.End, st)
		default:
			in.literal(n.Literal, n.Start, n.End, st)
		}
	case mdsyntax.SoftBreak:
		if in.active {
			in.brk(n.Start)
			return
		}
		end := n.Start
		if end < len(c.src) && c.src[end] == '\n' {
			end++
		}
		in.add([]vcell{{text: " ", width: 1, fg: st.fg, bg: st.bg, src: int32(c.rel(n.Start)), end: int32(c.rel(end))}})
	case mdsyntax.HardBreak:
		if shown {
			in.markup(n.Start, n.End)
		}
		in.brk(n.End)
	case mdsyntax.CodeSpan:
		cs := st
		cs.bg, cs.fg = pal.codeBg, pal.accent2
		if shown {
			in.markup(n.Marker.Start, n.Marker.End)
			in.text(n.Content.Start, n.Content.End, cs)
			in.markup(n.Closer.Start, n.Closer.End)
			return
		}
		body := c.src[n.Content.Start:n.Content.End]
		switch {
		case body == n.Literal:
			in.text(n.Content.Start, n.Content.End, cs)
		case strings.Contains(body, n.Literal) && !strings.Contains(n.Literal, "\n"):
			at := n.Content.Start + strings.Index(body, n.Literal)
			in.text(at, at+len(n.Literal), cs)
		default:
			in.literal(n.Literal, n.Content.Start, n.Content.End, cs)
		}
	case mdsyntax.Emphasis, mdsyntax.Strong, mdsyntax.Strikethrough:
		inner := st
		switch n.Kind {
		case mdsyntax.Emphasis:
			inner.attr |= cell.AttrItalic
		case mdsyntax.Strong:
			inner.attr |= cell.AttrBold
		default:
			inner.attr |= cell.AttrStrikethrough
			if inner.fg == pal.fg {
				inner.fg = pal.muted
			}
		}
		if shown {
			in.markup(n.Marker.Start, n.Marker.End)
		}
		in.nodes(n.Children, inner, n.Content.Start)
		if shown {
			if in.c.revealed(lastEnd(n), n.Content.End) {
				in.markup(lastEnd(n), n.Content.End)
			}
			in.markup(n.Closer.Start, n.Closer.End)
		}
	case mdsyntax.Link:
		link := st
		link.fg, link.attr = pal.accent2, link.attr|cell.AttrUnderline
		if n.Link != nil {
			link.link = n.Link.Destination
		}
		if shown {
			in.markup(n.Start, n.Content.Start)
			in.nodes(n.Children, link, n.Content.Start)
			in.markup(max(lastEnd(n), n.Content.End), n.End)
			return
		}
		if len(n.Children) == 0 {
			text := c.pal.glyphs.link
			if text == "" && n.Link != nil {
				text = n.Link.Destination
			}
			in.literal(text, n.Start, n.End, link)
			return
		}
		in.nodes(n.Children, link, n.Content.Start)
	case mdsyntax.Image:
		if shown {
			in.source(n.Start, n.End, style{fg: pal.muted, bg: st.bg})
			return
		}
		in.inlineImage(n, st)
	case mdsyntax.Autolink:
		link := st
		link.fg, link.attr = pal.accent2, link.attr|cell.AttrUnderline
		if n.Link != nil {
			link.link = n.Link.Destination
		}
		if shown || n.Content.Len() == 0 {
			in.text(n.Start, n.End, link)
			return
		}
		in.markup(n.Start, n.Content.Start) // empty for extended autolinks
		in.text(n.Content.Start, n.Content.End, link)
	case mdsyntax.RawHTML:
		in.source(n.Start, n.End, style{fg: pal.muted, bg: st.bg, attr: st.attr})
	case mdsyntax.InlineMath:
		if shown {
			in.markup(n.Marker.Start, n.Marker.End)
			in.source(n.Content.Start, n.Content.End, style{fg: pal.accent, bg: st.bg})
			in.markup(n.Closer.Start, n.Closer.End)
			return
		}
		if in.c.typst {
			in.typst(n, st)
			return
		}
		in.math(n, st)
	case mdsyntax.Embed:
		if shown {
			in.markup(n.Marker.Start, n.Marker.End)
			in.source(n.Content.Start, n.Content.End, style{fg: pal.accent, bg: st.bg})
			return
		}
		in.typst(n, st)
	default:
		in.source(n.Start, n.End, st)
	}
}

// lastEnd is where the last child of n ends, or where its content starts.
func lastEnd(n *mdsyntax.Node) int {
	if len(n.Children) == 0 {
		return n.Content.Start
	}
	return n.Children[len(n.Children)-1].End
}

// inlineImage shows an image inside text: an icon and its description.
func (in *inliner) inlineImage(n *mdsyntax.Node, st style) {
	pal := in.c.pal
	alt := st
	alt.fg, alt.attr = pal.muted, st.attr|cell.AttrItalic
	if pal.glyphs.image != "" {
		in.add(decor(nil, pal.glyphs.image+" ", style{fg: pal.accent2, bg: st.bg}))
	} else {
		in.add(decor(nil, "[", style{fg: pal.muted, bg: st.bg}))
	}
	if len(n.Children) == 0 {
		name := "image"
		if n.Link != nil && n.Link.Destination != "" {
			name = n.Link.Destination
			if i := strings.LastIndexAny(name, "/\\"); i >= 0 && i+1 < len(name) {
				name = name[i+1:]
			}
		}
		in.literal(name, n.Start, n.End, alt)
	} else {
		in.nodes(n.Children, alt, n.Content.Start)
	}
	if pal.glyphs.image == "" {
		in.add(decor(nil, "]", style{fg: pal.muted, bg: st.bg}))
	}
}

// typst shows an inline part of a Typst document, an equation or code, as a
// picture, or as its source while the picture is being drawn or where the
// terminal draws no pictures.
func (in *inliner) typst(n *mdsyntax.Node, st style) {
	c, pal := in.c, in.c.pal
	got := c.picture(pictureRequest{kind: kindTypst, source: c.src[n.Start:n.End], preamble: c.preamble, maxCols: c.width})
	switch {
	case got.picture != nil:
		p := got.picture
		in.items = append(in.items, item{c: vcell{width: uint8(min(p.Cols, 255)), pic: p, src: int32(c.rel(n.Start)), end: int32(c.rel(n.End))},
			rows: p.Rows, base: got.baseline})
	case got.err != "":
		in.source(n.Start, n.End, style{fg: pal.danger, bg: st.bg, attr: cell.AttrUndercurl})
	case got.pending:
		in.source(n.Content.Start, n.Content.End, style{fg: pal.muted, bg: st.bg, attr: cell.AttrItalic})
	default:
		in.source(n.Content.Start, n.Content.End, style{fg: pal.accent, bg: st.bg})
	}
}

// math shows inline TeX as a picture, or as text where the terminal draws
// no pictures, or as its source while the picture is being drawn.
func (in *inliner) math(n *mdsyntax.Node, st style) {
	c, pal := in.c, in.c.pal
	tex := c.src[n.Content.Start:n.Content.End]
	got := c.picture(pictureRequest{kind: kindMath, source: tex, display: n.Level == 2, maxCols: c.width})
	switch {
	case got.picture != nil:
		p := got.picture
		in.items = append(in.items, item{c: vcell{width: uint8(min(p.Cols, 255)), pic: p, src: int32(c.rel(n.Start)), end: int32(c.rel(n.End))},
			rows: p.Rows, base: got.baseline})
	case got.text != nil:
		ms := st
		ms.fg = pal.accent
		if len(got.text) == 1 {
			in.literal(got.text[0], n.Start, n.End, ms)
			return
		}
		in.literal(strings.Join(got.text, " "), n.Start, n.End, ms)
	case got.err != "":
		in.source(n.Start, n.End, style{fg: pal.danger, bg: st.bg, attr: cell.AttrUndercurl})
	default:
		in.source(n.Content.Start, n.Content.End, style{fg: pal.muted, bg: st.bg, attr: cell.AttrItalic})
	}
}
