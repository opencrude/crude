package mdsyntax

import (
	"html"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// links chain inline nodes while emphasis and links are resolved.
type links struct{ prev, next, first, last *Node }

func (n *Node) l() *links { return &n.ln }

func appendInline(parent, child *Node) {
	child.Parent = parent
	pl, cl := parent.l(), child.l()
	cl.prev, cl.next = pl.last, nil
	if pl.last != nil {
		pl.last.l().next = child
	} else {
		pl.first = child
	}
	pl.last = child
}

func insertAfter(n, sibling *Node) {
	nl, sl := n.l(), sibling.l()
	sibling.Parent = n.Parent
	sl.prev, sl.next = n, nl.next
	if nl.next != nil {
		nl.next.l().prev = sibling
	} else if n.Parent != nil {
		n.Parent.l().last = sibling
	}
	nl.next = sibling
}

func unlink(n *Node) {
	l := n.l()
	if l.prev != nil {
		l.prev.l().next = l.next
	} else if n.Parent != nil {
		n.Parent.l().first = l.next
	}
	if l.next != nil {
		l.next.l().prev = l.prev
	} else if n.Parent != nil {
		n.Parent.l().last = l.prev
	}
	l.prev, l.next = nil, nil
	n.Parent = nil
}

// collect turns the chains below n into Children slices.
func collect(n *Node) {
	if n.ln.first == nil {
		n.ln = links{}
		return
	}
	count := 0
	for c := n.ln.first; c != nil; c = c.ln.next {
		count++
	}
	kids := make([]*Node, 0, count)
	for c := n.ln.first; c != nil; c = c.ln.next {
		kids = append(kids, c)
	}
	n.ln = links{}
	n.Children = kids
	for _, c := range kids {
		collect(c)
	}
}

// seg maps subject bytes from c on to source bytes from s on. A fixed
// segment maps all its bytes to s: a joined line ending or tab padding.
type seg struct {
	c, s  int
	fixed bool
}

// subject is the inline text of a block: its lines joined by "\n".
type subject struct {
	text string
	segs []seg
	end  int
	one  [1]seg
}

const spaces = "    "

func newSubject(src string, lines []Line, cell bool) *subject {
	s := &subject{}
	if len(lines) == 0 {
		return s
	}
	if len(lines) == 1 && lines[0].Pad == 0 && (!cell || !strings.Contains(src[lines[0].Start:lines[0].End], `\|`)) {
		// One line is a slice of the source.
		start, end := lines[0].Start, lines[0].End
		for end > start && (src[end-1] == ' ' || src[end-1] == '\t') {
			end--
		}
		s.text, s.end = src[start:end], end
		s.one[0] = seg{s: start}
		s.segs = s.one[:]
		return s
	}
	var b strings.Builder
	for i, line := range lines {
		start, end := line.Start, line.End
		if i == len(lines)-1 {
			for end > start && (src[end-1] == ' ' || src[end-1] == '\t') {
				end--
			}
			s.end = end
		}
		if i > 0 {
			s.segs = append(s.segs, seg{c: b.Len(), s: lines[i-1].End, fixed: true})
			b.WriteByte('\n')
		}
		if line.Pad > 0 {
			s.segs = append(s.segs, seg{c: b.Len(), s: start, fixed: true})
			b.WriteString(spaces[:line.Pad])
		}
		s.segs = append(s.segs, seg{c: b.Len(), s: start})
		text := src[start:end]
		if cell {
			for {
				k := strings.Index(text, `\|`)
				if k < 0 {
					break
				}
				b.WriteString(text[:k])
				start += k + 1
				text = text[k+1:]
				s.segs = append(s.segs, seg{c: b.Len(), s: start})
			}
		}
		b.WriteString(text)
	}
	s.text = b.String()
	return s
}

// at returns the source offset of subject byte i.
func (s *subject) at(i int) int {
	if i >= len(s.text) {
		return s.end
	}
	k := sort.Search(len(s.segs), func(j int) bool { return s.segs[j].c > i }) - 1
	if k < 0 {
		return s.end
	}
	g := s.segs[k]
	if g.fixed {
		return g.s
	}
	return g.s + i - g.c
}

func (s *subject) span(a, b int) Span {
	if b <= a {
		x := s.at(a)
		return Span{x, x}
	}
	return Span{s.at(a), s.at(b-1) + 1}
}

type delim struct {
	c                 byte
	num, orig         int
	node              *Node
	prev, next        *delim
	canOpen, canClose bool
}

type bracket struct {
	node                        *Node
	prev                        *bracket
	prevDelim                   *delim
	index                       int
	image, active, bracketAfter bool
}

type inliner struct {
	p        *parser
	s        *subject
	text     string
	pos      int
	block    *Node
	delims   *delim
	brackets *bracket
	// noTicks is the end of the subject when no closing backtick run of a
	// length was found, so that a long run of unmatched ticks stays linear.
	noTicks map[int]bool
	// noDollars marks $ and $$ that have no closer after this point.
	noDollars [3]bool
	noTeX     [3]bool // no later closing \) or \] in this subject
	lastAngle int     // last possible '>' for an autolink or HTML tag; zero until needed
}

func (p *parser) inlines(doc *Node) {
	doc.Walk(func(n *Node) bool {
		switch n.Kind {
		case Paragraph, Heading, TableCell:
			p.parseInlines(n)
			return false
		}
		return true
	})
}

func (p *parser) parseInlines(block *Node) {
	s := newSubject(p.src, block.Lines, block.Kind == TableCell)
	if len(block.Lines) > 0 {
		if s.text == "" {
			x := block.Lines[0].Start
			block.Content = Span{x, x}
		} else {
			block.Content = Span{s.at(0), s.end}
		}
	}
	in := &inliner{p: p, s: s, text: s.text, block: block}
	for in.pos < len(in.text) {
		in.step()
	}
	in.processEmphasis(nil)
	collect(block)
}

func (in *inliner) peek() byte { return peek(in.text, in.pos) }

func (in *inliner) add(n *Node) *Node {
	appendInline(in.block, n)
	return n
}

func (in *inliner) textNode(a, b int) *Node {
	return in.add(in.p.alloc(Node{Kind: Text, Span: in.s.span(a, b), Literal: in.text[a:b]}))
}

func (in *inliner) special(c byte) bool {
	switch c {
	case '\n', '\\', '`', '*', '_', '[', ']', '!', '<', '&':
		return true
	case '~':
		return in.p.options.Strikethrough
	case '$':
		return in.p.options.Math
	}
	return false
}

func (in *inliner) step() {
	switch c := in.peek(); c {
	case '\n':
		in.newline()
	case '\\':
		if in.p.options.Math && in.texDelimited() {
			return
		}
		in.backslash()
	case '`':
		in.backticks()
	case '*', '_':
		in.delimiter(c)
	case '~':
		if in.p.options.Strikethrough {
			in.delimiter(c)
		} else {
			in.textRun()
		}
	case '[':
		in.openBracket(in.pos, 1, false)
	case '!':
		if peek(in.text, in.pos+1) == '[' {
			in.openBracket(in.pos, 2, true)
		} else {
			in.textNode(in.pos, in.pos+1)
			in.pos++
		}
	case ']':
		in.closeBracket()
	case '<':
		in.angle()
	case '&':
		in.entity()
	case '$':
		if in.p.options.Math && in.math() {
			return
		}
		in.textRun()
	default:
		in.textRun()
	}
}

func (in *inliner) skipSpaces() {
	for in.pos < len(in.text) && (in.text[in.pos] == ' ' || in.text[in.pos] == '\t') {
		in.pos++
	}
}

func (in *inliner) newline() {
	nl := in.pos
	in.pos++
	kind, start := SoftBreak, in.s.at(nl)
	if last := in.block.l().last; last != nil && last.Kind == Text && strings.HasSuffix(last.Literal, " ") {
		trimmed := strings.TrimRight(last.Literal, " ")
		n := len(last.Literal) - len(trimmed)
		if n >= 2 {
			kind = HardBreak
		}
		last.Literal = trimmed
		last.End -= n
		start = last.End
		if trimmed == "" {
			unlink(last)
		}
	}
	in.add(in.p.alloc(Node{Kind: kind, Span: Span{start, in.s.at(nl)}}))
	in.skipSpaces()
}

func isASCIIPunct(c byte) bool {
	return c >= '!' && c <= '/' || c >= ':' && c <= '@' || c >= '[' && c <= '`' || c >= '{' && c <= '~'
}

func (in *inliner) backslash() {
	next := peek(in.text, in.pos+1)
	switch {
	case next == '\n' && in.pos+1 < len(in.text):
		in.add(in.p.alloc(Node{Kind: HardBreak, Span: Span{in.s.at(in.pos), in.s.at(in.pos + 1)}}))
		in.pos += 2
		in.skipSpaces()
	case isASCIIPunct(next):
		n := in.add(in.p.alloc(Node{Kind: Text, Span: in.s.span(in.pos, in.pos+2), Literal: in.text[in.pos+1 : in.pos+2]}))
		n.Content = in.s.span(in.pos+1, in.pos+2)
		n.Marker = in.s.span(in.pos, in.pos+1)
		in.pos += 2
	default:
		in.textNode(in.pos, in.pos+1)
		in.pos++
	}
}

func (in *inliner) backticks() {
	start := in.pos
	run := countRun(in.text[start:], '`')
	after := start + run
	if !in.noTicks[run] {
		for i := after; i < len(in.text); {
			j := strings.IndexByte(in.text[i:], '`')
			if j < 0 {
				break
			}
			j += i
			r := countRun(in.text[j:], '`')
			if r == run {
				lit := strings.ReplaceAll(in.text[after:j], "\n", " ")
				if len(lit) >= 2 && lit[0] == ' ' && lit[len(lit)-1] == ' ' && strings.Trim(lit, " ") != "" {
					lit = lit[1 : len(lit)-1]
				}
				in.add(in.p.alloc(Node{Kind: CodeSpan, Span: in.s.span(start, j+r), Marker: in.s.span(start, after),
					Closer: in.s.span(j, j+r), Content: in.s.span(after, j), Literal: lit}))
				in.pos = j + r
				return
			}
			i = j + r
		}
		if in.noTicks == nil {
			in.noTicks = map[int]bool{}
		}
		in.noTicks[run] = true
	}
	in.textNode(start, after)
	in.pos = after
}

func isSpaceRune(r rune) bool {
	switch r {
	case ' ', '\t', '\n', '\f', '\r', '\v':
		return true
	}
	return r > 127 && unicode.Is(unicode.Zs, r)
}

func isPunctRune(r rune) bool {
	if r < 128 {
		return isASCIIPunct(byte(r))
	}
	return unicode.IsPunct(r) || unicode.IsSymbol(r)
}

func (in *inliner) delimiter(c byte) {
	start := in.pos
	run := countRun(in.text[start:], c)
	before, after := '\n', '\n'
	if start > 0 {
		before, _ = utf8.DecodeLastRuneInString(in.text[:start])
	}
	if start+run < len(in.text) {
		after, _ = utf8.DecodeRuneInString(in.text[start+run:])
	}
	afterSpace, afterPunct := isSpaceRune(after), isPunctRune(after)
	beforeSpace, beforePunct := isSpaceRune(before), isPunctRune(before)
	left := !afterSpace && (!afterPunct || beforeSpace || beforePunct)
	right := !beforeSpace && (!beforePunct || afterSpace || afterPunct)
	canOpen, canClose := left, right
	if c == '_' {
		canOpen = left && (!right || beforePunct)
		canClose = right && (!left || afterPunct)
	}
	if c == '~' && run > 2 {
		canOpen, canClose = false, false
	}
	node := in.textNode(start, start+run)
	in.pos += run
	if canOpen || canClose {
		d := &delim{c: c, num: run, orig: run, node: node, prev: in.delims, canOpen: canOpen, canClose: canClose}
		if in.delims != nil {
			in.delims.next = d
		}
		in.delims = d
	}
}

func (in *inliner) removeDelim(d *delim) {
	if d.prev != nil {
		d.prev.next = d.next
	}
	if d.next != nil {
		d.next.prev = d.prev
	} else {
		in.delims = d.prev
	}
}

type openerKey struct {
	c    byte
	open bool
	mod  int
}

func (in *inliner) processEmphasis(bottom *delim) {
	openersBottom := map[openerKey]*delim{}
	closer := in.delims
	for closer != nil && closer.prev != bottom {
		closer = closer.prev
	}
	for closer != nil {
		if !closer.canClose {
			closer = closer.next
			continue
		}
		key := openerKey{closer.c, closer.canOpen, closer.orig % 3}
		limit, ok := openersBottom[key]
		if !ok {
			limit = bottom
		}
		opener := closer.prev
		found := false
		for opener != nil && opener != bottom && opener != limit {
			if opener.c == closer.c && opener.canOpen {
				if closer.c == '~' {
					if opener.num == closer.num {
						found = true
						break
					}
				} else {
					odd := (closer.canOpen || opener.canClose) && closer.orig%3 != 0 && (opener.orig+closer.orig)%3 == 0
					if !odd {
						found = true
						break
					}
				}
			}
			opener = opener.prev
		}
		old := closer
		if found {
			use, kind := 1, Emphasis
			switch {
			case closer.c == '~':
				use, kind = closer.num, Strikethrough
			case closer.num >= 2 && opener.num >= 2:
				use, kind = 2, Strong
			}
			on, cn := opener.node, closer.node
			opener.num -= use
			closer.num -= use
			on.Literal = on.Literal[:len(on.Literal)-use]
			cn.Literal = cn.Literal[use:]
			e := in.p.alloc(Node{Kind: kind, Marker: Span{on.End - use, on.End}, Closer: Span{cn.Start, cn.Start + use}})
			on.End -= use
			cn.Start += use
			e.Span = Span{e.Marker.Start, e.Closer.End}
			e.Content = Span{e.Marker.End, e.Closer.Start}
			for c := on.l().next; c != nil && c != cn; {
				next := c.l().next
				unlink(c)
				appendInline(e, c)
				c = next
			}
			insertAfter(on, e)
			opener.next, closer.prev = closer, opener
			if opener.num == 0 {
				unlink(on)
				in.removeDelim(opener)
			}
			if closer.num == 0 {
				unlink(cn)
				next := closer.next
				in.removeDelim(closer)
				closer = next
			}
		} else {
			closer = closer.next
			openersBottom[key] = old.prev
			if !old.canOpen {
				in.removeDelim(old)
			}
		}
	}
	for in.delims != nil && in.delims != bottom {
		in.removeDelim(in.delims)
	}
}

func (in *inliner) openBracket(start, n int, image bool) {
	node := in.textNode(start, start+n)
	in.pos += n
	if in.brackets != nil {
		in.brackets.bracketAfter = true
	}
	in.brackets = &bracket{node: node, prev: in.brackets, prevDelim: in.delims, index: start + n - 1, image: image, active: true}
}

func spnl(t string, i int) int {
	for i < len(t) && (t[i] == ' ' || t[i] == '\t') {
		i++
	}
	if i < len(t) && t[i] == '\n' {
		i++
		for i < len(t) && (t[i] == ' ' || t[i] == '\t') {
			i++
		}
	}
	return i
}

// linkDestination parses a destination at i. start and end bound its text
// without angle brackets; next is the offset after it.
func linkDestination(t string, i int) (start, end, next int, ok bool) {
	if i < len(t) && t[i] == '<' {
		for j := i + 1; j < len(t); j++ {
			switch t[j] {
			case '\\':
				if j+1 < len(t) && t[j+1] != '\n' {
					j++
				}
			case '\n', '<':
				return 0, 0, 0, false
			case '>':
				return i + 1, j, j + 1, true
			}
		}
		return 0, 0, 0, false
	}
	j, parens := i, 0
loop:
	for j < len(t) {
		switch c := t[j]; {
		case c == '\\' && j+1 < len(t) && isASCIIPunct(t[j+1]):
			j += 2
			continue
		case c == '(':
			// Like cmark, allow 32 nested parentheses, which keeps a
			// run of unclosed links linear.
			if parens++; parens > 32 {
				return 0, 0, 0, false
			}
		case c == ')':
			if parens == 0 {
				break loop
			}
			parens--
		case c == ' ' || c == '\t' || c == '\n' || c == '\v' || c == '\f' || c == '\r':
			break loop
		}
		j++
	}
	if j == i && (j >= len(t) || t[j] != ')') || parens != 0 {
		return 0, 0, 0, false
	}
	return i, j, j, true
}

// linkTitle parses a title at i; start and end bound it without quotes.
func linkTitle(t string, i int) (start, end, next int, ok bool) {
	if i >= len(t) {
		return 0, 0, 0, false
	}
	open := t[i]
	closing := open
	switch open {
	case '"', '\'':
	case '(':
		closing = ')'
	default:
		return 0, 0, 0, false
	}
	for j := i + 1; j < len(t); j++ {
		switch c := t[j]; {
		case c == '\\' && j+1 < len(t):
			j++
		case c == closing:
			return i + 1, j, j + 1, true
		case open == '(' && c == '(':
			return 0, 0, 0, false
		}
	}
	return 0, 0, 0, false
}

// linkLabel returns the length of a [label] at i, brackets included, or 0.
func linkLabel(t string, i int) int {
	if i >= len(t) || t[i] != '[' {
		return 0
	}
	for j := i + 1; j < len(t) && j-i-1 <= 999; j++ {
		switch t[j] {
		case '\\':
			j++
		case '[':
			return 0
		case ']':
			return j - i + 1
		}
	}
	return 0
}

var labelSpace = regexp.MustCompile(`[ \t\r\n]+`)

// normalizeLabel folds a [label] for matching.
func normalizeLabel(label string) string {
	s := strings.Trim(label[1:len(label)-1], " \t\r\n")
	s = labelSpace.ReplaceAllString(s, " ")
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "ß", "ss")
	return strings.ToUpper(s)
}

// linkTarget reads what follows an inline link's destination t[ds:de]: an
// optional title and the closing parenthesis. It moves past a complete link.
func (in *inliner) linkTarget(ds, de, next int, info *LinkInfo) bool {
	t := in.text
	target := LinkInfo{Dest: in.s.span(ds, de), Destination: unescape(t[ds:de])}
	i := spnl(t, next)
	if i > next {
		if ts, te, after, ok := linkTitle(t, i); ok {
			target.Title, target.TitleText = in.s.span(ts, te), unescape(t[ts:te])
			i = spnl(t, after)
		}
	}
	if peek(t, i) != ')' {
		return false
	}
	*info, in.pos = target, i+1
	return true
}

func (in *inliner) closeBracket() {
	at := in.pos
	in.pos++
	after := in.pos
	opener := in.brackets
	if opener == nil {
		in.textNode(at, at+1)
		return
	}
	if !opener.active {
		in.textNode(at, at+1)
		in.brackets = opener.prev
		return
	}
	// A closing bracket is common in ordinary text. Allocate a link node
	// only after matching the complete destination or a known reference.
	var info LinkInfo
	matched := false
	t := in.text
	if in.peek() == '(' {
		if ds, de, next, ok := linkDestination(t, spnl(t, in.pos+1)); ok {
			matched = in.linkTarget(ds, de, next, &info)
		}
		if !matched && in.p.options.SpacedPaths {
			if ds, de, ok := SpacedPath(t, in.pos+1); ok {
				matched = in.linkTarget(ds, de, de, &info)
			}
		}
	}
	if !matched && len(in.p.refs) != 0 {
		info = LinkInfo{}
		label := ""
		before := in.pos
		n := linkLabel(t, before)
		switch {
		case n > 2:
			label = t[before : before+n]
			info.Label = in.s.span(before, before+n)
		case !opener.bracketAfter:
			label = t[opener.index:after]
			info.Label = in.s.span(opener.index, after)
		}
		if label != "" {
			if def, ok := in.p.refs[normalizeLabel(label)]; ok {
				info.Destination, info.TitleText = def.Link.Destination, def.Link.TitleText
				matched = true
				in.pos = before + n
			}
		}
	}
	if !matched {
		in.brackets = opener.prev
		in.pos = after
		in.textNode(at, at+1)
		return
	}
	link := in.p.alloc(Node{Kind: Link, Link: new(info)})
	if opener.image {
		link.Kind = Image
	}
	link.Marker = opener.node.Span
	link.Closer = Span{in.s.at(at), in.s.at(in.pos-1) + 1}
	link.Span = Span{link.Marker.Start, link.Closer.End}
	link.Content = Span{link.Marker.End, in.s.at(at)}
	for c := opener.node.l().next; c != nil; {
		next := c.l().next
		unlink(c)
		appendInline(link, c)
		c = next
	}
	in.add(link)
	in.processEmphasis(opener.prevDelim)
	in.brackets = opener.prev
	unlink(opener.node)
	if !opener.image {
		for b := in.brackets; b != nil; b = b.prev {
			if !b.image {
				b.active = false
			}
		}
		// A bare web address inside link text is text.
		for c := link.l().first; c != nil; c = c.l().next {
			if c.Kind == Autolink && c.Marker.End == 0 && c.Marker.Start == 0 {
				c.Kind, c.Link = Text, nil
			}
		}
	}
}

var (
	autolinkURI   = regexp.MustCompile(`^<[A-Za-z][A-Za-z0-9.+-]{1,31}:[^<>\x00-\x20]*>`)
	autolinkEmail = regexp.MustCompile(`^<([a-zA-Z0-9.!#$%&'*+/=?^_` + "`" + `{|}~-]+@[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(?:\.[a-zA-Z0-9](?:[a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*)>`)
	rawHTML       = regexp.MustCompile(`^(?:` + openTag + `|` + closeTag + `|<!-->|<!--->|<!--[\s\S]*?-->|[<][?][\s\S]*?[?][>]|<![A-Za-z]+[^>]*>|<!\[CDATA\[[\s\S]*?\]\]>)`)
	entityRef     = regexp.MustCompile(`^&(?:#[xX][a-fA-F0-9]{1,6}|#[0-9]{1,7}|[A-Za-z][A-Za-z0-9]{1,31});`)
)

func (in *inliner) angle() {
	rest := in.text[in.pos:]
	start := in.pos
	// All three forms need a closing angle. Check the suffix only once,
	// even when a document contains thousands of unmatched '<' characters.
	if in.lastAngle == 0 {
		in.lastAngle = strings.LastIndexByte(in.text, '>')
	}
	if in.lastAngle <= start {
		in.lastAngle = -1
		in.textNode(start, start+1)
		in.pos++
		return
	}
	if m := autolinkURI.FindString(rest); m != "" {
		in.autolink(start, len(m), in.text[start+1:start+len(m)-1])
		return
	}
	if m := autolinkEmail.FindString(rest); m != "" {
		in.autolink(start, len(m), "mailto:"+in.text[start+1:start+len(m)-1])
		return
	}
	if m := rawHTML.FindString(rest); m != "" {
		in.add(in.p.alloc(Node{Kind: RawHTML, Span: in.s.span(start, start+len(m)), Literal: m}))
		in.pos += len(m)
		return
	}
	in.textNode(start, start+1)
	in.pos++
}

func (in *inliner) autolink(start, n int, dest string) {
	in.add(in.p.alloc(Node{Kind: Autolink, Span: in.s.span(start, start+n), Marker: in.s.span(start, start+1),
		Closer: in.s.span(start+n-1, start+n), Content: in.s.span(start+1, start+n-1),
		Literal: in.text[start+1 : start+n-1], Link: &LinkInfo{Destination: dest}}))
	in.pos += n
}

func (in *inliner) entity() {
	if m := entityRef.FindString(in.text[in.pos:]); m != "" {
		if lit, ok := decodeEntity(m); ok {
			n := in.add(in.p.alloc(Node{Kind: Text, Span: in.s.span(in.pos, in.pos+len(m)), Literal: lit}))
			n.Content = n.Span
			in.pos += len(m)
			return
		}
	}
	in.textNode(in.pos, in.pos+1)
	in.pos++
}

// decodeEntity decodes &name;, &#123; or &#x1F;.
func decodeEntity(e string) (string, bool) {
	if e[1] == '#' {
		var v uint64
		var err error
		if e[2] == 'x' || e[2] == 'X' {
			v, err = strconv.ParseUint(e[3:len(e)-1], 16, 32)
		} else {
			v, err = strconv.ParseUint(e[2:len(e)-1], 10, 32)
		}
		r := rune(v)
		if err != nil || v == 0 || v > unicode.MaxRune || r >= 0xD800 && r <= 0xDFFF {
			r = utf8.RuneError
		}
		return string(r), true
	}
	d := html.UnescapeString(e)
	if d == e || utf8.RuneCountInString(d) > 2 {
		return "", false
	}
	return d, true
}

// unescape decodes backslash escapes and entities.
func unescape(s string) string {
	if strings.IndexByte(s, '\\') < 0 && strings.IndexByte(s, '&') < 0 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '\\' && i+1 < len(s) && isASCIIPunct(s[i+1]):
			b.WriteByte(s[i+1])
			i++
		case c == '&':
			if m := entityRef.FindString(s[i:]); m != "" {
				if d, ok := decodeEntity(m); ok {
					b.WriteString(d)
					i += len(m) - 1
					continue
				}
			}
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// texDelimited recognizes MathJax delimiters before Markdown consumes the
// backslash as punctuation. Leave an unmatched opener to the usual parser.
func (in *inliner) texDelimited() bool {
	start := in.pos
	level, closer := 1, byte(')')
	switch peek(in.text, start+1) {
	case '[':
		level, closer = 2, ']'
	case '(':
	default:
		return false
	}
	if in.noTeX[level] {
		return false
	}
	for j := start + 2; j+1 < len(in.text); j++ {
		if in.text[j] != '\\' {
			continue
		}
		if in.text[j+1] == closer {
			if j == start+2 {
				return false
			}
			in.mathNode(start, start+2, j, level)
			return true
		}
		j++
	}
	in.noTeX[level] = true
	return false
}

// math parses $tex$ or $$tex$$ and reports whether it did.
func (in *inliner) math() bool {
	t, start := in.text, in.pos
	run := countRun(t[start:], '$')
	if run > 2 {
		return false
	}
	open := start + run
	if open >= len(t) || run == 1 && isSpaceRune(rune(t[open])) || in.noDollars[run] {
		return false
	}
	for j := open; j < len(t); j++ {
		switch t[j] {
		case '\\':
			j++
		case '$':
			r := countRun(t[j:], '$')
			if run == 2 && r >= 2 && j > open {
				in.mathNode(start, open, j, 2)
				return true
			}
			if run == 1 && r == 1 && !isSpaceRune(rune(t[j-1])) && (j+1 >= len(t) || t[j+1] < '0' || t[j+1] > '9') {
				in.mathNode(start, open, j, 1)
				return true
			}
			if run == 1 {
				// Do not consume the next opener while looking for a
				// matching price sign in "$5 or $10 for $x$".
				return false
			}
			j += r - 1
		}
	}
	// A closer does not depend on its opener, so no later opener of this
	// length can close either.
	in.noDollars[run] = true
	return false
}

func (in *inliner) mathNode(start, open, close, level int) {
	end := close + (open - start)
	in.add(in.p.alloc(Node{Kind: InlineMath, Level: level, Span: in.s.span(start, end), Marker: in.s.span(start, open),
		Closer: in.s.span(close, end), Content: in.s.span(open, close), Literal: in.text[open:close]}))
	in.pos = end
}

func isAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// autolinkBoundary reports whether a bare link may start after c.
func autolinkBoundary(c byte) bool {
	switch c {
	case ' ', '\t', '\n', '*', '_', '~', '(':
		return true
	}
	return false
}

func (in *inliner) textRun() {
	start := in.pos
	auto := in.p.options.Autolinks
	if auto && (start == 0 || autolinkBoundary(in.text[start-1])) && isAlnum(in.text[start]) {
		if n, dest := bareLink(in.text, start); n > 0 {
			in.add(in.p.alloc(Node{Kind: Autolink, Span: in.s.span(start, start+n), Content: in.s.span(start, start+n),
				Literal: in.text[start : start+n], Link: &LinkInfo{Destination: dest}}))
			in.pos += n
			return
		}
	}
	end := start + 1
	for end < len(in.text) {
		c := in.text[end]
		if in.special(c) {
			break
		}
		if auto && isAlnum(c) && autolinkBoundary(in.text[end-1]) {
			if n, _ := bareLink(in.text, end); n > 0 {
				break
			}
		}
		end++
	}
	in.textNode(start, end)
	in.pos = end
}

func hasPrefixFold(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

// bareLink matches a GitHub extended autolink at i: www.x, http(s)://x,
// mailto:, xmpp: or an email address. It returns its length and target.
func bareLink(t string, i int) (int, string) {
	rest := t[i:]
	var n int
	switch rest[0] | 0x20 {
	case 'w', 'h', 'm', 'x':
	default:
		goto email
	}
	switch {
	case hasPrefixFold(rest, "www."):
		d := domainLen(rest, false)
		if d == 0 {
			return 0, ""
		}
		n = linkPath(rest, d)
		return n, "http://" + rest[:n]
	case hasPrefixFold(rest, "http://"), hasPrefixFold(rest, "https://"):
		k := strings.Index(rest, "://") + 3
		d := domainLen(rest[k:], true)
		if d == 0 {
			return 0, ""
		}
		n = linkPath(rest, k+d)
		return n, rest[:n]
	case hasPrefixFold(rest, "mailto:"), hasPrefixFold(rest, "xmpp:"):
		k := strings.IndexByte(rest, ':') + 1
		m := emailLen(rest[k:])
		if m == 0 {
			return 0, ""
		}
		n = k + m
		if strings.HasPrefix(strings.ToLower(rest), "xmpp:") && n < len(rest) && rest[n] == '/' {
			j := n + 1
			for j < len(rest) && (isAlnum(rest[j]) || rest[j] == '@' || rest[j] == '.') {
				j++
			}
			n = j
		}
		return n, rest[:n]
	}
email:
	if strings.IndexByte(rest[:min(len(rest), 256)], '@') < 0 {
		return 0, ""
	}
	m := emailLen(rest)
	if m == 0 {
		return 0, ""
	}
	return m, "mailto:" + rest[:m]
}

// domainLen measures a domain: segments of letters, digits, _ and -
// joined by dots, with no _ in the last two segments. A short domain may
// have no dot.
func domainLen(s string, short bool) int {
	n, dots := 0, 0
scan:
	for ; n < len(s); n++ {
		switch c := s[n]; {
		case c == '.':
			if n == 0 || s[n-1] == '.' {
				break scan
			}
			dots++
		case c == '_', c == '-', c >= 0x80, isAlnum(c):
		default:
			break scan
		}
	}
	if n > 0 && s[n-1] == '.' {
		n--
		dots--
	}
	if n == 0 || dots == 0 && !short {
		return 0
	}
	// No underscore in the last two segments.
	from := strings.LastIndexByte(s[:n], '.')
	if from > 0 {
		from = strings.LastIndexByte(s[:from], '.')
	}
	if strings.IndexByte(s[max(from, 0):n], '_') >= 0 {
		return 0
	}
	return n
}

// linkPath extends a bare link from n over its path and trims trailing
// punctuation that is not part of it.
func linkPath(s string, n int) int {
	var balance [3]int
	for n < len(s) && s[n] != '<' && !isSpaceRune(rune(s[n])) {
		if i := strings.IndexByte("([{", s[n]); i >= 0 {
			balance[i]++
		} else if i := strings.IndexByte(")]}", s[n]); i >= 0 {
			balance[i]--
		}
		n++
	}
	for n > 0 {
		c := s[n-1]
		switch {
		case strings.IndexByte("?!.,:*_~'\"", c) >= 0:
			n--
			continue
		case c == ')' || c == ']' || c == '}':
			i := strings.IndexByte(")]}", c)
			if balance[i] < 0 {
				balance[i]++
				n--
				continue
			}
		case c == ';':
			j := n - 2
			for j >= 0 && isAlnum(s[j]) {
				j--
			}
			if j >= 0 && j < n-2 && s[j] == '&' {
				n = j
				continue
			}
		}
		break
	}
	return n
}

// emailLen measures an email address at the start of s.
func emailLen(s string) int {
	n := 0
	for n < len(s) && (isAlnum(s[n]) || strings.IndexByte(".+-_", s[n]) >= 0) {
		n++
	}
	if n == 0 || n >= len(s) || s[n] != '@' {
		return 0
	}
	n++
	start, dots := n, 0
	for n < len(s) && (isAlnum(s[n]) || strings.IndexByte(".-_", s[n]) >= 0) {
		if s[n] == '.' {
			if n+1 >= len(s) || !isAlnum(s[n+1]) && s[n+1] != '-' && s[n+1] != '_' {
				break
			}
			dots++
		}
		n++
	}
	if n == start || dots == 0 {
		return 0
	}
	if c := s[n-1]; c == '-' || c == '_' {
		return 0
	}
	return n
}

// resolveDefinitions takes link reference definitions from the start of a
// paragraph and puts them before it.
func (p *parser) resolveDefinitions(par *Node) {
	st := par.st()
	if len(st.lines) == 0 || st.lines[0].Pad > 0 || peek(p.src, st.lines[0].Start) != '[' {
		return
	}
	s := newSubject(p.src, st.lines, false)
	t := s.text
	pos, used := 0, 0
	parent := par.Parent
	for pos < len(t) && t[pos] == '[' {
		n, def := p.definition(s, pos)
		if n == 0 {
			break
		}
		lines := strings.Count(t[pos:pos+n], "\n")
		if t[pos+n-1] != '\n' {
			lines++
		}
		def.state = &blockState{startLine: st.startLine + used, endLine: st.startLine + used + lines - 1}
		// The paragraph is the last child while it is open.
		for i, c := range slices.Backward(parent.Children) {
			if c == par {
				parent.Children = append(parent.Children, nil)
				copy(parent.Children[i+1:], parent.Children[i:])
				parent.Children[i] = def
				def.Parent = parent
				break
			}
		}
		used += lines
		pos += n
	}
	if used > 0 {
		st.lines = st.lines[used:]
		st.startLine += used
		if len(st.lines) > 0 {
			par.Start = st.lines[0].Start
		}
	}
}

// definition parses [label]: destination "title" at pos.
func (p *parser) definition(s *subject, pos int) (int, *Node) {
	t := s.text
	start := pos
	n := linkLabel(t, pos)
	if n == 0 {
		return 0, nil
	}
	label := t[pos : pos+n]
	pos += n
	if peek(t, pos) != ':' {
		return 0, nil
	}
	pos = spnl(t, pos+1)
	ds, de, next, ok := linkDestination(t, pos)
	if !ok || ds == de && peek(t, ds-1) != '<' {
		return 0, nil
	}
	pos = next
	before := pos
	pos = spnl(t, pos)
	def := p.alloc(Node{Kind: LinkDefinition, Link: &LinkInfo{Label: s.span(start, start+n), Dest: s.span(ds, de), Destination: unescape(t[ds:de])}})
	titled := false
	if pos != before {
		if ts, te, n2, ok := linkTitle(t, pos); ok {
			def.Link.Title, def.Link.TitleText = s.span(ts, te), unescape(t[ts:te])
			titled, pos = true, n2
		}
	}
	if !titled {
		pos = before
	}
	end := lineRest(t, pos)
	if end < 0 {
		if !titled {
			return 0, nil
		}
		def.Link.Title, def.Link.TitleText = Span{}, ""
		pos = before
		if end = lineRest(t, pos); end < 0 {
			return 0, nil
		}
	}
	key := normalizeLabel(label)
	if strings.TrimSpace(key) == "" {
		return 0, nil
	}
	stop := end
	if stop > start && t[stop-1] == '\n' {
		stop--
	}
	def.Span = s.span(start, stop)
	def.Literal = key
	if _, dup := p.refs[key]; !dup {
		p.refs[key] = def
	}
	return end - start, def
}

// lineRest skips spaces to the end of the line and returns the offset after
// it, or -1 when other text follows.
func lineRest(t string, i int) int {
	for i < len(t) && (t[i] == ' ' || t[i] == '\t') {
		i++
	}
	if i == len(t) {
		return i
	}
	if t[i] == '\n' {
		return i + 1
	}
	return -1
}
