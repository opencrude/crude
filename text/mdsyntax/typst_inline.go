package mdsyntax

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// typstInline parses the markup of one Typst paragraph or heading. It
// works on the block's subject: its lines joined by \n.
type typstInline struct {
	p    *parser
	s    *subject
	text string
}

// typstInlines parses block's Typst markup into its children.
func (p *parser) typstInlines(block *Node) {
	s := newSubject(p.src, block.Lines, false)
	if len(block.Lines) > 0 {
		if s.text == "" {
			x := block.Lines[0].Start
			block.Content = Span{x, x}
		} else {
			block.Content = Span{s.at(0), s.end}
		}
	}
	in := &typstInline{p: p, s: s, text: s.text}
	end := len(s.text)
	kids := []*Node(nil)
	if term := in.term(block); term > 0 {
		// A term list item's term, up to its colon, is strong.
		strong := p.alloc(Node{Kind: Strong, Span: s.span(0, term+1), Content: s.span(0, term), Closer: s.span(term, term+1)})
		strong.Children = in.run(0, term, 0)
		kids = append(kids, strong)
		kids = append(kids, in.run(term+1, end, 0)...)
	} else {
		kids = in.run(0, end, 0)
	}
	block.Children = kids
	for _, k := range kids {
		k.Parent = block
	}
}

// term returns the colon after a term list item's term, or 0.
func (in *typstInline) term(block *Node) int {
	item := block.Parent
	if block.Kind != Paragraph || item == nil || item.Kind != ListItem || item.Delimiter != '/' || len(item.Children) == 0 || item.Children[0] != block {
		return 0
	}
	for i := 0; i < len(in.text); i++ {
		switch in.text[i] {
		case '\\':
			i++
		case '\n':
			return 0
		case ':':
			if i > 0 {
				return i
			}
			return 0
		}
	}
	return 0
}

// run parses subject bytes [a, b) into inline nodes.
func (in *typstInline) run(a, b, depth int) []*Node {
	var out []*Node
	text := in.text
	plain := a
	flush := func(to int) {
		if to > plain {
			out = append(out, in.p.alloc(Node{Kind: Text, Span: in.s.span(plain, to), Literal: text[plain:to]}))
		}
	}
	add := func(at int, n *Node, next int) int {
		flush(at)
		out = append(out, n)
		plain = next
		return next
	}
	for i := a; i < b; {
		c := text[i]
		switch {
		case c == '\n':
			flush(i)
			at := in.s.at(i)
			n := in.p.alloc(Node{Kind: SoftBreak, Span: Span{at, at}})
			if i > a && text[i-1] == '\\' {
				n.Kind, n.Span = HardBreak, in.s.span(i-1, i)
			}
			out = append(out, n)
			i++
			plain = i
		case c == '\\':
			if i+1 >= b || isWhite(text[i+1]) {
				// A backslash before a space or a line end breaks the line.
				if i+1 >= b || text[i+1] != '\n' {
					// The spaces after it start no line.
					j := i + 1
					for j < b && (text[j] == ' ' || text[j] == '\t') {
						j++
					}
					i = add(i, in.p.alloc(Node{Kind: HardBreak, Span: in.s.span(i, j)}), j)
					if i < b && text[i] == '\n' {
						// One break, not a break and a new line.
						i++
						plain = i
					}
					continue
				}
				flush(i)
				plain = i + 1
				i++
				continue
			}
			lit, size := typstEscape(text[i+1 : b])
			n := in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+1+size), Marker: in.s.span(i, i+1), Content: in.s.span(i+1, i+1+size), Literal: lit})
			i = add(i, n, i+1+size)
		case (c == '*' || c == '_') && depth < typstDepth && in.opens(i, a):
			end := in.closer(c, i+1, b)
			if end < 0 {
				i++
				continue
			}
			kind := Strong
			if c == '_' {
				kind = Emphasis
			}
			n := in.p.alloc(Node{Kind: kind, Span: in.s.span(i, end+1), Marker: in.s.span(i, i+1), Content: in.s.span(i+1, end), Closer: in.s.span(end, end+1)})
			n.Children = in.run(i+1, end, depth+1)
			for _, k := range n.Children {
				k.Parent = n
			}
			i = add(i, n, end+1)
		case c == '`':
			if n, next := in.raw(i, b); n != nil {
				i = add(i, n, next)
				continue
			}
			for i < b && text[i] == '`' {
				i++
			}
		case c == '$':
			if end := in.math(i, b); end > 0 {
				inner := text[i+1 : end-1]
				n := in.p.alloc(Node{Kind: InlineMath, Level: 1, Span: in.s.span(i, end), Marker: in.s.span(i, i+1), Content: in.s.span(i+1, end-1), Closer: in.s.span(end-1, end), Literal: inner})
				if len(inner) > 1 && isWhite(inner[0]) && isWhite(inner[len(inner)-1]) {
					n.Level = 2
				}
				i = add(i, n, end)
				continue
			}
			i++
		case c == '#' && i+1 < b && exprStart(text[i+1]):
			end := exprEnd(text, i+1, b, depth)
			if end <= i+1 {
				i++
				continue
			}
			n := in.embed(i, end, depth)
			next := end
			if next < b && text[next] == ';' {
				next++
			}
			i = add(i, n, next)
		case c == 'h' && in.url(i, b) > i:
			end := in.url(i, b)
			n := in.p.alloc(Node{Kind: Autolink, Span: in.s.span(i, end), Content: in.s.span(i, end), Literal: text[i:end]})
			n.Link = &LinkInfo{Destination: text[i:end]}
			i = add(i, n, end)
		case c == '<':
			end := i + 1
			for end < b && (text[end] == '_' || text[end] == '-' || text[end] == ':' || text[end] == '.' || isAlnum(text[end])) {
				end++
			}
			if end > i+1 && end < b && text[end] == '>' {
				i = add(i, in.p.alloc(Node{Kind: RawHTML, Span: in.s.span(i, end+1), Literal: text[i : end+1]}), end+1)
				continue
			}
			i++
		case c == '@' && (i == a || !isAlnum(text[i-1])):
			end := identEnd(text[:b], i+1)
			if end > i+1 {
				i = add(i, in.p.alloc(Node{Kind: RawHTML, Span: in.s.span(i, end), Literal: text[i:end]}), end)
				continue
			}
			i++
		case c == '/' && i+1 < b && text[i+1] == '/':
			end := strings.IndexByte(text[i:b], '\n')
			if end < 0 {
				end = b
			} else {
				end += i
			}
			i = add(i, in.p.alloc(Node{Kind: RawHTML, Span: in.s.span(i, end), Literal: text[i:end]}), end)
		case c == '/' && i+1 < b && text[i+1] == '*':
			end := commentEnd(text[:b], i, b)
			if end < 0 {
				i++
				continue
			}
			i = add(i, in.p.alloc(Node{Kind: RawHTML, Span: in.s.span(i, end), Literal: text[i:end]}), end)
		case c == '~':
			i = add(i, in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+1), Literal: " "}), i+1)
		case c == '-' && i+1 < b && text[i+1] == '-':
			if i+2 < b && text[i+2] == '-' {
				i = add(i, in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+3), Literal: "—"}), i+3)
				continue
			}
			i = add(i, in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+2), Literal: "–"}), i+2)
		case c == '-' && i+1 < b && text[i+1] == '?':
			i = add(i, in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+2), Literal: "\u00ad"}), i+2)
		case c == '.' && strings.HasPrefix(text[i:b], "..."):
			i = add(i, in.p.alloc(Node{Kind: Text, Span: in.s.span(i, i+3), Literal: "…"}), i+3)
		default:
			i++
		}
	}
	flush(b)
	return out
}

// opens reports whether the * or _ at i can open strong or emphasis text:
// it is not inside a word.
func (in *typstInline) opens(i, a int) bool {
	if i > a {
		r, _ := utf8.DecodeLastRuneInString(in.text[:i])
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// closer finds the delimiter c that closes text opened before from, on
// the same paragraph, skipping raw text, equations and code. It returns -1
// when there is none.
func (in *typstInline) closer(c byte, from, b int) int {
	text := in.text
	for i := from; i < b; i++ {
		switch text[i] {
		case '\\':
			i++
		case '`':
			if _, next := in.raw(i, b); next > i {
				i = next - 1
			}
		case '$':
			if end := in.math(i, b); end > 0 {
				i = end - 1
			}
		case '#':
			if i+1 < b && exprStart(text[i+1]) {
				if end := exprEnd(text, i+1, b, 0); end > i+1 {
					i = end - 1
				}
			}
		case c:
			if i == from {
				return -1 // ** is not empty strong text
			}
			if i+1 < b {
				r, _ := utf8.DecodeRuneInString(text[i+1:])
				if unicode.IsLetter(r) || unicode.IsDigit(r) {
					continue
				}
			}
			return i
		}
	}
	return -1
}

// raw parses inline raw text at i: `x`, or ```lang x``` with a language.
func (in *typstInline) raw(i, b int) (*Node, int) {
	text := in.text
	ticks := 0
	for i+ticks < b && text[i+ticks] == '`' {
		ticks++
	}
	if ticks == 2 {
		// `` is empty raw text.
		return in.p.alloc(Node{Kind: CodeSpan, Span: in.s.span(i, i+2), Marker: in.s.span(i, i+1), Content: in.s.span(i+1, i+1), Closer: in.s.span(i+1, i+2)}), i + 2
	}
	closer := -1
	for j := i + ticks; j < b; {
		k := strings.IndexByte(text[j:b], '`')
		if k < 0 {
			break
		}
		j += k
		run := 0
		for j+run < b && text[j+run] == '`' {
			run++
		}
		if run == ticks {
			closer = j
			break
		}
		j += run
	}
	if closer < 0 {
		return nil, i
	}
	body := i + ticks
	if ticks >= 3 {
		if lang := identEnd(text[:closer], body); lang > body {
			body = lang
		}
		if body < closer && text[body] == ' ' {
			body++
		}
	}
	n := in.p.alloc(Node{Kind: CodeSpan, Span: in.s.span(i, closer+ticks), Marker: in.s.span(i, body), Content: in.s.span(body, closer), Closer: in.s.span(closer, closer+ticks), Literal: text[body:closer]})
	return n, closer + ticks
}

// math returns the end of the equation at i, after its closing $, or -1.
func (in *typstInline) math(i, b int) int {
	text := in.text
	for j := i + 1; j < b; j++ {
		switch text[j] {
		case '\\':
			j++
		case '"':
			end := stringEnd(text, j, b)
			if end < 0 {
				return -1
			}
			j = end - 1
		case '$':
			return j + 1
		}
	}
	return -1
}

// url returns the end of an http or https URL at i, or i.
func (in *typstInline) url(i, b int) int {
	text := in.text
	rest := text[i:b]
	if !strings.HasPrefix(rest, "https://") && !strings.HasPrefix(rest, "http://") {
		return i
	}
	if i > 0 && isAlnum(text[i-1]) {
		return i
	}
	end := i
	depth := 0
	for end < b && !isWhite(text[end]) && text[end] != '<' && text[end] != '>' {
		switch text[end] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		}
		if depth < 0 {
			break
		}
		end++
	}
	for end > i && strings.IndexByte(".,;:!?'\"", text[end-1]) >= 0 {
		end--
	}
	if end-i <= len("https://") {
		return i
	}
	return end
}

// embed makes the node of the code at [i, end) in a line: #link and the
// text styles become links and styled text, other code is an Embed.
func (in *typstInline) embed(i, end, depth int) *Node {
	text := in.text
	name := text[i+1 : identEnd(text[:end], i+1)]
	span := in.s.span(i, end)
	switch name {
	case "strong", "emph", "strike":
		// #strong[text], with nothing else.
		if open := i + 1 + len(name); open < end && text[open] == '[' && text[end-1] == ']' && contentClose(text, open, end, 0) == end {
			kind := map[string]Kind{"strong": Strong, "emph": Emphasis, "strike": Strikethrough}[name]
			n := in.p.alloc(Node{Kind: kind, Span: span, Marker: in.s.span(i, open+1), Content: in.s.span(open+1, end-1), Closer: in.s.span(end-1, end)})
			n.Children = in.run(open+1, end-1, depth+1)
			for _, k := range n.Children {
				k.Parent = n
			}
			return n
		}
	case "link":
		open := i + 1 + len(name)
		if open < end && text[open] == '(' {
			if q := open + 1; q < end && text[q] == '"' {
				if qe := stringEnd(text, q, end); qe > 0 && qe < end && text[qe] == ')' {
					dest := text[q+1 : qe-1]
					after := qe + 1
					if after == end {
						n := in.p.alloc(Node{Kind: Autolink, Span: span, Content: in.s.span(q+1, qe-1), Literal: dest})
						n.Link = &LinkInfo{Dest: in.s.span(q+1, qe-1), Destination: dest}
						return n
					}
					if text[after] == '[' && text[end-1] == ']' && contentClose(text, after, end, 0) == end {
						n := in.p.alloc(Node{Kind: Link, Span: span, Marker: in.s.span(i, after+1), Content: in.s.span(after+1, end-1), Closer: in.s.span(end-1, end)})
						n.Link = &LinkInfo{Dest: in.s.span(q+1, qe-1), Destination: dest}
						n.Children = in.run(after+1, end-1, depth+1)
						for _, k := range n.Children {
							k.Parent = n
						}
						return n
					}
				}
			}
		}
	}
	return in.p.alloc(Node{Kind: Embed, Span: span, Marker: in.s.span(i, i+1), Content: in.s.span(i+1, end), Literal: text[i:end]})
}

// typstEscape decodes the escape after a backslash: \u{1F600} or one
// character. It returns the text and the bytes it used.
func typstEscape(rest string) (string, int) {
	if strings.HasPrefix(rest, "u{") {
		if end := strings.IndexByte(rest, '}'); end > 2 {
			if v, err := strconv.ParseUint(rest[2:end], 16, 32); err == nil && utf8.ValidRune(rune(v)) {
				return string(rune(v)), end + 1
			}
		}
	}
	_, size := utf8.DecodeRuneInString(rest)
	return rest[:size], size
}

func isWhite(c byte) bool { return c == ' ' || c == '\t' || c == '\n' || c == '\r' }
