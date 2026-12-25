package mdsyntax

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Typst markup parses into the same nodes as Markdown, so the live view
// edits both the same way:
//
//	= Heading                   Heading, Level = number of = signs
//	- item, + item, 2. item     List of ListItem; Delimiter '-', '+' or '.'
//	/ Term: description         List of ListItem; Delimiter '/'
//	```lang … ```               CodeBlock, fenced with backticks
//	$ x $ on its own lines      MathBlock; Marker and Closer are the $ signs
//	#set …, #figure(…) lines    CodeExpr
//	// and /* */ comments       HTMLBlock
//	*strong*, _emphasis_        Strong, Emphasis
//	`raw`                       CodeSpan
//	$x$                         InlineMath; Level 2 for $ x $
//	#expr in a line             Embed; #link("…")[…] is a Link
//	https://…                   Autolink
//	<label>, @ref, comments     RawHTML
//	\ at a line end             HardBreak
//
// Where text is not valid markup, such as an unclosed $, it stays text.

// typstDepth bounds nested brackets.
const typstDepth = 64

// typstUnclosed is the end of brackets that do not close before the limit. A
// content block that holds one does not close either: it would read the same
// text again to the same end, and each level doubled the time.
const typstUnclosed = -2

type typstParser struct {
	p     parser
	src   string
	lists int // lists around the block that is read
}

// parseTypstBlocks is ParseBlocks for Typst markup. Whether a line start
// is clean depends only on the text before it, as the incremental tree
// needs: a line after a heading, a raw or math block, code or a comment is
// clean, and so is a line after blank lines, unless the block before is a
// list, which a later item joins even after blank lines. A line right
// after a paragraph line may continue the paragraph, so it is not clean.
func parseTypstBlocks(src string, start int, stop func(offset int) bool) *Fragment {
	t := &typstParser{p: parser{src: src}, src: src}
	f := &Fragment{Start: start, Clean: []int{start}, Refs: Refs{}, End: len(src)}
	pos := start
	var last *Node
	blank := false
	for pos < len(src) {
		ls, le := pos, lineEndOf(src, pos)
		_, at := indentOf(src, ls, le)
		if at == le {
			blank = true
			pos = nextLine(src, le)
			continue
		}
		if last != nil && last.Kind != List && (blank || last.Kind != Paragraph) {
			if stop != nil && stop(ls) {
				f.End = ls
				break
			}
			f.Clean = append(f.Clean, ls)
		}
		n, next := t.block(at, le, 0)
		f.Blocks = append(f.Blocks, n)
		last, blank = n, false
		pos = next
	}
	return f
}

// typstBlock is what a line starts.
type typstBlock uint8

const (
	typstParagraph typstBlock = iota
	typstHeading
	typstRaw
	typstMath
	typstCode
	typstComment
	typstBullet
	typstEnum
	typstTerm
)

// classify reports what the text at at, on the line that ends at le,
// starts. It reads only that line, so whether a line starts a block never
// depends on the text after it; a block that starts there may then run
// past the line, as an unclosed raw block runs to the end.
func (t *typstParser) classify(at, le int) typstBlock {
	src := t.src
	switch c := src[at]; c {
	case '=':
		j := at
		for j < le && src[j] == '=' {
			j++
		}
		if j == le || isSpace(src[j]) {
			return typstHeading
		}
	case '-', '+':
		if at+1 == le || isSpace(src[at+1]) {
			if c == '-' {
				return typstBullet
			}
			return typstEnum
		}
	case '/':
		if at+1 < le && (src[at+1] == '/' || src[at+1] == '*') {
			return typstComment
		}
		if at+1 == le || isSpace(src[at+1]) {
			return typstTerm
		}
	case '`':
		if strings.HasPrefix(src[at:le], "```") {
			return typstRaw
		}
	case '$':
		if at+1 == le || isSpace(src[at+1]) {
			return typstMath
		}
	case '#':
		if at+1 < le && exprStart(src[at+1]) {
			if typstStatement(src[at+1 : identEnd(src[:le], at+1)]) {
				return typstCode
			}
			// An expression that fills its line, or whose brackets close on a
			// later line, is a block; one with text after it on its line is
			// part of a paragraph.
			if end := exprEnd(src, at+1, le, 0); end < 0 || restBlank(src, end, le) {
				return typstCode
			}
		}
	default:
		if c >= '0' && c <= '9' {
			j := at
			for j < le && j-at < 9 && src[j] >= '0' && src[j] <= '9' {
				j++
			}
			if j < le && src[j] == '.' && (j+1 == le || isSpace(src[j+1])) {
				return typstEnum
			}
		}
	}
	return typstParagraph
}

// restBlank reports whether src[from:to] is blank, a label or a comment,
// which may follow a block on its last line.
func restBlank(src string, from, to int) bool {
	rest := strings.TrimSpace(src[from:to])
	rest = strings.TrimPrefix(rest, ";")
	rest = strings.TrimSpace(rest)
	if strings.HasPrefix(rest, "<") && strings.HasSuffix(rest, ">") && !strings.ContainsAny(rest[1:len(rest)-1], " <>") {
		return true
	}
	return rest == "" || strings.HasPrefix(rest, "//")
}

// block parses one block whose text starts at at, on the line that ends
// at le. Lines after the first belong to it only when indented at least min
// columns. It returns the block and the start of the line after it.
func (t *typstParser) block(at, le, min int) (*Node, int) {
	src := t.src
	kind := t.classify(at, le)
	switch kind {
	case typstHeading:
		j := at
		for j < le && src[j] == '=' {
			j++
		}
		cs, ce := j, le
		for cs < ce && isSpace(src[cs]) {
			cs++
		}
		for ce > cs && isSpace(src[ce-1]) {
			ce--
		}
		n := t.p.alloc(Node{Kind: Heading, Level: j - at, Span: Span{at, le}, Marker: Span{at, j}, Content: Span{cs, ce}})
		n.Lines = []Line{{Span: Span{cs, ce}}}
		return n, nextLine(src, le)
	case typstRaw:
		end := t.rawBlockEnd(at)
		return t.rawBlock(at, end), nextLine(src, end)
	case typstMath:
		end := len(src)
		if closer := typstMathEnd(t.src, at, len(t.src)); closer > 0 {
			end = lineEndOf(src, closer)
		}
		return t.mathBlock(at, end), nextLine(src, end)
	case typstCode:
		end := t.statementEnd(at + 1)
		n := t.p.alloc(Node{Kind: CodeExpr, Span: Span{at, end}, Marker: Span{at, at + 1}, Literal: src[at:end]})
		if j := identEnd(src, at+1); j > at+1 {
			n.Info = Span{at + 1, j}
		}
		n.Lines = spanLines(src, at, end)
		return n, nextLine(src, end)
	case typstComment:
		end := t.lineComments(at)
		if src[at+1] == '*' {
			end = len(src)
			if closer := commentEnd(src, at, len(src)); closer > 0 {
				end = lineEndOf(src, closer)
			}
		}
		n := t.p.alloc(Node{Kind: HTMLBlock, Span: Span{at, end}})
		n.Lines = spanLines(src, at, end)
		return n, nextLine(src, end)
	case typstBullet, typstEnum, typstTerm:
		if t.lists >= maxNesting {
			break // deeper markers are text
		}
		t.lists++
		defer func() { t.lists-- }()
		return t.list(at, min, kind)
	}
	return t.paragraph(at, le, min)
}

// paragraph parses lines of text up to a blank line, a line indented less
// than min or a line that starts another block.
func (t *typstParser) paragraph(at, le, min int) (*Node, int) {
	src := t.src
	n := t.p.alloc(Node{Kind: Paragraph})
	var span paragraphSpan
	pos := at
	for {
		n.Lines = append(n.Lines, Line{Span: Span{at, le}})
		span.line(src[at:le])
		pos = nextLine(src, le)
		if pos >= len(src) {
			break
		}
		le = lineEndOf(src, pos)
		indent, tx := indentOf(src, pos, le)
		if tx == le || indent < min || !span.math && span.ticks == 0 && t.classify(tx, le) != typstParagraph {
			break
		}
		at = tx
	}
	n.Span = Span{n.Lines[0].Start, n.Lines[len(n.Lines)-1].End}
	return n, pos
}

// A line beginning with + or - inside inline math is not a list. Carry
// open delimiters forward only, so later keystrokes cannot invalidate a
// clean incremental parse boundary before the edit.
type paragraphSpan struct {
	math  bool
	ticks int
}

func (s *paragraphSpan) line(line string) {
	for i := 0; i < len(line); {
		if s.math {
			end := mathCloser(line, i, len(line))
			if end < 0 {
				return
			}
			s.math = false
			i = end
			continue
		}
		if s.ticks != 0 {
			j := rawCloser(line, i, s.ticks)
			if j < 0 {
				return
			}
			i = j + s.ticks
			s.ticks = 0
			continue
		}
		k := strings.IndexAny(line[i:], "$`\\#/h")
		if k < 0 {
			return
		}
		i += k
		switch line[i] {
		case '\\':
			i += 2
		case '`':
			n := countRun(line[i:], '`')
			i += n
			if n != 2 {
				s.ticks = n
			}
		case '$':
			s.math = true
			i++
		case '#':
			i = max(i+1, exprEnd(line, i+1, len(line), 0))
		case 'h':
			in := typstInline{text: line}
			i = max(i+1, in.url(i, len(line)))
		case '/':
			if strings.HasPrefix(line[i:], "//") {
				return
			}
			if strings.HasPrefix(line[i:], "/*") {
				end := commentEnd(line, i, len(line))
				if end < 0 {
					return
				}
				i = end
			} else {
				i++
			}
		}
	}
}

// list parses items of one kind at the same indentation, with the blank
// lines between them.
func (t *typstParser) list(at, min int, kind typstBlock) (*Node, int) {
	src := t.src
	ls := lineStartOf(src, at)
	col := at - ls
	delim := map[typstBlock]byte{typstBullet: '-', typstEnum: '+', typstTerm: '/'}[kind]
	list := t.p.alloc(Node{Kind: List, Ordered: kind == typstEnum, Delimiter: delim, Tight: true})
	number := 0
	pos := at
	var after int
	for {
		item, next := t.item(pos, lineEndOf(src, pos), col, kind, &number)
		list.append(item)
		after = next
		// Look past blank lines for the next item of the same kind at the
		// same column.
		blank := false
		scan := next
		for scan < len(src) {
			sle := lineEndOf(src, scan)
			if _, tx := indentOf(src, scan, sle); tx != sle {
				break
			}
			blank = true
			scan = nextLine(src, sle)
		}
		if scan >= len(src) {
			break
		}
		sle := lineEndOf(src, scan)
		indent, tx := indentOf(src, scan, sle)
		if indent != col || indent < min {
			break
		}
		if t.classify(tx, sle) != kind {
			break
		}
		if blank {
			list.Tight = false
		}
		pos = tx
	}
	first, last := list.Children[0], list.Children[len(list.Children)-1]
	list.Span = Span{first.Start, last.End}
	return list, after
}

// item parses one list item whose marker is at at, in column col. Its
// lines after the first are indented more than the marker.
func (t *typstParser) item(at, le, col int, kind typstBlock, number *int) (*Node, int) {
	src := t.src
	markEnd := at + 1
	if kind == typstEnum && src[at] != '+' {
		j := at
		n := 0
		for src[j] >= '0' && src[j] <= '9' {
			n = n*10 + int(src[j]-'0')
			j++
		}
		*number = n
		markEnd = j + 1
	} else if kind == typstEnum {
		*number++
	}
	item := t.p.alloc(Node{Kind: ListItem, Marker: Span{at, markEnd}, Number: *number, Delimiter: src[at]})
	if kind == typstEnum && src[at] != '+' {
		item.Delimiter = '.'
	}
	content := markEnd
	for content < le && isSpace(src[content]) {
		content++
	}
	pos := nextLine(src, le)
	if content < le {
		var child *Node
		child, pos = t.block(content, le, col+1)
		item.append(child)
	}
	for pos < len(src) {
		ls, lle := pos, lineEndOf(src, pos)
		indent, tx := indentOf(src, ls, lle)
		if tx == lle {
			// A blank line belongs to the item only when an indented line
			// of the item follows it.
			scan := nextLine(src, lle)
			for scan < len(src) {
				sle := lineEndOf(src, scan)
				if _, stx := indentOf(src, scan, sle); stx != sle {
					break
				}
				scan = nextLine(src, sle)
			}
			if scan >= len(src) {
				break
			}
			if in, _ := indentOf(src, scan, lineEndOf(src, scan)); in <= col {
				break
			}
			pos = scan
			continue
		}
		if indent <= col {
			break
		}
		var child *Node
		child, pos = t.block(tx, lle, col+1)
		item.append(child)
	}
	end := le
	if len(item.Children) > 0 {
		end = item.Children[len(item.Children)-1].End
	}
	item.Span = Span{at, end}
	return item, pos
}

// rawBlock parses a raw block from its opening backticks at at to end.
func (t *typstParser) rawBlock(at, end int) *Node {
	src := t.src
	ticks := 0
	for at+ticks < len(src) && src[at+ticks] == '`' {
		ticks++
	}
	n := t.p.alloc(Node{Kind: CodeBlock, Fenced: true, Fence: '`', Span: Span{at, end}, Marker: Span{at, at + ticks}})
	le := lineEndOf(src, at)
	lang := identEnd(src, at+ticks)
	if lang > at+ticks {
		n.Info = Span{at + ticks, lang}
	}
	closer := rawCloser(t.src, at+ticks, ticks)
	if closer >= 0 {
		n.Closer = Span{closer, closer + ticks}
	}
	switch {
	case closer >= 0 && closer < le:
		// ```rust code``` on one line.
		body := max(lang, at+ticks)
		if body < closer && src[body] == ' ' {
			body++
		}
		n.Lines = []Line{{Span: Span{body, closer}}}
	default:
		bodyEnd := end
		if closer >= 0 {
			bodyEnd = closer
		}
		for pos := nextLine(src, le); pos <= bodyEnd && pos < len(src); {
			lle := min(lineEndOf(src, pos), bodyEnd)
			if lle == bodyEnd && strings.TrimSpace(src[pos:lle]) == "" {
				break
			}
			n.Lines = append(n.Lines, Line{Span: Span{pos, lle}})
			pos = nextLine(src, lle)
		}
		dedent(src, n.Lines)
	}
	var b strings.Builder
	for i, ln := range n.Lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(src[ln.Start:ln.End])
	}
	n.Literal = b.String()
	return n
}

// dedent removes the indentation that every non-blank line shares, as
// Typst does for a raw block.
func dedent(src string, lines []Line) {
	common := -1
	for _, ln := range lines {
		in, tx := indentOf(src, ln.Start, ln.End)
		if tx == ln.End {
			continue
		}
		if common < 0 || in < common {
			common = in
		}
	}
	for i := range lines {
		lines[i].Start = min(lines[i].End, lines[i].Start+max(0, common))
	}
}

// rawCloser finds the run of exactly ticks backticks after from, or -1.
func rawCloser(src string, from, ticks int) int {
	for i := from; i < len(src); {
		k := strings.IndexByte(src[i:], '`')
		if k < 0 {
			return -1
		}
		j := i + k
		run := 0
		for j+run < len(src) && src[j+run] == '`' {
			run++
		}
		if run == ticks {
			return j
		}
		i = j + run
	}
	return -1
}

// rawBlockEnd is the end of the line where a raw block closes, or the end
// of the source when it never closes.
func (t *typstParser) rawBlockEnd(at int) int {
	ticks := 0
	for at+ticks < len(t.src) && t.src[at+ticks] == '`' {
		ticks++
	}
	closer := rawCloser(t.src, at+ticks, ticks)
	if closer < 0 {
		return len(t.src)
	}
	return lineEndOf(t.src, closer+ticks)
}

// mathBlock parses a block equation from its opening $ at at to end.
func (t *typstParser) mathBlock(at, end int) *Node {
	src := t.src
	closer := typstMathEnd(t.src, at, len(t.src)) - 1
	n := t.p.alloc(Node{Kind: MathBlock, Span: Span{at, end}, Marker: Span{at, at + 1}})
	if closer > at {
		n.Closer = Span{closer, closer + 1}
	} else {
		closer = end
	}
	for pos := at + 1; pos < closer; {
		lle := min(lineEndOf(src, pos), closer)
		if strings.TrimSpace(src[pos:lle]) != "" {
			n.Lines = append(n.Lines, Line{Span: Span{pos, lle}})
		}
		pos = nextLine(src, lle)
	}
	n.Literal = src[min(at+1, closer):closer]
	return n
}

// mathEnd returns the end of the equation whose opening $ is at at, after
// its closing $, or -1 when it does not close.
func typstMathEnd(src string, at, limit int) int { return mathCloser(src, at+1, limit) }

func mathCloser(src string, from, limit int) int {
	for i := from; i < limit; i++ {
		switch src[i] {
		case '\\':
			i++
		case '"':
			j := stringEnd(src, i, limit)
			if j < 0 {
				return -1
			}
			i = j - 1
		case '$':
			return i + 1
		}
	}
	return -1
}

// typstStatement reports a keyword that starts a code statement.
func typstStatement(word string) bool {
	switch word {
	case "let", "set", "show", "import", "include", "if", "for", "while", "context", "return", "break", "continue":
		return true
	}
	return false
}

// statementEnd is the end of the line where code that starts at at ends:
// the first line end outside its brackets. Code whose brackets do not
// close runs to the end, as an unclosed raw block does.
func (t *typstParser) statementEnd(at int) int {
	src := t.src
	limit := len(src)
	for i := at; i < limit; {
		switch c := src[i]; {
		case c == '\n':
			return i
		case c == '"':
			if i = stringEnd(src, i, limit); i < 0 {
				return lineEndOf(src, at)
			}
		case c == '`' || c == '$':
			i = embeddedEnd(src, i, limit)
		case c == '/' && i+1 < len(src) && src[i+1] == '/':
			return lineEndOf(src, i)
		case c == '/' && i+1 < len(src) && src[i+1] == '*':
			if i = commentEnd(src, i, limit); i < 0 {
				return limit
			}
		case c == '(' || c == '{':
			if i = codeClose(src, i, limit, 0); i < 0 {
				return limit
			}
		case c == '[':
			if i = contentClose(src, i, limit, 0); i < 0 {
				return limit
			}
		default:
			i++
		}
	}
	return limit
}

// lineComments is the end of a run of // comment lines.
func (t *typstParser) lineComments(at int) int {
	src := t.src
	end := lineEndOf(src, at)
	for pos := nextLine(src, end); pos < len(src); {
		le := lineEndOf(src, pos)
		_, tx := indentOf(src, pos, le)
		if !strings.HasPrefix(src[tx:le], "//") {
			break
		}
		end = le
		pos = nextLine(src, le)
	}
	return end
}

// exprStart reports a byte that may follow # to start code.
func exprStart(c byte) bool {
	return c == '(' || c == '{' || c == '[' || c == '"' || c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= 0x80
}

// identEnd returns the end of the identifier at i, or i when there is none.
func identEnd(src string, i int) int {
	j := i
	for j < len(src) {
		r, size := utf8.DecodeRuneInString(src[j:])
		ok := r == '_' || unicode.IsLetter(r) || j > i && (r == '-' || unicode.IsDigit(r))
		if !ok {
			break
		}
		j += size
	}
	// An identifier does not end with a hyphen: "#x-" is x and a hyphen.
	for j > i && src[j-1] == '-' {
		j--
	}
	return j
}

// exprEnd returns the end of the code expression at i, just after #, or
// less than 0 when its brackets do not close before limit.
func exprEnd(src string, i, limit, depth int) int {
	if depth > typstDepth || i >= limit {
		return -1
	}
	var j int
	switch src[i] {
	case '(', '{':
		j = codeClose(src, i, limit, depth+1)
	case '[':
		j = contentClose(src, i, limit, depth+1)
	case '"':
		return stringEnd(src, i, limit)
	default:
		j = identEnd(src[:limit], i)
		if j == i {
			return -1
		}
	}
	for j >= 0 && j < limit {
		switch src[j] {
		case '.':
			if j+1 < limit && identEnd(src[:limit], j+1) > j+1 {
				j = identEnd(src[:limit], j+1)
				continue
			}
		case '(':
			j = codeClose(src, j, limit, depth+1)
			continue
		case '[':
			j = contentClose(src, j, limit, depth+1)
			continue
		}
		break
	}
	return j
}

// codeClose returns the end of the code bracket at i, after its closing
// bracket, or less than 0.
func codeClose(src string, i, limit, depth int) int {
	if depth > typstDepth {
		return -1
	}
	var stack []byte
	for j := i; j < limit; {
		switch c := src[j]; c {
		case '(', '{':
			stack = append(stack, c)
			j++
		case ')', '}':
			if len(stack) == 0 || (c == ')') != (stack[len(stack)-1] == '(') {
				return -1
			}
			stack = stack[:len(stack)-1]
			j++
			if len(stack) == 0 {
				return j
			}
		case '[':
			if j = contentClose(src, j, limit, depth+1); j < 0 {
				return j
			}
		case '"':
			if j = stringEnd(src, j, limit); j < 0 {
				return -1
			}
		case '`', '$':
			j = embeddedEnd(src, j, limit)
		case '/':
			switch {
			case j+1 < limit && src[j+1] == '/':
				j = lineEndOf(src, j)
			case j+1 < limit && src[j+1] == '*':
				if j = commentEnd(src, j, limit); j < 0 {
					return -1
				}
			default:
				j++
			}
		default:
			j++
		}
	}
	return -1
}

// contentClose returns the end of the content block [ at i, after its ],
// or less than 0.
func contentClose(src string, i, limit, depth int) int {
	if depth > typstDepth {
		return -1
	}
	level := 0
	for j := i; j < limit; {
		switch c := src[j]; c {
		case '\\':
			j += 2
		case '[':
			level++
			j++
		case ']':
			level--
			j++
			if level == 0 {
				return j
			}
		case '`', '$':
			j = embeddedEnd(src, j, limit)
		case '#':
			if j+1 < limit && exprStart(src[j+1]) {
				if end := exprEnd(src, j+1, limit, depth+1); end > j+1 {
					j = end
					continue
				} else if end == typstUnclosed {
					return end
				}
			}
			j++
		case '/':
			if j+1 < limit && src[j+1] == '*' {
				if end := commentEnd(src, j, limit); end > 0 {
					j = end
					continue
				}
			}
			// The slashes of https:// are not a comment.
			if j+1 < limit && src[j+1] == '/' && src[j-1] != ':' {
				j = lineEndOf(src, j)
				continue
			}
			j++
		default:
			j++
		}
	}
	return typstUnclosed
}

// embeddedEnd returns the end of the raw text or equation at i, whose
// brackets are not code. When it does not close, only its opening marks are
// skipped.
func embeddedEnd(src string, i, limit int) int {
	if src[i] == '$' {
		if end := typstMathEnd(src, i, limit); end > 0 {
			return end
		}
		return i + 1
	}
	ticks := 0
	for i+ticks < limit && src[i+ticks] == '`' {
		ticks++
	}
	if ticks == 2 {
		return i + ticks // empty raw text
	}
	if end := strings.Index(src[i+ticks:limit], src[i:i+ticks]); end >= 0 {
		return i + ticks + end + ticks
	}
	return i + ticks
}

// stringEnd returns the end of the string literal at i, after its closing
// quote, or -1. A string can contain line breaks.
func stringEnd(src string, i, limit int) int {
	for j := i + 1; j < limit; j++ {
		switch src[j] {
		case '\\':
			j++
		case '"':
			return j + 1
		}
	}
	return -1
}

// commentEnd returns the end of the /* comment at i, which may nest, or -1.
func commentEnd(src string, i, limit int) int {
	level := 0
	for j := i; j+1 < limit; {
		switch {
		case src[j] == '/' && src[j+1] == '*':
			level++
			j += 2
		case src[j] == '*' && src[j+1] == '/':
			level--
			j += 2
			if level == 0 {
				return j
			}
		default:
			j++
		}
	}
	return -1
}

func isSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\r' }

// lineEndOf returns the end of the line that holds pos, before its \n.
func lineEndOf(src string, pos int) int {
	if i := strings.IndexByte(src[min(pos, len(src)):], '\n'); i >= 0 {
		return pos + i
	}
	return len(src)
}

// lineStartOf returns the start of the line that holds pos.
func lineStartOf(src string, pos int) int {
	return strings.LastIndexByte(src[:min(pos, len(src))], '\n') + 1
}

// nextLine returns the start of the line after the one that ends at le.
func nextLine(src string, le int) int {
	if le < len(src) {
		return le + 1
	}
	return len(src)
}

// indentOf counts the spaces and tabs that start line [ls, le) and returns
// where its text starts; at le for a blank line. A trailing \r is blank.
func indentOf(src string, ls, le int) (int, int) {
	i := ls
	for i < le && isSpace(src[i]) {
		i++
	}
	return i - ls, i
}

// spanLines splits [start, end) into its lines.
func spanLines(src string, start, end int) []Line {
	var lines []Line
	for pos := start; pos <= end; {
		le := min(lineEndOf(src, pos), end)
		lines = append(lines, Line{Span: Span{pos, le}})
		if le >= end {
			break
		}
		pos = le + 1
	}
	return lines
}
