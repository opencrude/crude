package markdownlive

import (
	"slices"
	"strconv"
	"strings"

	"golang.org/x/net/html"

	"crude/text/mdsyntax"
	"crude/tui/cell"
	"crude/tui/mathtext"
	"crude/tui/ui"
)

// HTML in Markdown shows as GitHub shows it: the elements that GitHub keeps
// take effect, and everything else is left out. Nothing runs and nothing is
// fetched. Styles, scripts and embedded documents are dropped. A remote
// image shows as its description, linked to its address. As with other
// Markdown, an HTML block shows its source while the caret is on one of its
// lines, and an inline tag shows its markup on the line being edited.

// htmlKind is what an HTML element does to the text in it.
type htmlKind uint8

const (
	// htmlInline styles the text in it, or does nothing.
	htmlInline htmlKind = iota
	// htmlBlock starts and ends its own lines.
	htmlBlock
	// htmlHidden hides everything in it.
	htmlHidden
)

// htmlElements are the elements that GitHub keeps in Markdown, and a few
// old ones that READMEs still use. A tag that is not here, such as the T of
// List<T>, stays as written.
var htmlElements = map[string]htmlKind{
	"a": htmlInline, "abbr": htmlInline, "b": htmlInline, "bdi": htmlInline, "bdo": htmlInline,
	"big": htmlInline, "br": htmlInline, "cite": htmlInline, "code": htmlInline, "del": htmlInline,
	"dfn": htmlInline, "em": htmlInline, "font": htmlInline, "i": htmlInline, "img": htmlInline,
	"input": htmlInline, "ins": htmlInline, "kbd": htmlInline, "mark": htmlInline, "q": htmlInline,
	"rp": htmlInline, "rt": htmlInline, "ruby": htmlInline, "s": htmlInline, "samp": htmlInline,
	"small": htmlInline, "span": htmlInline, "strike": htmlInline, "strong": htmlInline, "sub": htmlInline,
	"sup": htmlInline, "time": htmlInline, "tt": htmlInline, "u": htmlInline, "var": htmlInline,
	"wbr": htmlInline, "picture": htmlInline, "source": htmlInline,

	"address": htmlBlock, "article": htmlBlock, "aside": htmlBlock, "blockquote": htmlBlock,
	"caption": htmlBlock, "center": htmlBlock, "dd": htmlBlock, "details": htmlBlock, "div": htmlBlock,
	"dl": htmlBlock, "dt": htmlBlock, "figcaption": htmlBlock, "figure": htmlBlock, "footer": htmlBlock,
	"h1": htmlBlock, "h2": htmlBlock, "h3": htmlBlock, "h4": htmlBlock, "h5": htmlBlock, "h6": htmlBlock,
	"header": htmlBlock, "hr": htmlBlock, "li": htmlBlock, "main": htmlBlock, "nav": htmlBlock,
	"ol": htmlBlock, "p": htmlBlock, "pre": htmlBlock, "section": htmlBlock, "summary": htmlBlock,
	"table": htmlBlock, "tbody": htmlBlock, "td": htmlInline, "tfoot": htmlBlock, "th": htmlInline,
	"thead": htmlBlock, "tr": htmlBlock, "ul": htmlBlock,

	"audio": htmlHidden, "canvas": htmlHidden, "embed": htmlHidden, "head": htmlHidden,
	"iframe": htmlHidden, "math": htmlHidden, "noembed": htmlHidden, "object": htmlHidden,
	"script": htmlHidden, "select": htmlHidden, "style": htmlHidden, "svg": htmlHidden,
	"template": htmlHidden, "textarea": htmlHidden, "title": htmlHidden, "video": htmlHidden,
}

// htmlVoid are the elements that have no end tag.
var htmlVoid = map[string]bool{"br": true, "hr": true, "img": true, "input": true, "source": true, "wbr": true}

// htmlMargin are the blocks that GitHub separates from their neighbors
// with space.
var htmlMargin = map[string]bool{
	"blockquote": true, "details": true, "dl": true, "figure": true, "h1": true, "h2": true, "h3": true,
	"h4": true, "h5": true, "h6": true, "ol": true, "p": true, "pre": true, "table": true, "ul": true,
}

// htmlTag is one tag. attrs holds only the attributes that change how the
// element shows.
type htmlTag struct {
	name    string
	end     bool
	void    bool
	comment bool
	attrs   map[string]string
}

func (t htmlTag) attr(name string) string { return strings.TrimSpace(t.attrs[name]) }

// parseHTMLTag reads the tag, comment or declaration of an inline node.
func parseHTMLTag(raw string) (htmlTag, bool) {
	z := html.NewTokenizer(strings.NewReader(raw))
	return readHTMLTag(z, z.Next())
}

func readHTMLTag(z *html.Tokenizer, tt html.TokenType) (htmlTag, bool) {
	switch tt {
	case html.CommentToken, html.DoctypeToken:
		return htmlTag{comment: true}, true
	case html.StartTagToken, html.EndTagToken, html.SelfClosingTagToken:
	default:
		return htmlTag{}, false
	}
	name, more := z.TagName()
	t := htmlTag{name: string(name), end: tt == html.EndTagToken}
	t.void = !t.end && (tt == html.SelfClosingTagToken || htmlVoid[t.name])
	for more {
		var k, v []byte
		k, v, more = z.TagAttr()
		switch key := string(k); key {
		case "align", "alt", "checked", "height", "href", "src", "start", "type", "width":
			if t.attrs == nil {
				t.attrs = make(map[string]string, 4)
			}
			t.attrs[key] = string(v)
		}
	}
	return t, true
}

// htmlStyle is the style inside an inline element.
func htmlStyle(t htmlTag, st style, pal *palette) style {
	switch t.name {
	case "b", "strong", "th":
		st.attr |= cell.AttrBold
	case "i", "em", "cite", "dfn", "var", "q":
		st.attr |= cell.AttrItalic
	case "u", "ins":
		st.attr |= cell.AttrUnderline
	case "s", "del", "strike":
		st.attr |= cell.AttrStrikethrough
		if st.fg == pal.fg {
			st.fg = pal.muted
		}
	case "code", "kbd", "samp", "tt":
		st.bg, st.fg = pal.codeBg, pal.accent2
	case "mark":
		st.bg, st.fg = pal.warning, pal.bg
	case "small", "rt", "rp":
		if st.fg == pal.fg {
			st.fg = pal.muted
		}
	case "a":
		if href := t.attr("href"); href != "" {
			st.link, st.fg, st.attr = href, pal.accent2, st.attr|cell.AttrUnderline
		}
	}
	return st
}

// scriptText writes text as Unicode subscript or superscript characters,
// as <sub> and <sup> show it. Text that has no such characters stays as it
// is, in the quiet color, and reports false.
func scriptText(text, name string) (string, bool) {
	if name == "sup" {
		return mathtext.Superscript(text)
	}
	return mathtext.Subscript(text)
}

// htmlScript is the innermost "sub" or "sup" of names, or "".
func htmlScript(names func(yield func(string) bool)) string {
	script := ""
	for name := range names {
		if name == "sub" || name == "sup" {
			script = name
		}
	}
	return script
}

// htmlStyles are the inline elements open in a run of inline nodes.
type htmlStyles struct {
	open []htmlOpen
}

type htmlOpen struct {
	name string
	st   style
}

func (h *htmlStyles) script() string {
	return htmlScript(func(yield func(string) bool) {
		for _, o := range h.open {
			if !yield(o.name) {
				return
			}
		}
	})
}

// scripted shows a text node inside <sub> or <sup>. It reports false for
// a node that shows as usual.
func (in *inliner) scripted(n *mdsyntax.Node, tags *htmlStyles, st style) bool {
	script := tags.script()
	if script == "" || n.Kind != mdsyntax.Text || in.c.src[n.Start:n.End] != n.Literal || in.c.revealed(n.Start, n.End) {
		return false
	}
	if text, ok := scriptText(n.Literal, script); ok {
		in.literal(text, n.Start, n.End, st)
		return true
	}
	if st.fg == in.c.pal.fg {
		st.fg = in.c.pal.muted
	}
	in.node(n, st)
	return true
}

func (h *htmlStyles) style(base style) style {
	if len(h.open) == 0 {
		return base
	}
	return h.open[len(h.open)-1].st
}

func (h *htmlStyles) push(t htmlTag, base style, pal *palette) {
	h.open = append(h.open, htmlOpen{t.name, htmlStyle(t, h.style(base), pal)})
}

// pop closes the innermost element named name and those inside it.
func (h *htmlStyles) pop(name string) {
	for i, o := range slices.Backward(h.open) {
		if o.name == name {
			h.open = h.open[:i]
			return
		}
	}
}

// inlineHTML shows an inline HTML node of a paragraph. It reports false for
// a node that stays as written, and whether the node breaks the line.
func (in *inliner) inlineHTML(n *mdsyntax.Node, tags *htmlStyles, base style) (handled, broke bool) {
	c := in.c
	t, ok := parseHTMLTag(n.Literal)
	if !ok {
		return false, false
	}
	kind, known := htmlElements[t.name]
	if !t.comment && !known {
		return false, false
	}
	st := tags.style(base)
	if t.name == "img" && !t.end {
		// As a Markdown image, only a caret on it opens it.
		if c.active(n.Start, n.End-1) && c.caretLo == c.caretHi {
			in.source(n.Start, n.End, style{fg: c.pal.muted, bg: st.bg})
		} else {
			in.htmlImage(t, n.Start, n.End, st, c.width)
		}
		return true, false
	}
	if c.revealed(n.Start, n.End) {
		in.source(n.Start, n.End, style{fg: c.pal.muted, bg: st.bg})
	}
	switch {
	case t.comment || kind == htmlHidden:
	case t.name == "br":
		in.brk(n.End)
		return true, true
	case t.end:
		tags.pop(t.name)
	case !t.void && kind == htmlInline:
		tags.push(t, base, c.pal)
	}
	return true, false
}

// htmlImage shows an img element: its picture, or its description where
// the picture is remote or cannot be drawn.
func (in *inliner) htmlImage(t htmlTag, start, end int, st style, room int) {
	c := in.c
	dest := t.attr("src")
	if pic, loading := c.htmlPicture(t, start, end, room); pic != nil {
		g := vcell{width: uint8(min(pic.Cols, 255)), pic: pic, loading: loading, bg: st.bg, src: -1, end: -1}
		if !loading {
			g.link = st.link
			if g.link == "" {
				g.link, g.image = dest, true
			}
			if c.reader == nil {
				g.src, g.end = int32(c.rel(start)), int32(c.rel(end))
			}
		}
		in.items = append(in.items, item{c: g, rows: pic.Rows, base: pic.Rows - 1})
		return
	}
	pal := c.pal
	alt := st
	alt.attr |= cell.AttrItalic
	if alt.link == "" && dest != "" && !strings.HasPrefix(dest, "data:") {
		alt.link = dest
	}
	if alt.link != "" {
		alt.fg, alt.attr = pal.accent2, alt.attr|cell.AttrUnderline
	} else {
		alt.fg = pal.muted
	}
	label := t.attr("alt")
	if label == "" {
		label = "image"
		if dest != "" && !strings.HasPrefix(dest, "data:") {
			label = dest[strings.LastIndexAny(dest, "/\\")+1:]
		}
	}
	if pal.glyphs.image != "" {
		in.add(decor(nil, pal.glyphs.image+" ", style{fg: pal.accent2, bg: st.bg}))
		in.literal(label, start, end, alt)
		return
	}
	in.add(decor(nil, "[", style{fg: pal.muted, bg: st.bg}))
	in.literal(label, start, end, alt)
	in.add(decor(nil, "]", style{fg: pal.muted, bg: st.bg}))
}

// htmlPicture asks for the picture of an img element of source [start,
// end). It returns nil for an image that stays text: a remote one, which
// Crude never downloads, or one that cannot be drawn.
func (c *layoutCtx) htmlPicture(t htmlTag, start, end, room int) (*ui.Picture, bool) {
	dest := t.attr("src")
	if dest == "" || remoteImage(dest) {
		return nil, false
	}
	cols, rows, sized := htmlImageBox(t, max(1, room), min(maxImageRows, max(4, c.height*2/3)))
	r := pictureRequest{kind: kindImage, source: dest, maxCols: cols, maxRows: rows}
	if c.reader == nil {
		r.head, r.tail = start+1, len(c.src)-end+1
	}
	got := c.picture(r)
	switch {
	case got.picture != nil:
		return got.picture, false
	case !got.waiting():
		return nil, false
	case sized:
		// The author gave the size: reserve it, so the text below does
		// not move when the picture arrives.
		return ui.NewPicture(cols, rows, nil, nil), true
	}
	return waitingPicture(kindImage, dest, cols, rows), true
}

// remoteImage reports an image address on another computer.
func remoteImage(dest string) bool {
	scheme, _, ok := strings.Cut(dest, ":")
	if !ok || strings.ContainsAny(scheme, "/\\.") || len(scheme) == 1 {
		// A path, or a Windows drive letter.
		return strings.HasPrefix(dest, "//")
	}
	return !strings.EqualFold(scheme, "data") && !strings.EqualFold(scheme, "file")
}

// Cells of a CSS pixel size: a terminal cell is about 8 by 16 pixels.
const (
	htmlCellWidth  = 8
	htmlCellHeight = 16
)

// htmlImageBox converts the width and height of an img element to cells,
// within room columns and limit rows. sized reports that the author gave
// both.
func htmlImageBox(t htmlTag, room, limit int) (cols, rows int, sized bool) {
	cols, rows = room, limit
	w, wok := htmlLength(t.attr("width"), room*htmlCellWidth)
	h, hok := htmlLength(t.attr("height"), 0)
	if wok {
		cols = (w + htmlCellWidth - 1) / htmlCellWidth
	}
	if hok {
		rows = (h + htmlCellHeight - 1) / htmlCellHeight
	}
	cols, rows = max(1, min(cols, room, 255)), max(1, min(rows, maxImageRows))
	return cols, rows, wok && hok
}

// htmlLength reads a length in pixels, or a percentage of whole.
func htmlLength(v string, whole int) (int, bool) {
	v = strings.TrimSuffix(strings.TrimSpace(v), "px")
	if pct, ok := strings.CutSuffix(v, "%"); ok {
		n, err := strconv.ParseFloat(strings.TrimSpace(pct), 64)
		if err != nil || n <= 0 || whole <= 0 {
			return 0, false
		}
		return int(n * float64(whole) / 100), true
	}
	n, err := strconv.ParseFloat(v, 64)
	if err != nil || n <= 0 {
		return 0, false
	}
	return int(n), true
}
