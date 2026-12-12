package notebookview

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"crude/tui/rendering"
)

// HTML outputs as text. A worker parses the HTML of an output into blocks
// (paragraphs, headings, lists, preformatted text, tables, pictures and
// rules) that do not depend on the width; the UI goroutine lays the blocks
// out at the cell width. Scripts, styles, forms and embedded documents are
// dropped; nothing in the HTML runs or is fetched. Only a picture in a
// data: address shows.

// HTML limits.
const (
	// maxHTMLBytes is the largest HTML output that is parsed.
	maxHTMLBytes = 2 << 20
	// htmlInlineBytes is the largest HTML output that the UI goroutine
	// parses itself; larger outputs go to a worker.
	htmlInlineBytes = 16 << 10
	maxHTMLDepth    = 256
	maxHTMLBlocks   = 4000
	maxTableRows    = 500
	maxTableCols    = 64
	maxCellRunes    = 256
	maxCellSpan     = 64
	maxHTMLText     = 1 << 20
)

// htmlSpan is a run of inline text with one style.
type htmlSpan struct {
	text                       string
	bold, italic, code, strike bool
	href                       string
}

type htmlBlockKind uint8

const (
	blockPara htmlBlockKind = iota
	blockHeading
	blockPre
	blockTable
	blockImage
	blockRule
)

// htmlBlock is one block of an HTML document.
type htmlBlock struct {
	kind  htmlBlockKind
	level int // heading level, 1 to 6
	// indent is the columns before the block; hang is the columns of the
	// list marker and its space, before every row of the text.
	indent, hang int
	marker       string
	// list numbers the outermost list that holds the block; 0 is no list.
	list  int
	spans []htmlSpan
	text  string // preformatted text
	table *htmlTable
	image htmlImage
}

// htmlImage is a picture of an HTML output.
type htmlImage struct {
	mime, data, alt string
}

// htmlTable is a table as a grid: every row has cols cells.
type htmlTable struct {
	caption string
	// head is the count of header rows at the top.
	head       int
	rows       [][]htmlCell
	cols       int
	hiddenRows int
	hiddenCols int
}

type htmlCellKind uint8

const (
	gridText    htmlCellKind = iota
	gridSpanned              // covered by a cell to the left (colspan)
	gridBelow                // covered by a cell above (rowspan)
	gridNone                 // the row has no cell here
)

// htmlCell is one position of a table grid.
type htmlCell struct {
	kind   htmlCellKind
	text   string
	header bool
	span   int
}

// htmlDoc is a parsed HTML output.
type htmlDoc struct {
	blocks []htmlBlock
	// cut reports that the document had more blocks or text than the
	// limits keep.
	cut bool
}

// structured reports that the HTML shows more than one plain paragraph: a
// table, a heading, a list, preformatted text, a picture, several
// paragraphs or styled text. Only then does it take the place of a
// text/plain form of the same output.
func (d *htmlDoc) structured() bool {
	if d == nil {
		return false
	}
	if len(d.blocks) > 1 {
		return true
	}
	for _, b := range d.blocks {
		if b.kind != blockPara || b.marker != "" || b.indent > 0 {
			return true
		}
		for _, sp := range b.spans {
			if sp.bold || sp.italic || sp.code || sp.strike || sp.href != "" {
				return true
			}
		}
	}
	return false
}

// hasTable reports a table in the document.
func (d *htmlDoc) hasTable() bool {
	for _, b := range d.blocks {
		if b.kind == blockTable {
			return true
		}
	}
	return false
}

// htmlStyle is the inline style that the elements around a text give it.
type htmlStyle struct {
	bold, italic, code, strike bool
	href                       string
}

// htmlBuilder walks the parsed tree and collects blocks.
type htmlBuilder struct {
	doc    *htmlDoc
	spans  []htmlSpan
	indent int
	hang   int
	marker string
	lists  []htmlList
	list   int // the number of the outermost open list
	nlists int // outermost lists so far
	text   int // bytes of text kept
}

type htmlList struct {
	ordered bool
	next    int
}

// parseHTML reads an HTML fragment into blocks. It never fails: HTML that
// it cannot read gives fewer blocks.
func parseHTML(src string) (doc *htmlDoc) {
	doc = &htmlDoc{}
	if len(src) > maxHTMLBytes {
		doc.cut = true
		return doc
	}
	defer func() {
		if recover() != nil {
			doc = &htmlDoc{}
		}
	}()
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return doc
	}
	b := &htmlBuilder{doc: doc}
	b.walk(root, htmlStyle{}, 0)
	b.flush()
	return doc
}

func (b *htmlBuilder) full() bool {
	if len(b.doc.blocks) >= maxHTMLBlocks || b.text >= maxHTMLText {
		b.doc.cut = true
		return true
	}
	return false
}

func (b *htmlBuilder) walk(n *html.Node, st htmlStyle, depth int) {
	if depth > maxHTMLDepth || b.full() {
		return
	}
	switch n.Type {
	case html.TextNode:
		b.addText(n.Data, st)
	case html.DocumentNode:
		b.children(n, st, depth)
	case html.ElementNode:
		b.element(n, st, depth)
	}
}

func (b *htmlBuilder) children(n *html.Node, st htmlStyle, depth int) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		b.walk(c, st, depth+1)
	}
}

// addText adds text with HTML's white space rules: runs of white space
// are one space.
func (b *htmlBuilder) addText(text string, st htmlStyle) {
	collapsed := collapseSpace(text)
	if collapsed == "" {
		return
	}
	if collapsed[0] == ' ' && b.atLineStart() {
		collapsed = collapsed[1:]
	}
	if collapsed == "" {
		return
	}
	b.text += len(collapsed)
	if n := len(b.spans); n > 0 {
		last := &b.spans[n-1]
		if last.bold == st.bold && last.italic == st.italic && last.code == st.code && last.strike == st.strike &&
			last.href == st.href {
			last.text += collapsed
			return
		}
	}
	b.spans = append(b.spans, htmlSpan{text: collapsed, bold: st.bold, italic: st.italic, code: st.code,
		strike: st.strike, href: st.href})
}

// atLineStart reports that the current paragraph is empty or ends with a
// space or a line break.
func (b *htmlBuilder) atLineStart() bool {
	if len(b.spans) == 0 {
		return true
	}
	last := b.spans[len(b.spans)-1].text
	return last == "" || last[len(last)-1] == ' ' || last[len(last)-1] == '\n'
}

func collapseSpace(text string) string {
	var out strings.Builder
	space := false
	for _, r := range text {
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' {
			space = true
			continue
		}
		if space {
			out.WriteByte(' ')
			space = false
		}
		out.WriteRune(r)
	}
	if space {
		out.WriteByte(' ')
	}
	return out.String()
}

// flush ends the current paragraph.
func (b *htmlBuilder) flush() {
	spans := trimSpans(b.spans)
	b.spans = nil
	if len(spans) == 0 {
		return
	}
	b.add(htmlBlock{kind: blockPara, indent: b.indent, hang: b.hang, marker: b.marker, spans: spans})
}

// add appends a block. The list marker goes with the first block of an
// item only.
func (b *htmlBuilder) add(block htmlBlock) {
	if b.full() {
		return
	}
	if block.kind != blockPara {
		block.indent, block.hang = b.indent+b.hang, 0
		if b.marker != "" && block.kind != blockTable {
			block.indent, block.hang, block.marker = b.indent, b.hang, b.marker
		}
	}
	b.marker = ""
	block.list = b.list
	b.doc.blocks = append(b.doc.blocks, block)
}

// trimSpans removes the white space at the start and end of a paragraph
// and at its line breaks.
func trimSpans(spans []htmlSpan) []htmlSpan {
	for len(spans) > 0 {
		spans[0].text = strings.TrimLeft(spans[0].text, " ")
		if spans[0].text != "" {
			break
		}
		spans = spans[1:]
	}
	for len(spans) > 0 {
		n := len(spans) - 1
		spans[n].text = strings.TrimRight(spans[n].text, " \n")
		if spans[n].text != "" {
			break
		}
		spans = spans[:n]
	}
	for i := range spans {
		spans[i].text = strings.ReplaceAll(spans[i].text, " \n", "\n")
		spans[i].text = strings.ReplaceAll(spans[i].text, "\n ", "\n")
	}
	return spans
}

func attr(n *html.Node, key string) string {
	for _, a := range n.Attr {
		if a.Key == key {
			return a.Val
		}
	}
	return ""
}

// safeHref keeps a link to a web address or a mail address. Other links
// (scripts, anchors, relative paths) show as text.
func safeHref(href string) string {
	href = strings.TrimSpace(href)
	lower := strings.ToLower(href)
	if strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "mailto:") {
		return href
	}
	return ""
}

func (b *htmlBuilder) element(n *html.Node, st htmlStyle, depth int) {
	switch n.DataAtom {
	case atom.Head, atom.Script, atom.Style, atom.Title, atom.Meta, atom.Link, atom.Noscript, atom.Template,
		atom.Iframe, atom.Object, atom.Embed, atom.Canvas, atom.Video, atom.Audio, atom.Button, atom.Input,
		atom.Select, atom.Textarea, atom.Math, atom.Map, atom.Area, atom.Frame, atom.Frameset, atom.Applet:
		return
	case atom.Br:
		b.spans = append(b.spans, htmlSpan{text: "\n"})
		return
	case atom.Hr:
		b.flush()
		b.add(htmlBlock{kind: blockRule})
		return
	case atom.Img:
		b.image(attr(n, "src"), attr(n, "alt"))
		return
	case atom.Svg:
		var buf bytes.Buffer
		if html.Render(&buf, n) == nil && buf.Len() <= maxHTMLBytes {
			b.flush()
			b.add(htmlBlock{kind: blockImage, image: htmlImage{mime: mimeSVG, data: buf.String(), alt: "SVG image"}})
		}
		return
	case atom.Table:
		b.flush()
		if t := readTable(n); t != nil {
			b.add(htmlBlock{kind: blockTable, table: t})
		}
		return
	case atom.Pre:
		b.flush()
		text := strings.TrimSuffix(strings.TrimPrefix(rawText(n), "\n"), "\n")
		b.text += len(text)
		if text != "" {
			b.add(htmlBlock{kind: blockPre, text: text})
		}
		return
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		b.flush()
		b.children(n, htmlStyle{href: st.href}, depth)
		spans := trimSpans(b.spans)
		b.spans = nil
		if len(spans) > 0 {
			b.add(htmlBlock{kind: blockHeading, level: int(n.Data[1] - '0'), indent: b.indent, hang: b.hang,
				marker: b.marker, spans: spans})
		}
		return
	case atom.Ul, atom.Ol, atom.Menu:
		b.flush()
		start := 1
		if v, err := strconv.Atoi(attr(n, "start")); err == nil {
			start = v
		}
		savedIndent, savedHang := b.indent, b.hang
		if len(b.lists) > 0 {
			b.indent += b.hang
		} else {
			b.nlists++
			b.list = b.nlists
		}
		b.hang = 0
		b.lists = append(b.lists, htmlList{ordered: n.DataAtom == atom.Ol, next: start})
		b.children(n, st, depth)
		b.flush()
		b.lists = b.lists[:len(b.lists)-1]
		if len(b.lists) == 0 {
			b.list = 0
		}
		b.indent, b.hang = savedIndent, savedHang
		return
	case atom.Li:
		b.flush()
		marker := "•"
		if len(b.lists) > 0 {
			l := &b.lists[len(b.lists)-1]
			if l.ordered {
				marker = itoa(l.next) + "."
				l.next++
			} else if len(b.lists)%2 == 0 {
				marker = "◦"
			}
		}
		savedHang := b.hang
		b.marker = marker
		b.hang = rendering.VisibleWidth(marker) + 1
		b.children(n, st, depth)
		b.flush()
		b.marker, b.hang = "", savedHang
		return
	case atom.Blockquote, atom.Dd:
		b.flush()
		b.indent += 2
		b.children(n, st, depth)
		b.flush()
		b.indent -= 2
		return
	case atom.P, atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside,
		atom.Figure, atom.Figcaption, atom.Address, atom.Details, atom.Summary, atom.Center, atom.Dl, atom.Dt,
		atom.Form, atom.Fieldset, atom.Legend, atom.Caption, atom.Body, atom.Html, atom.Output:
		b.flush()
		b.children(n, st, depth)
		b.flush()
		return
	case atom.B, atom.Strong:
		st.bold = true
	case atom.I, atom.Em, atom.Cite, atom.Var, atom.Dfn:
		st.italic = true
	case atom.Code, atom.Kbd, atom.Samp, atom.Tt:
		st.code = true
	case atom.S, atom.Strike, atom.Del:
		st.strike = true
	case atom.A:
		if href := safeHref(attr(n, "href")); href != "" {
			st.href = href
		}
	case atom.Sup, atom.Sub:
		text := collapseSpace(textOf(n))
		table, mark := superscripts, "^"
		if n.DataAtom == atom.Sub {
			table, mark = subscripts, "_"
		}
		if s, ok := toScript(strings.TrimSpace(text), table); ok {
			b.addText(s, st)
		} else {
			b.addText(mark+scriptOperand(strings.TrimSpace(text)), st)
		}
		return
	}
	b.children(n, st, depth)
}

// image adds a picture. Only a data: address gives a picture; any other
// address shows the image's description.
func (b *htmlBuilder) image(src, alt string) {
	data, mime, ok := dataImage(strings.TrimSpace(src))
	img := htmlImage{alt: strings.TrimSpace(alt)}
	if ok {
		img.mime, img.data = mime, data
	}
	b.flush()
	b.add(htmlBlock{kind: blockImage, image: img})
}

// rawText is the text under n with its white space, for <pre>.
func rawText(n *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > maxHTMLDepth || out.Len() > maxHTMLText {
			return
		}
		switch {
		case n.Type == html.TextNode:
			out.WriteString(n.Data)
		case n.Type == html.ElementNode && n.DataAtom == atom.Br:
			out.WriteByte('\n')
		case n.Type == html.ElementNode && (n.DataAtom == atom.Script || n.DataAtom == atom.Style):
			return
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, depth+1)
		}
	}
	walk(n, 0)
	return out.String()
}

// textOf is the text under n, with block elements and line breaks as
// spaces.
func textOf(n *html.Node) string {
	var out strings.Builder
	var walk func(*html.Node, int)
	walk = func(n *html.Node, depth int) {
		if depth > maxHTMLDepth || out.Len() > maxHTMLText {
			return
		}
		if n.Type == html.TextNode {
			out.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode {
			switch n.DataAtom {
			case atom.Script, atom.Style, atom.Template, atom.Head:
				return
			case atom.Br, atom.P, atom.Div, atom.Li, atom.Tr, atom.Td, atom.Th:
				out.WriteByte(' ')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, depth+1)
		}
	}
	walk(n, 0)
	return out.String()
}

// tableRow is a row of a table as written: its cells and whether it is in
// the table head.
type tableRow struct {
	cells []tableCell
	head  bool
}

type tableCell struct {
	text             string
	header           bool
	colspan, rowspan int
}

// readTable reads a table into a grid. Cells that span columns or rows
// cover the grid positions beside or below them.
func readTable(n *html.Node) *htmlTable {
	t := &htmlTable{}
	var rows []tableRow
	hidden := 0
	addRow := func(tr *html.Node, head bool) {
		if len(rows) >= maxTableRows {
			hidden++
			return
		}
		row := tableRow{head: head}
		for c := tr.FirstChild; c != nil; c = c.NextSibling {
			if c.Type != html.ElementNode || c.DataAtom != atom.Td && c.DataAtom != atom.Th {
				continue
			}
			text := strings.TrimSpace(collapseSpace(textOf(c)))
			if utf8.RuneCountInString(text) > maxCellRunes {
				text = string([]rune(text)[:maxCellRunes-1]) + "…"
			}
			row.cells = append(row.cells, tableCell{text: text, header: c.DataAtom == atom.Th,
				colspan: spanAttr(c, "colspan"), rowspan: spanAttr(c, "rowspan")})
		}
		rows = append(rows, row)
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		switch c.DataAtom {
		case atom.Caption:
			t.caption = strings.TrimSpace(collapseSpace(textOf(c)))
		case atom.Thead, atom.Tbody, atom.Tfoot:
			for tr := c.FirstChild; tr != nil; tr = tr.NextSibling {
				if tr.Type == html.ElementNode && tr.DataAtom == atom.Tr {
					addRow(tr, c.DataAtom == atom.Thead)
				}
			}
		case atom.Tr:
			addRow(c, false)
		}
	}
	if len(rows) == 0 {
		return nil
	}
	t.hiddenRows = hidden
	// Header rows: the rows of <thead>, or else the rows at the top whose
	// cells are all <th>.
	for _, r := range rows {
		if !r.head {
			break
		}
		t.head++
	}
	if t.head == 0 {
		for _, r := range rows {
			all := len(r.cells) > 0
			for _, c := range r.cells {
				all = all && c.header
			}
			if !all {
				break
			}
			t.head++
		}
		if t.head == len(rows) {
			t.head = 0
		}
	}
	// Place the cells on the grid.
	var below []int // rows that a cell above still covers, by column
	extent := 0
	for _, r := range rows {
		var line []htmlCell
		set := func(col int, c htmlCell) {
			for len(line) <= col {
				line = append(line, htmlCell{kind: gridNone})
			}
			line[col] = c
		}
		for col := range below {
			if below[col] > 0 {
				below[col]--
				if col < maxTableCols {
					set(col, htmlCell{kind: gridBelow})
				}
			}
		}
		col := 0
		for _, c := range r.cells {
			for col < len(below) && col < len(line) && line[col].kind == gridBelow {
				col++
			}
			span := c.colspan
			extent = max(extent, col+span)
			if col < maxTableCols {
				set(col, htmlCell{kind: gridText, text: c.text, header: c.header, span: min(span, maxTableCols-col)})
			}
			for k := range span {
				at := col + k
				for len(below) <= at {
					below = append(below, 0)
				}
				below[at] = max(below[at], c.rowspan-1)
				if k > 0 && at < maxTableCols {
					set(at, htmlCell{kind: gridSpanned})
				}
			}
			col += span
		}
		t.cols = max(t.cols, len(line))
		t.rows = append(t.rows, line)
	}
	t.hiddenCols = max(0, extent-maxTableCols)
	for i, line := range t.rows {
		for len(line) < t.cols {
			line = append(line, htmlCell{kind: gridNone})
		}
		t.rows[i] = line
	}
	return t
}

// spanAttr reads colspan or rowspan: 1 to maxCellSpan, 1 when absent.
func spanAttr(n *html.Node, key string) int {
	v, err := strconv.Atoi(strings.TrimSpace(attr(n, key)))
	if err != nil || v < 1 {
		return 1
	}
	return min(v, maxCellSpan)
}
