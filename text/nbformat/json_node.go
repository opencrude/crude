package nbformat

import (
	"fmt"
	"strings"
	"unicode/utf16"
	"unicode/utf8"
)

// MaxSize is the largest notebook, in bytes, that Parse accepts.
const MaxSize = 64 << 20

// MaxDepth is the deepest nesting of JSON arrays and objects that Parse
// accepts.
const MaxDepth = 512

type kind uint8

const (
	kindNull kind = iota
	kindFalse
	kindTrue
	kindNumber
	kindString
	kindArray
	kindObject
)

// node is one JSON value. Scalars parsed from a document keep their original
// token text in raw, so an unchanged value is written back byte for byte.
type node struct {
	kind    kind
	dirty   bool   // an Object view changed this object (set on the view's root)
	decoded bool   // str holds the decoded string
	raw     string // original token of a number or string; empty when synthesized
	str     string // decoded string value
	pairs   []pair
	items   []*node
}

type pair struct {
	key    string
	keyRaw string // original key token, quotes included; empty when synthesized
	val    *node
}

// Shared immutable literal nodes.
var (
	nullNode  = &node{kind: kindNull}
	trueNode  = &node{kind: kindTrue}
	falseNode = &node{kind: kindFalse}
)

func stringNode(s string) *node { return &node{kind: kindString, str: s, decoded: true} }

func numberNode(raw string) *node { return &node{kind: kindNumber, raw: raw} }

func objectNode(pairs []pair) *node { return &node{kind: kindObject, pairs: pairs} }

func arrayNode(items []*node) *node { return &node{kind: kindArray, items: items} }

// text returns the decoded value of a string node.
func (n *node) text() string {
	if !n.decoded {
		n.str = decodeString(n.raw)
		n.decoded = true
	}
	return n.str
}

// lookup returns the value of key in an object node. Like Python's json
// module, the last of duplicate keys wins.
func (n *node) lookup(key string) *node {
	if n == nil {
		return nil
	}
	for i := len(n.pairs) - 1; i >= 0; i-- {
		if n.pairs[i].key == key {
			return n.pairs[i].val
		}
	}
	return nil
}

// stringList reports whether n is an array that holds only strings.
func (n *node) stringList() bool {
	if n.kind != kindArray {
		return false
	}
	for _, it := range n.items {
		if it.kind != kindString {
			return false
		}
	}
	return true
}

// joined returns the text of a string node or of a list of string lines.
func (n *node) joined() string {
	if n.kind == kindString {
		return n.text()
	}
	switch len(n.items) {
	case 0:
		return ""
	case 1:
		return n.items[0].text()
	}
	size := 0
	for _, it := range n.items {
		size += len(it.text())
	}
	var b strings.Builder
	b.Grow(size)
	for _, it := range n.items {
		b.WriteString(it.str)
	}
	return b.String()
}

// clone returns a deep copy of n. Literal and scalar nodes are immutable
// apart from their decode cache, so they are shared.
func (n *node) clone() *node {
	if n == nil {
		return nil
	}
	switch n.kind {
	case kindObject:
		pairs := make([]pair, len(n.pairs))
		for i, p := range n.pairs {
			pairs[i] = pair{key: p.key, keyRaw: p.keyRaw, val: p.val.clone()}
		}
		return objectNode(pairs)
	case kindArray:
		items := make([]*node, len(n.items))
		for i, it := range n.items {
			items[i] = it.clone()
		}
		return arrayNode(items)
	}
	return n
}

// detection collects formatting evidence while a document is parsed.
type detection struct {
	openWS, keySep, commaWS         string
	haveOpen, haveKeySep, haveComma bool

	rawNonASCII, escNonASCII bool
	rawHTML, escHTML         bool
	rawSlash, escSlash       bool
	upperHex, lowerHex       bool

	unsorted, multiKey bool
}

// parser is a strict JSON parser that keeps original token text. It also
// accepts NaN, Infinity and -Infinity, which Python's json module writes.
type parser struct {
	src     string
	pos     int
	depth   int
	keepRaw bool
	slab    []node
	items   []*node
	pairs   []pair
	det     detection
}

type syntaxError struct {
	offset int
	msg    string
}

func (e *syntaxError) Error() string {
	return fmt.Sprintf("invalid JSON at byte %d: %s", e.offset, e.msg)
}

func (p *parser) errorf(format string, args ...any) error {
	return &syntaxError{offset: p.pos, msg: fmt.Sprintf(format, args...)}
}

func (p *parser) newNode(k kind) *node {
	if len(p.slab) == cap(p.slab) {
		p.slab = make([]node, 0, 1024)
	}
	p.slab = p.slab[:len(p.slab)+1]
	n := &p.slab[len(p.slab)-1]
	n.kind = k
	return n
}

// parseJSON parses a complete value from src for use outside a document
// (kernel messages and values given to setters): strings are decoded and
// do not keep their original token.
func parseJSON(src string) (*node, error) {
	if len(src) > MaxSize {
		return nil, fmt.Errorf("JSON value is larger than %d bytes", MaxSize)
	}
	if !utf8.ValidString(src) {
		return nil, fmt.Errorf("JSON value is not valid UTF-8")
	}
	p := &parser{src: src}
	n, err := p.document()
	if err != nil {
		return nil, err
	}
	return n, nil
}

// document parses one value surrounded only by whitespace.
func (p *parser) document() (*node, error) {
	p.skipWS()
	n, err := p.value()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	if p.pos != len(p.src) {
		return nil, p.errorf("unexpected data after the value")
	}
	return n, nil
}

func (p *parser) skipWS() int {
	start := p.pos
	for p.pos < len(p.src) {
		switch p.src[p.pos] {
		case ' ', '\t', '\n', '\r':
			p.pos++
		default:
			return start
		}
	}
	return start
}

func (p *parser) value() (*node, error) {
	if p.pos >= len(p.src) {
		return nil, p.errorf("unexpected end of data")
	}
	switch c := p.src[p.pos]; {
	case c == '{':
		return p.object()
	case c == '[':
		return p.array()
	case c == '"':
		return p.stringValue()
	case c == 't':
		return p.literal("true", trueNode)
	case c == 'f':
		return p.literal("false", falseNode)
	case c == 'n':
		return p.literal("null", nullNode)
	case c == 'N':
		return p.numberLiteral("NaN")
	case c == 'I':
		return p.numberLiteral("Infinity")
	case c == '-' || (c >= '0' && c <= '9'):
		return p.number()
	default:
		return nil, p.errorf("unexpected character %q", c)
	}
}

func (p *parser) literal(word string, n *node) (*node, error) {
	if !strings.HasPrefix(p.src[p.pos:], word) {
		return nil, p.errorf("invalid literal")
	}
	p.pos += len(word)
	return n, nil
}

func (p *parser) numberLiteral(word string) (*node, error) {
	start := p.pos
	if !strings.HasPrefix(p.src[p.pos:], word) {
		return nil, p.errorf("invalid literal")
	}
	p.pos += len(word)
	n := p.newNode(kindNumber)
	n.raw = p.src[start:p.pos]
	return n, nil
}

func (p *parser) number() (*node, error) {
	start := p.pos
	s := p.src
	if s[p.pos] == '-' {
		p.pos++
		if strings.HasPrefix(s[p.pos:], "Infinity") {
			p.pos += len("Infinity")
			n := p.newNode(kindNumber)
			n.raw = s[start:p.pos]
			return n, nil
		}
	}
	switch {
	case p.pos < len(s) && s[p.pos] == '0':
		p.pos++
	case p.pos < len(s) && s[p.pos] >= '1' && s[p.pos] <= '9':
		for p.pos < len(s) && s[p.pos] >= '0' && s[p.pos] <= '9' {
			p.pos++
		}
	default:
		return nil, p.errorf("invalid number")
	}
	if p.pos < len(s) && s[p.pos] == '.' {
		p.pos++
		if !p.digits() {
			return nil, p.errorf("invalid number")
		}
	}
	if p.pos < len(s) && (s[p.pos] == 'e' || s[p.pos] == 'E') {
		p.pos++
		if p.pos < len(s) && (s[p.pos] == '+' || s[p.pos] == '-') {
			p.pos++
		}
		if !p.digits() {
			return nil, p.errorf("invalid number")
		}
	}
	n := p.newNode(kindNumber)
	n.raw = s[start:p.pos]
	return n, nil
}

func (p *parser) digits() bool {
	start := p.pos
	for p.pos < len(p.src) && p.src[p.pos] >= '0' && p.src[p.pos] <= '9' {
		p.pos++
	}
	return p.pos > start
}

func (p *parser) enter() error {
	p.depth++
	if p.depth > MaxDepth {
		return p.errorf("nesting is deeper than %d levels", MaxDepth)
	}
	return nil
}

func (p *parser) object() (*node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	p.pos++
	ws := p.skipWS()
	if !p.det.haveOpen {
		p.det.openWS, p.det.haveOpen = p.src[ws:p.pos], true
	}
	n := p.newNode(kindObject)
	if p.pos < len(p.src) && p.src[p.pos] == '}' {
		p.pos++
		p.depth--
		return n, nil
	}
	base := len(p.pairs)
	for {
		if p.pos >= len(p.src) || p.src[p.pos] != '"' {
			return nil, p.errorf("expected a string key")
		}
		keyRaw, esc, err := p.scanString()
		if err != nil {
			return nil, err
		}
		key := keyRaw[1 : len(keyRaw)-1]
		if esc {
			key = decodeString(keyRaw)
		}
		sep := p.skipWS()
		if p.pos >= len(p.src) || p.src[p.pos] != ':' {
			return nil, p.errorf("expected ':' after an object key")
		}
		p.pos++
		p.skipWS()
		if !p.det.haveKeySep {
			p.det.keySep, p.det.haveKeySep = p.src[sep:p.pos], true
		}
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		if !p.keepRaw {
			keyRaw = ""
		}
		p.pairs = append(p.pairs, pair{key: key, keyRaw: keyRaw, val: val})
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, p.errorf("unexpected end of data in an object")
		}
		if c := p.src[p.pos]; c == ',' {
			p.pos++
			ws := p.skipWS()
			if !p.det.haveComma {
				p.det.commaWS, p.det.haveComma = p.src[ws:p.pos], true
			}
			continue
		} else if c == '}' {
			p.pos++
			break
		}
		return nil, p.errorf("expected ',' or '}' in an object")
	}
	pairs := make([]pair, len(p.pairs)-base)
	copy(pairs, p.pairs[base:])
	clear(p.pairs[base:])
	p.pairs = p.pairs[:base]
	if len(pairs) > 1 {
		p.det.multiKey = true
		if !p.det.unsorted {
			for i := 1; i < len(pairs); i++ {
				if pairs[i-1].key > pairs[i].key {
					p.det.unsorted = true
					break
				}
			}
		}
	}
	n.pairs = pairs
	p.depth--
	return n, nil
}

func (p *parser) array() (*node, error) {
	if err := p.enter(); err != nil {
		return nil, err
	}
	p.pos++
	ws := p.skipWS()
	if !p.det.haveOpen {
		p.det.openWS, p.det.haveOpen = p.src[ws:p.pos], true
	}
	n := p.newNode(kindArray)
	if p.pos < len(p.src) && p.src[p.pos] == ']' {
		p.pos++
		p.depth--
		return n, nil
	}
	base := len(p.items)
	for {
		val, err := p.value()
		if err != nil {
			return nil, err
		}
		p.items = append(p.items, val)
		p.skipWS()
		if p.pos >= len(p.src) {
			return nil, p.errorf("unexpected end of data in an array")
		}
		if c := p.src[p.pos]; c == ',' {
			p.pos++
			ws := p.skipWS()
			if !p.det.haveComma {
				p.det.commaWS, p.det.haveComma = p.src[ws:p.pos], true
			}
			continue
		} else if c == ']' {
			p.pos++
			break
		}
		return nil, p.errorf("expected ',' or ']' in an array")
	}
	items := make([]*node, len(p.items)-base)
	copy(items, p.items[base:])
	clear(p.items[base:])
	p.items = p.items[:base]
	n.items = items
	p.depth--
	return n, nil
}

func (p *parser) stringValue() (*node, error) {
	raw, esc, err := p.scanString()
	if err != nil {
		return nil, err
	}
	n := p.newNode(kindString)
	switch {
	case !esc:
		n.str, n.decoded = raw[1:len(raw)-1], true
	case !p.keepRaw:
		n.str, n.decoded = decodeString(raw), true
	}
	if p.keepRaw {
		n.raw = raw
	}
	return n, nil
}

// scanString finds the end of the string token at p.pos, validates it and
// records escape style evidence. It reports whether the token has escapes.
func (p *parser) scanString() (raw string, esc bool, err error) {
	s := p.src
	start := p.pos
	i := p.pos + 1
	for {
		j := strings.IndexByte(s[i:], '"')
		if j < 0 {
			p.pos = start
			return "", false, p.errorf("unterminated string")
		}
		seg := s[i : i+j]
		k := strings.IndexByte(seg, '\\')
		if k < 0 {
			if err := p.checkSegment(seg, i); err != nil {
				return "", false, err
			}
			p.pos = i + j + 1
			return s[start:p.pos], esc, nil
		}
		if err := p.checkSegment(seg[:k], i); err != nil {
			return "", false, err
		}
		esc = true
		e := i + k + 1
		if e >= len(s) {
			p.pos = start
			return "", false, p.errorf("unterminated string")
		}
		switch s[e] {
		case '"', '\\', 'b', 'f', 'n', 'r', 't':
			i = e + 1
		case '/':
			p.det.escSlash = true
			i = e + 1
		case 'u':
			if e+5 > len(s) {
				p.pos = e
				return "", false, p.errorf("invalid \\u escape")
			}
			r, ok := hex4(s[e+1 : e+5])
			if !ok {
				p.pos = e
				return "", false, p.errorf("invalid \\u escape")
			}
			for _, c := range []byte(s[e+1 : e+5]) {
				if c >= 'a' && c <= 'f' {
					p.det.lowerHex = true
				} else if c >= 'A' && c <= 'F' {
					p.det.upperHex = true
				}
			}
			switch {
			case r >= 0x80:
				p.det.escNonASCII = true
			case r == '<' || r == '>' || r == '&':
				p.det.escHTML = true
			}
			i = e + 5
		default:
			p.pos = e
			return "", false, p.errorf("invalid escape character %q", s[e])
		}
	}
}

// checkSegment rejects raw control characters and records raw characters
// that some writers escape.
func (p *parser) checkSegment(seg string, offset int) error {
	for i := 0; i < len(seg); i++ {
		c := seg[i]
		if c >= 0x20 && c < 0x80 && c != '<' && c != '>' && c != '&' && c != '/' {
			continue
		}
		switch {
		case c < 0x20:
			p.pos = offset + i
			return p.errorf("control character in a string")
		case c >= 0x80:
			p.det.rawNonASCII = true
		case c == '/':
			p.det.rawSlash = true
		default:
			p.det.rawHTML = true
		}
	}
	return nil
}

func hex4(s string) (rune, bool) {
	var r rune
	for i := 0; i < 4; i++ {
		c := s[i]
		switch {
		case c >= '0' && c <= '9':
			r = r<<4 | rune(c-'0')
		case c >= 'a' && c <= 'f':
			r = r<<4 | rune(c-'a'+10)
		case c >= 'A' && c <= 'F':
			r = r<<4 | rune(c-'A'+10)
		default:
			return 0, false
		}
	}
	return r, true
}

// decodeString decodes a validated JSON string token, quotes included. A
// lone surrogate decodes to U+FFFD.
func decodeString(raw string) string {
	s := raw[1 : len(raw)-1]
	i := strings.IndexByte(s, '\\')
	if i < 0 {
		return s
	}
	b := make([]byte, 0, len(s))
	b = append(b, s[:i]...)
	for i < len(s) {
		c := s[i]
		if c != '\\' {
			j := strings.IndexByte(s[i:], '\\')
			if j < 0 {
				b = append(b, s[i:]...)
				break
			}
			b = append(b, s[i:i+j]...)
			i += j
			continue
		}
		i++
		switch s[i] {
		case 'b':
			b = append(b, '\b')
		case 'f':
			b = append(b, '\f')
		case 'n':
			b = append(b, '\n')
		case 'r':
			b = append(b, '\r')
		case 't':
			b = append(b, '\t')
		case 'u':
			r, _ := hex4(s[i+1 : i+5])
			i += 4
			if utf16.IsSurrogate(r) {
				dec := utf8.RuneError
				if i+7 <= len(s) && s[i+1] == '\\' && s[i+2] == 'u' {
					if r2, ok := hex4(s[i+3 : i+7]); ok {
						if d := utf16.DecodeRune(r, r2); d != utf8.RuneError {
							dec = d
							i += 6
						}
					}
				}
				r = dec
			}
			b = utf8.AppendRune(b, r)
		default: // '"', '\\', '/'
			b = append(b, s[i])
		}
		i++
	}
	return string(b)
}
