package mdsyntax

import (
	"regexp"
	"slices"
	"strings"
)

// Options select the extensions to CommonMark. The zero value is plain
// CommonMark; Extended turns every extension on.
type Options struct {
	Tables, TaskLists, Strikethrough, Autolinks, Math, FrontMatter bool
	// SpacedPaths reads ![a](my image.png), which CommonMark leaves as text,
	// as an image or a link. See SpacedPath.
	SpacedPaths bool
	// Typst parses Typst markup, not Markdown. The other options do not
	// apply to it.
	Typst bool
	// Source reads the text as source code, not markup: every line is a
	// line of a code block, in blocks of up to sourceLines lines that end
	// after a blank line. The other options do not apply to it.
	Source bool
}

// TypstMarkup parses Typst markup.
var TypstMarkup = Options{Typst: true}

// SourceCode reads the text as source code.
var SourceCode = Options{Source: true}

// Extended has every extension on.
var Extended = Options{Tables: true, TaskLists: true, Strikethrough: true, Autolinks: true, Math: true, FrontMatter: true, SpacedPaths: true}

// Parse parses src. Spans are byte offsets into src.
func Parse(src string, options Options) *Node {
	if options.Typst || options.Source {
		f := ParseBlocks(src, 0, options, nil)
		doc := &Node{Kind: Document, Span: Span{0, len(src)}}
		for _, b := range f.Blocks {
			doc.append(b)
		}
		Inlines(src, doc, options, nil)
		return doc
	}
	p := newParser(src, options, nil)
	p.run(0, nil)
	p.inlines(p.doc)
	p.doc.Walk(func(n *Node) bool {
		n.state = nil
		n.parsed = true
		return true
	})
	return p.doc
}

func newParser(src string, options Options, refs Refs) *parser {
	if refs == nil {
		refs = Refs{}
	}
	p := &parser{src: src, options: options, refs: refs}
	doc := p.alloc(Node{Kind: Document, Span: Span{0, len(src)}})
	doc.state = &blockState{open: true}
	p.doc, p.tip, p.oldtip = doc, doc, doc
	p.lastMatched = doc
	return p
}

// run parses the lines from start. clean, when not nil, is called at the
// start of each later line where no block is open; it returns true to stop
// there. run returns the offset where it stopped.
func (p *parser) run(start int, clean func(int) bool) int {
	p.doc.Start = start
	for first := start; start < len(p.src) || start == first && first == len(p.src); {
		if start != first && p.tip == p.doc && clean != nil && clean(start) {
			break
		}
		end, next := lineEnd(p.src, start)
		p.incorporate(start, end)
		if next == start {
			break
		}
		start = next
	}
	for p.tip != nil {
		p.finalize(p.tip, p.lineNumber)
	}
	return min(start, len(p.src))
}

// lineEnd returns the end of the line that starts at start, without its
// ending, and the start of the next line.
func lineEnd(src string, start int) (end, next int) {
	for i := start; i < len(src); i++ {
		switch src[i] {
		case '\n':
			return i, i + 1
		case '\r':
			if i+1 < len(src) && src[i+1] == '\n' {
				return i, i + 2
			}
			return i, i + 1
		}
	}
	return len(src), len(src)
}

// maxNesting is the most blocks that contain one another.
// What is nested deeper is text. Readers of the tree call themselves for each
// level, and a line of a million ">" overflowed the stack, which ends the
// program.
const maxNesting = 10000

// blockState is parser bookkeeping for an open block.
type blockState struct {
	open                  bool
	depth                 int // blocks around this one
	startLine, endLine    int
	fenceLength, fenceCol int
	htmlType              int
	markerOffset, padding int
	listPrefix            int // columns to continue a root-to-item chain of lists only
	// lines collects a paragraph's lines before inline parsing.
	lines []Line
}

type parser struct {
	nodes   []Node
	slab    int // size of the last slab; slabs grow from 16 to 128 nodes
	src     string
	options Options
	refs    Refs

	doc, tip, oldtip, lastMatched *Node

	lineNumber           int
	line                 string // current line without ending
	lineStart            int    // its offset in src
	offset, column       int
	nextNonspace         int
	nextNonspaceColumn   int
	indent               int
	indented, blank      bool
	partiallyConsumedTab bool
	allClosed            bool
	lastLineLength       int
	prevLineEnd          int
	// opened marks a line used up by the block it opened: a fence, $$,
	// front matter or a table's delimiter row.
	opened bool
	// firstNonspace is the line's first byte that is not a space or tab;
	// tabIndent marks a tab before it.
	firstNonspace int
	tabIndent     bool
}

// alloc returns a node from a slab, which costs far less than one
// allocation for each node. A short message needs only a few nodes, so the
// first slab is small and each later one doubles.
func (p *parser) alloc(n Node) *Node {
	if len(p.nodes) == 0 {
		p.slab = min(max(2*p.slab, 16), 128)
		p.nodes = make([]Node, p.slab)
	}
	x := &p.nodes[0]
	p.nodes = p.nodes[1:]
	*x = n
	return x
}

func (n *Node) st() *blockState { return n.state }

func (p *parser) incorporate(start, end int) {
	if p.lineNumber > 0 {
		p.prevLineEnd = p.lineStart + len(p.line)
	}
	p.lineNumber++
	p.line = p.src[start:end]
	p.lineStart = start
	p.opened = false
	first, tabs := 0, false
	for first < len(p.line) && (p.line[first] == ' ' || p.line[first] == '\t') {
		tabs = tabs || p.line[first] == '\t'
		first++
	}
	p.firstNonspace, p.tabIndent = first, tabs
	p.offset, p.column = 0, 0
	p.blank, p.partiallyConsumedTab = false, false

	allMatched := true
	container := p.doc
	p.oldtip = p.tip
	// If spaces alone continue every enclosing item, the whole prefix is
	// matched. Blank lines, tabs, outdents and quotes still use the ordinary
	// container walk. The tip's parent is always on the current open path.
	if item := p.tip.Parent; item != nil && item.Kind == ListItem && !tabs && first < len(p.line) {
		if prefix := item.st().listPrefix; prefix > 0 && first >= prefix {
			container = item
			p.offset, p.column = prefix, prefix
		}
	}
	for {
		last := lastChild(container)
		if last == nil || !last.st().open {
			break
		}
		container = last
		p.findNextNonspace()
		switch p.continues(container) {
		case 0:
		case 1:
			allMatched = false
			container = container.Parent
		case 2:
			p.lastLineLength = len(p.line)
			return
		}
		if !allMatched {
			break
		}
	}
	p.allClosed = container == p.oldtip
	p.lastMatched = container

	matchedLeaf := container.Kind != Paragraph && acceptsLines(container.Kind)
	for !matchedLeaf {
		p.findNextNonspace()
		if container.st().depth >= maxNesting {
			p.advanceNextNonspace()
			break
		}
		if !p.indented && !maybeSpecial(p.line, p.nextNonspace) {
			p.advanceNextNonspace()
			break
		}
		res := 0
		for _, start := range blockStarts {
			if res = start(p, container); res != 0 {
				break
			}
		}
		if res == 0 {
			p.advanceNextNonspace()
			break
		}
		container = p.tip
		if res == 2 {
			matchedLeaf = true
		}
	}

	if !p.allClosed && !p.blank && p.tip.Kind == Paragraph {
		// Lazy paragraph continuation.
		p.addLine()
	} else {
		p.closeUnmatched()
		t := container.Kind
		switch {
		case acceptsLines(t):
			if !p.opened {
				p.addLine()
			}
			if t == HTMLBlock && container.st().htmlType >= 1 && container.st().htmlType <= 5 &&
				htmlBlockEnd[container.st().htmlType].MatchString(p.line[p.offset:]) {
				p.lastLineLength = len(p.line)
				p.finalize(container, p.lineNumber)
			}
		case p.offset < len(p.line) && !p.blank:
			p.addChild(Paragraph, p.offset)
			p.advanceNextNonspace()
			p.addLine()
		}
	}
	p.lastLineLength = len(p.line)
}

func lastChild(n *Node) *Node {
	if len(n.Children) == 0 {
		return nil
	}
	return n.Children[len(n.Children)-1]
}

func acceptsLines(k Kind) bool {
	return k == Paragraph || k == CodeBlock || k == HTMLBlock || k == MathBlock || k == FrontMatter || k == Table
}

func canContain(parent, child Kind) bool {
	switch parent {
	case Document, BlockQuote, ListItem:
		return child != ListItem
	case List:
		return child == ListItem
	}
	return false
}

func (p *parser) findNextNonspace() {
	if p.offset <= p.firstNonspace && !p.tabIndent {
		// Only spaces lie before the line's first other character, so
		// deeply nested containers need no rescan.
		p.nextNonspace = p.firstNonspace
		p.nextNonspaceColumn = p.column + p.firstNonspace - p.offset
		p.blank = p.firstNonspace == len(p.line)
		p.indent = p.nextNonspaceColumn - p.column
		p.indented = p.indent >= 4
		return
	}
	i, cols := p.offset, p.column
scan:
	for ; i < len(p.line); i++ {
		switch p.line[i] {
		case ' ':
			cols++
		case '\t':
			cols += 4 - cols%4
		default:
			break scan
		}
	}
	p.blank = i == len(p.line)
	p.nextNonspace, p.nextNonspaceColumn = i, cols
	p.indent = cols - p.column
	p.indented = p.indent >= 4
}

func (p *parser) advanceNextNonspace() {
	p.offset, p.column = p.nextNonspace, p.nextNonspaceColumn
	p.partiallyConsumedTab = false
}

// advanceOffset moves count bytes, or count columns when columns is true.
func (p *parser) advanceOffset(count int, columns bool) {
	for count > 0 && p.offset < len(p.line) {
		c := p.line[p.offset]
		if c == '\t' {
			charsToTab := 4 - p.column%4
			if columns {
				p.partiallyConsumedTab = charsToTab > count
				use := min(charsToTab, count)
				p.column += use
				if !p.partiallyConsumedTab {
					p.offset++
				}
				count -= use
			} else {
				p.partiallyConsumedTab = false
				p.column += charsToTab
				p.offset++
				count--
			}
		} else {
			p.partiallyConsumedTab = false
			p.offset++
			p.column++
			count--
		}
	}
}

func (p *parser) abs(offset int) int { return p.lineStart + offset }

// addLine adds the rest of the current line to the tip.
func (p *parser) addLine() {
	pad := 0
	if p.partiallyConsumedTab {
		p.offset++ // skip the tab
		pad = 4 - p.column%4
	}
	line := Line{Span: Span{p.abs(p.offset), p.abs(len(p.line))}, Pad: pad}
	p.tip.st().lines = append(p.tip.st().lines, line)
}

func (p *parser) addChild(kind Kind, offset int) *Node {
	for !canContain(p.tip.Kind, kind) {
		p.finalize(p.tip, p.lineNumber-1)
	}
	n := p.alloc(Node{Kind: kind, Span: Span{p.abs(offset), p.abs(offset)}})
	n.state = &blockState{open: true, startLine: p.lineNumber, depth: p.tip.st().depth + 1}
	p.tip.append(n)
	p.tip = n
	return n
}

func (p *parser) closeUnmatched() {
	if p.allClosed {
		return
	}
	for p.oldtip != p.lastMatched {
		parent := p.oldtip.Parent
		p.finalize(p.oldtip, p.lineNumber-1)
		p.oldtip = parent
	}
	p.allClosed = true
}

// continues reports whether an open block continues on this line:
// 0 matched, 1 not matched, 2 the line was consumed (a closing fence).
func (p *parser) continues(n *Node) int {
	switch n.Kind {
	case Document:
		return 0
	case BlockQuote:
		if !p.indented && peek(p.line, p.nextNonspace) == '>' {
			p.advanceNextNonspace()
			p.advanceOffset(1, false)
			if c := peek(p.line, p.offset); c == ' ' || c == '\t' {
				p.advanceOffset(1, true)
			}
			return 0
		}
		return 1
	case ListItem:
		st := n.st()
		if p.blank {
			if len(n.Children) == 0 {
				return 1 // a blank item ends at its first blank line
			}
			p.advanceNextNonspace()
		} else if p.indent >= st.markerOffset+st.padding {
			p.advanceOffset(st.markerOffset+st.padding, true)
		} else {
			return 1
		}
		return 0
	case List:
		return 0
	case Heading, ThematicBreak, LinkDefinition:
		return 1
	case CodeBlock:
		st := n.st()
		if n.Fenced {
			rest := p.line[p.nextNonspace:]
			if p.indent <= 3 && len(rest) > 0 && rest[0] == n.Fence {
				run := countRun(rest, n.Fence)
				if run >= st.fenceLength && strings.Trim(rest[run:], " \t") == "" {
					n.Closer = Span{p.abs(p.nextNonspace), p.abs(p.nextNonspace + run)}
					p.lastLineLength = len(p.line)
					p.finalize(n, p.lineNumber)
					return 2
				}
			}
			for i := st.fenceCol; i > 0 && (peek(p.line, p.offset) == ' ' || peek(p.line, p.offset) == '\t'); i-- {
				p.advanceOffset(1, true)
			}
			return 0
		}
		if p.indent >= 4 {
			p.advanceOffset(4, true)
		} else if p.blank {
			p.advanceNextNonspace()
		} else {
			return 1
		}
		return 0
	case MathBlock, FrontMatter:
		rest := strings.TrimRight(p.line[p.nextNonspace:], " \t")
		closing := strings.HasSuffix(rest, "$$") && !strings.HasSuffix(rest, "\\$$")
		if n.Kind == MathBlock && p.src[n.Marker.Start:n.Marker.End] == `\[` {
			closing = rest == `\]`
		}
		if n.Kind == FrontMatter {
			closing = p.offset == 0 && (rest == "---" || rest == "...") && p.indent == 0
		}
		if p.indent <= 3 && closing {
			closer := p.nextNonspace + len(rest)
			if n.Kind == MathBlock {
				if len(rest) > 2 {
					// Text before the closing $$ is the last line.
					n.st().lines = append(n.st().lines, Line{Span: Span{p.abs(p.offset), p.abs(closer - 2)}})
				}
				n.Closer = Span{p.abs(closer - 2), p.abs(closer)}
			} else {
				n.Closer = Span{p.abs(p.nextNonspace), p.abs(closer)}
			}
			p.lastLineLength = len(p.line)
			p.finalize(n, p.lineNumber)
			return 2
		}
		return 0
	case HTMLBlock:
		if p.blank && (n.st().htmlType == 6 || n.st().htmlType == 7) {
			return 1
		}
		return 0
	case Paragraph:
		if p.blank {
			return 1
		}
		return 0
	case Table:
		if p.blank || p.startsBlock() {
			return 1
		}
		return 0
	}
	return 1
}

// startsBlock reports whether the rest of the line would start another block
// that ends a table.
func (p *parser) startsBlock() bool {
	if p.indented {
		return false
	}
	rest := p.line[p.nextNonspace:]
	switch {
	case strings.HasPrefix(rest, ">"):
		return true
	case atxLen(rest) > 0, isThematicBreak(rest), fenceLen(rest) > 0:
		return true
	}
	if !strings.HasPrefix(rest, "<") {
		return false
	}
	for t := 1; t <= 6; t++ {
		if htmlBlockStart[t].MatchString(rest) {
			return true
		}
	}
	return false
}

func peek(s string, i int) byte {
	if i < len(s) {
		return s[i]
	}
	return 0
}

func countRun(s string, c byte) int {
	n := 0
	for n < len(s) && s[n] == c {
		n++
	}
	return n
}

func maybeSpecial(line string, i int) bool {
	if i >= len(line) {
		return false
	}
	switch line[i] {
	case '\\':
		return peek(line, i+1) == '['
	case '#', '`', '~', '*', '+', '_', '=', '<', '>', '-', '|', '$', ':':
		return true
	}
	return line[i] >= '0' && line[i] <= '9'
}

var (
	tagName       = `[A-Za-z][A-Za-z0-9-]*`
	attributeName = `[a-zA-Z_:][a-zA-Z0-9:._-]*`
	unquotedValue = "[^\"'=<>`\\x00-\\x20]+"
	singleQuoted  = `'[^']*'`
	doubleQuoted  = `"[^"]*"`
	attrValue     = `(?:` + unquotedValue + `|` + singleQuoted + `|` + doubleQuoted + `)`
	attrValueSpec = `(?:` + `\s*=` + `\s*` + attrValue + `)`
	attribute     = `(?:` + `\s+` + attributeName + attrValueSpec + `?)`
	openTag       = `<` + tagName + attribute + `*` + `\s*/?>`
	closeTag      = `</` + tagName + `\s*[>]`

	htmlBlockStart = [...]*regexp.Regexp{
		nil,
		regexp.MustCompile(`(?i)^<(?:script|pre|textarea|style)(?:\s|>|$)`),
		regexp.MustCompile(`^<!--`),
		regexp.MustCompile(`^<[?]`),
		regexp.MustCompile(`^<![A-Za-z]`),
		regexp.MustCompile(`^<!\[CDATA\[`),
		regexp.MustCompile(`(?i)^<[/]?(?:address|article|aside|base|basefont|blockquote|body|caption|center|col|colgroup|dd|details|dialog|dir|div|dl|dt|fieldset|figcaption|figure|footer|form|frame|frameset|h[123456]|head|header|hr|html|iframe|legend|li|link|main|menu|menuitem|nav|noframes|ol|optgroup|option|p|param|search|section|summary|table|tbody|td|tfoot|th|thead|title|tr|track|ul)(?:\s|[/]?[>]|$)`),
		regexp.MustCompile(`(?i)^(?:` + openTag + `|` + closeTag + `)\s*$`),
	}
	htmlBlockEnd = [...]*regexp.Regexp{
		nil,
		regexp.MustCompile(`(?i)</(?:script|pre|textarea|style)>`),
		regexp.MustCompile(`-->`),
		regexp.MustCompile(`\?>`),
		regexp.MustCompile(`>`),
		regexp.MustCompile(`\]\]>`),
	}
)

// atxLen returns the length of an ATX heading's # signs and the space after
// them, or 0.
func atxLen(s string) int {
	n := countRun(s, '#')
	if n == 0 || n > 6 {
		return 0
	}
	if n == len(s) {
		return n
	}
	if s[n] != ' ' && s[n] != '\t' {
		return 0
	}
	for n < len(s) && (s[n] == ' ' || s[n] == '\t') {
		n++
	}
	return n
}

// fenceLen returns the length of a code fence's backticks or tildes, or 0.
func fenceLen(s string) int {
	if s == "" || s[0] != '`' && s[0] != '~' {
		return 0
	}
	if n := countRun(s, s[0]); n >= 3 {
		return n
	}
	return 0
}

func isThematicBreak(s string) bool {
	if s == "" || s[0] != '*' && s[0] != '_' && s[0] != '-' {
		return false
	}
	n := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case s[0]:
			n++
		case ' ', '\t':
		default:
			return false
		}
	}
	return n >= 3
}

func isSetextLine(s string) bool {
	if s == "" || s[0] != '=' && s[0] != '-' {
		return false
	}
	n := countRun(s, s[0])
	return strings.Trim(s[n:], " \t") == ""
}

type blockStart func(*parser, *Node) int

// blockStarts try to open a block on the current line: 0 no match, 1 a
// container started, 2 a leaf started.
var blockStarts = []blockStart{
	startFrontMatter,
	startBlockQuote,
	startATXHeading,
	startFence,
	startMath,
	startHTML,
	startSetext,
	startTable,
	startThematicBreak,
	startListItem,
	startIndentedCode,
}

func startFrontMatter(p *parser, container *Node) int {
	if !p.options.FrontMatter || p.lineStart != 0 || container != p.doc || strings.TrimRight(p.line, " \t") != "---" {
		return 0
	}
	if !frontMatterCloses(p.src[len(p.line):]) {
		return 0
	}
	p.closeUnmatched()
	n := p.addChild(FrontMatter, 0)
	n.Marker = Span{p.abs(0), p.abs(3)}
	p.advanceOffset(len(p.line), false)
	p.opened = true
	return 2
}

// frontMatterCloses looks for the --- or ... line that ends front matter
// within its first megabyte.
func frontMatterCloses(rest string) bool {
	rest = rest[:min(len(rest), 1<<20)]
	for len(rest) > 0 {
		_, next := lineEnd(rest, 0)
		rest = rest[next:]
		end, _ := lineEnd(rest, 0)
		if line := strings.TrimRight(rest[:end], " \t"); line == "---" || line == "..." {
			return true
		}
	}
	return false
}

func startBlockQuote(p *parser, _ *Node) int {
	if p.indented || peek(p.line, p.nextNonspace) != '>' {
		return 0
	}
	p.advanceNextNonspace()
	start := p.offset
	p.advanceOffset(1, false)
	if c := peek(p.line, p.offset); c == ' ' || c == '\t' {
		p.advanceOffset(1, true)
	}
	p.closeUnmatched()
	n := p.addChild(BlockQuote, start)
	n.Marker = Span{p.abs(start), p.abs(start + 1)}
	return 1
}

func startATXHeading(p *parser, _ *Node) int {
	if p.indented {
		return 0
	}
	rest := p.line[p.nextNonspace:]
	k := atxLen(rest)
	if k == 0 {
		return 0
	}
	m := rest[:k]
	p.advanceNextNonspace()
	start := p.offset
	p.advanceOffset(len(m), false)
	p.closeUnmatched()
	n := p.addChild(Heading, start)
	level := countRun(m, '#')
	n.Level = level
	n.Marker = Span{p.abs(start), p.abs(start + level)}
	// Remove the optional closing sequence.
	text := p.line[p.offset:]
	end := len(strings.TrimRight(text, " \t"))
	content := text[:end]
	closeStart := end
	for closeStart > 0 && content[closeStart-1] == '#' {
		closeStart--
	}
	if closeStart < end && (closeStart == 0 || content[closeStart-1] == ' ' || content[closeStart-1] == '\t') {
		n.Closer = Span{p.abs(p.offset + closeStart), p.abs(p.offset + end)}
		end = len(strings.TrimRight(content[:closeStart], " \t"))
	}
	lead := len(content[:end]) - len(strings.TrimLeft(content[:end], " \t"))
	n.st().lines = []Line{{Span: Span{p.abs(p.offset + lead), p.abs(p.offset + max(end, lead))}}}
	p.advanceOffset(len(p.line)-p.offset, false)
	return 2
}

func startFence(p *parser, _ *Node) int {
	if p.indented {
		return 0
	}
	rest := p.line[p.nextNonspace:]
	k := fenceLen(rest)
	if k == 0 {
		return 0
	}
	m := rest[:k]
	info := strings.TrimSpace(rest[len(m):])
	if m[0] == '`' && strings.IndexByte(info, '`') >= 0 {
		return 0
	}
	p.closeUnmatched()
	n := p.addChild(CodeBlock, p.nextNonspace)
	n.Fenced, n.Fence = true, m[0]
	n.st().fenceLength = len(m)
	n.st().fenceCol = p.indent
	n.Marker = Span{p.abs(p.nextNonspace), p.abs(p.nextNonspace + len(m))}
	if info != "" {
		lead := len(rest[len(m):]) - len(strings.TrimLeft(rest[len(m):], " \t"))
		s := p.abs(p.nextNonspace + len(m) + lead)
		n.Info = Span{s, s + len(info)}
	}
	p.advanceNextNonspace()
	p.advanceOffset(len(p.line)-p.offset, false)
	p.opened = true
	return 2
}

func startMath(p *parser, _ *Node) int {
	if !p.options.Math || p.indented {
		return 0
	}
	rest := strings.TrimRight(p.line[p.nextNonspace:], " \t")
	// A standalone MathJax opener owns its lines before Setext headings,
	// lists and the other Markdown block rules see them. Same-line MathJax
	// expressions remain the inline parser's responsibility.
	if rest != `\[` && !strings.HasPrefix(rest, "$$") {
		return 0
	}
	if k := strings.Index(rest[2:], "$$"); k >= 0 && k+4 != len(rest) {
		// $$a$$ followed by text is inline math in a paragraph.
		return 0
	}
	p.closeUnmatched()
	n := p.addChild(MathBlock, p.nextNonspace)
	n.Marker = Span{p.abs(p.nextNonspace), p.abs(p.nextNonspace + 2)}
	if len(rest) > 4 && strings.HasSuffix(rest, "$$") {
		// One line: $$ x $$.
		n.st().lines = []Line{{Span: Span{p.abs(p.nextNonspace + 2), p.abs(p.nextNonspace + len(rest) - 2)}}}
		n.Closer = Span{p.abs(p.nextNonspace + len(rest) - 2), p.abs(p.nextNonspace + len(rest))}
		p.advanceOffset(len(p.line)-p.offset, false)
		p.finalize(n, p.lineNumber)
		p.opened = true
		return 2
	}
	if len(rest) > 2 {
		n.st().lines = []Line{{Span: Span{p.abs(p.nextNonspace + 2), p.abs(p.nextNonspace + len(rest))}}}
	}
	p.advanceNextNonspace()
	p.advanceOffset(len(p.line)-p.offset, false)
	p.opened = true
	return 2
}

func startHTML(p *parser, container *Node) int {
	if p.indented || peek(p.line, p.nextNonspace) != '<' {
		return 0
	}
	rest := p.line[p.nextNonspace:]
	for t := 1; t <= 7; t++ {
		if htmlBlockStart[t].MatchString(rest) && (t < 7 || container.Kind != Paragraph && (p.allClosed || p.blank || p.tip.Kind != Paragraph)) {
			p.closeUnmatched()
			// Keep the leading spaces: they are part of the HTML.
			n := p.addChild(HTMLBlock, p.offset)
			n.st().htmlType = t
			return 2
		}
	}
	return 0
}

func startSetext(p *parser, container *Node) int {
	if p.indented || container.Kind != Paragraph {
		return 0
	}
	rest := p.line[p.nextNonspace:]
	if !isSetextLine(rest) {
		return 0
	}
	p.closeUnmatched()
	// Link reference definitions at the start are not heading text.
	p.resolveDefinitions(container)
	if len(container.st().lines) == 0 {
		return 0
	}
	container.Kind = Heading
	container.Setext = true
	container.Level = 1
	if rest[0] == '-' {
		container.Level = 2
	}
	container.Closer = Span{p.abs(p.nextNonspace), p.abs(p.nextNonspace + len(strings.TrimRight(rest, " \t")))}
	p.advanceOffset(len(p.line)-p.offset, false)
	return 2
}

func startThematicBreak(p *parser, _ *Node) int {
	if p.indented || !isThematicBreak(p.line[p.nextNonspace:]) {
		return 0
	}
	p.closeUnmatched()
	n := p.addChild(ThematicBreak, p.nextNonspace)
	n.Marker = Span{p.abs(p.nextNonspace), p.abs(len(strings.TrimRight(p.line, " \t")))}
	p.advanceOffset(len(p.line)-p.offset, false)
	return 2
}

func startIndentedCode(p *parser, _ *Node) int {
	if !p.indented || p.tip.Kind == Paragraph || p.blank {
		return 0
	}
	p.advanceOffset(4, true)
	p.closeUnmatched()
	p.addChild(CodeBlock, p.offset)
	return 2
}

func startListItem(p *parser, container *Node) int {
	if p.indented && container.Kind != List {
		return 0
	}
	if p.indent >= 4 {
		return 0
	}
	rest := p.line[p.nextNonspace:]
	var ordered bool
	var number int
	var delim byte
	var markerLen int
	switch {
	case len(rest) > 0 && (rest[0] == '*' || rest[0] == '+' || rest[0] == '-'):
		delim, markerLen = rest[0], 1
	default:
		digits := 0
		for digits < len(rest) && digits < 10 && rest[digits] >= '0' && rest[digits] <= '9' {
			number = number*10 + int(rest[digits]-'0')
			digits++
		}
		if digits == 0 || digits > 9 || digits >= len(rest) || rest[digits] != '.' && rest[digits] != ')' ||
			container.Kind == Paragraph && rest[:digits] != "1" {
			return 0
		}
		ordered, delim, markerLen = true, rest[digits], digits+1
	}
	after := peek(rest, markerLen)
	if after != 0 && after != ' ' && after != '\t' {
		return 0
	}
	if container.Kind == Paragraph && strings.Trim(rest[markerLen:], " \t") == "" {
		return 0
	}
	p.advanceNextNonspace()
	markerStart := p.offset
	markerOffset := p.indent
	p.advanceOffset(markerLen, true)
	spacesStartCol, spacesStartOffset := p.column, p.offset
	for p.column-spacesStartCol < 5 && (peek(p.line, p.offset) == ' ' || peek(p.line, p.offset) == '\t') {
		p.advanceOffset(1, true)
	}
	blankItem := p.offset >= len(p.line)
	spacesAfter := p.column - spacesStartCol
	padding := markerLen + spacesAfter
	if spacesAfter >= 5 || spacesAfter < 1 || blankItem {
		padding = markerLen + 1
		p.column, p.offset = spacesStartCol, spacesStartOffset
		if c := peek(p.line, p.offset); c == ' ' || c == '\t' {
			p.advanceOffset(1, true)
		}
	}
	p.closeUnmatched()
	if container.Kind != List || container.Ordered != ordered || container.Delimiter != delim {
		list := p.addChild(List, markerStart)
		list.Ordered, list.Number, list.Delimiter, list.Tight = ordered, number, delim, true
	}
	item := p.addChild(ListItem, markerStart)
	item.Marker = Span{p.abs(markerStart), p.abs(markerStart + markerLen)}
	item.Ordered, item.Number, item.Delimiter = ordered, number, delim
	item.st().markerOffset, item.st().padding = markerOffset, padding
	parent := item.Parent.Parent
	if parent == p.doc {
		item.st().listPrefix = markerOffset + padding
	} else if parent.Kind == ListItem && parent.st().listPrefix > 0 {
		item.st().listPrefix = parent.st().listPrefix + markerOffset + padding
	}
	if p.options.TaskLists {
		p.taskBox(item)
	}
	return 1
}

// taskBox recognizes [ ], [x] or [X] and a space at the start of an item.
func (p *parser) taskBox(item *Node) {
	rest := p.line[p.offset:]
	if len(rest) < 4 || rest[0] != '[' || rest[2] != ']' || rest[3] != ' ' && rest[3] != '\t' {
		return
	}
	switch rest[1] {
	case ' ':
		item.Task = 1
	case 'x', 'X':
		item.Task = 2
	default:
		return
	}
	// A newly continued task has a box and its separator but no body yet.
	item.TaskBox = Span{p.abs(p.offset), p.abs(p.offset + 3)}
	p.advanceOffset(4, false)
}

// startTable turns the last line of an open paragraph into a table header
// when this line is a delimiter row with as many cells.
func startTable(p *parser, container *Node) int {
	if !p.options.Tables || p.indented || container.Kind != Paragraph {
		return 0
	}
	if !p.allClosed && p.tip != container {
		return 0
	}
	rest := strings.TrimRight(p.line[p.nextNonspace:], " \t")
	aligns, ok := delimiterRow(rest)
	if !ok {
		return 0
	}
	p.resolveDefinitions(container)
	lines := container.st().lines
	if len(lines) == 0 {
		return 0
	}
	header := lines[len(lines)-1]
	if len(TableCellSpans(p.src[header.Start:header.End])) != len(aligns) {
		return 0
	}
	p.closeUnmatched()
	parent := container.Parent
	table := p.alloc(Node{Kind: Table, Span: Span{header.Start, header.Start}, Aligns: aligns})
	table.state = &blockState{open: true, startLine: p.lineNumber - 1, lines: []Line{header}, depth: container.st().depth}
	table.Marker = Span{p.abs(p.nextNonspace), p.abs(p.nextNonspace + len(rest))}
	if len(lines) == 1 {
		// The paragraph was only the header row.
		parent.Children[len(parent.Children)-1] = table
	} else {
		container.st().lines = lines[:len(lines)-1]
		p.finalize(container, p.lineNumber-2)
		parent.Children = append(parent.Children, table)
	}
	table.Parent = parent
	p.tip = table
	p.advanceOffset(len(p.line)-p.offset, false)
	p.opened = true
	return 2
}

// delimiterRow parses |:--|--:| into alignments.
func delimiterRow(s string) ([]Align, bool) {
	if !strings.ContainsAny(s, "-") || strings.Trim(s, "|:- \t") != "" {
		return nil, false
	}
	cells := TableCellSpans(s)
	if len(cells) == 0 {
		return nil, false
	}
	aligns := make([]Align, len(cells))
	for i, cell := range cells {
		c := strings.TrimSpace(s[cell.Start:cell.End])
		if c == "" || strings.Trim(c, ":-") != "" || !strings.Contains(c, "-") {
			return nil, false
		}
		left, right := c[0] == ':', c[len(c)-1] == ':'
		if strings.Contains(strings.Trim(c, ":"), ":") {
			return nil, false
		}
		switch {
		case left && right:
			aligns[i] = AlignCenter
		case left:
			aligns[i] = AlignLeft
		case right:
			aligns[i] = AlignRight
		}
	}
	// A single column needs a pipe so that "---" stays a heading line.
	if len(cells) == 1 && !strings.Contains(s, "|") {
		return nil, false
	}
	return aligns, true
}

// TableCellSpans splits a table row into cell spans relative to s, honoring
// escaped pipes. The same spans drive rendering and structural edits.
func TableCellSpans(s string) []Span {
	start, end := 0, len(strings.TrimRight(s, " \t"))
	for start < end && (s[start] == ' ' || s[start] == '\t') {
		start++
	}
	if start < end && s[start] == '|' {
		start++
	}
	if end > start && s[end-1] == '|' && (end-2 < 0 || s[end-2] != '\\') {
		end--
	}
	var cells []Span
	cellStart := start
	for i := start; i < end; i++ {
		switch s[i] {
		case '\\':
			i++
		case '|':
			cells = append(cells, Span{cellStart, i})
			cellStart = i + 1
		}
	}
	cells = append(cells, Span{cellStart, end})
	if len(cells) == 1 && end <= start && !strings.Contains(s, "|") {
		return nil
	}
	return cells
}

func (p *parser) finalize(n *Node, line int) {
	st := n.st()
	if !st.open {
		return
	}
	above := n.Parent
	st.open = false
	st.endLine = line
	if line == p.lineNumber {
		n.End = p.lineStart + len(p.line)
	} else {
		n.End = p.prevLineEnd
	}
	n.End = max(n.End, n.Start)
	switch n.Kind {
	case Paragraph:
		p.resolveDefinitions(n)
		n.Lines = st.lines
		if len(st.lines) > 0 {
			n.Start = st.lines[0].Start
			n.End = st.lines[len(st.lines)-1].End
		}
		if len(st.lines) == 0 {
			removeChild(above, n)
		}
	case Heading:
		n.Lines = st.lines
		if n.Setext {
			if len(st.lines) > 0 {
				n.Start = st.lines[0].Start
			}
			n.End = n.Closer.End
		}
	case CodeBlock:
		lines := st.lines
		if n.Fenced {
			n.Lines = lines
		} else {
			for len(lines) > 0 && strings.Trim(p.src[lines[len(lines)-1].Start:lines[len(lines)-1].End], " \t") == "" {
				lines = lines[:len(lines)-1]
			}
			n.Lines = lines
			if len(lines) > 0 {
				n.End = lines[len(lines)-1].End
			}
		}
		var b strings.Builder
		for _, l := range n.Lines {
			b.WriteString(strings.Repeat(" ", l.Pad))
			b.WriteString(p.src[l.Start:l.End])
			b.WriteByte('\n')
		}
		n.Literal = b.String()
		if n.Fenced && n.Closer.End > 0 {
			n.End = n.Closer.End
		}
	case HTMLBlock, MathBlock, FrontMatter:
		n.Lines = st.lines
		if n.Closer.End > 0 {
			n.End = n.Closer.End
		} else if len(n.Lines) > 0 {
			n.End = n.Lines[len(n.Lines)-1].End
		}
		var parts []string
		for _, l := range n.Lines {
			parts = append(parts, strings.Repeat(" ", l.Pad)+p.src[l.Start:l.End])
		}
		n.Literal = strings.Join(parts, "\n")
	case Table:
		p.tableRows(n)
	case ListItem:
		if last := lastChild(n); last != nil {
			n.End = last.End
			st.endLine = last.st().endLine
		} else {
			n.End = n.Marker.End
			if n.TaskBox.End > 0 {
				n.End = n.TaskBox.End
			}
			// The blank after the marker is the insertion point for a new
			// item. Keep it in the item's span, but not the following newline.
			n.End, _ = lineEnd(p.src, n.End)
			st.endLine = st.startLine
		}
	case List:
		n.Tight = true
		for i, item := range n.Children {
			if i+1 < len(n.Children) && endsWithBlankLine(item, n.Children[i+1]) {
				n.Tight = false
			}
			for j, sub := range item.Children {
				var next *Node
				if j+1 < len(item.Children) {
					next = item.Children[j+1]
				} else if i+1 < len(n.Children) {
					next = n.Children[i+1]
				}
				if next != nil && endsWithBlankLine(sub, next) {
					n.Tight = false
				}
			}
		}
		if last := lastChild(n); last != nil {
			n.End = last.End
			st.endLine = last.st().endLine
		}
	case BlockQuote, Document:
		if last := lastChild(n); last != nil {
			n.End = max(n.End, last.End)
		}
	}
	p.tip = above
}

// endsWithBlankLine reports a blank line between a block and the next one.
func endsWithBlankLine(block, next *Node) bool {
	return block.st().endLine < next.st().startLine-1
}

// removeChild removes child, which is usually the last one.
func removeChild(parent, child *Node) {
	for i, c := range slices.Backward(parent.Children) {
		if c == child {
			parent.Children = append(parent.Children[:i], parent.Children[i+1:]...)
			return
		}
	}
}

// tableRows splits a table's lines into rows and cells.
func (p *parser) tableRows(t *Node) {
	lines := t.st().lines
	t.Start = lines[0].Start
	for _, line := range lines {
		text := p.src[line.Start:line.End]
		row := p.alloc(Node{Kind: TableRow, Span: line.Span})
		row.state = &blockState{}
		cells := TableCellSpans(text)
		for c := range t.Aligns {
			cell := p.alloc(Node{Kind: TableCell})
			cell.state = &blockState{}
			if c < len(cells) {
				s := cells[c]
				raw := text[s.Start:s.End]
				lead := len(raw) - len(strings.TrimLeft(raw, " \t"))
				trimmed := strings.TrimSpace(raw)
				if trimmed == "" {
					// An empty cell's content is after its first space,
					// where text typed into it belongs.
					lead = min(1, len(raw))
				}
				cell.Span = Span{line.Start + s.Start, line.Start + s.End}
				cell.Content = Span{line.Start + s.Start + lead, line.Start + s.Start + lead + len(trimmed)}
			} else {
				cell.Span = Span{line.End, line.End}
				cell.Content = cell.Span
			}
			cell.Lines = []Line{{Span: cell.Content}}
			row.append(cell)
		}
		t.append(row)
	}
	t.End = lines[len(lines)-1].End
	if len(lines) == 1 {
		t.End = max(t.End, t.Marker.End)
	}
}
