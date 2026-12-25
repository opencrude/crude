// Package mathtext writes LaTeX math as Unicode text. The converter reads
// the math subset that notebooks and Markdown use (Greek letters,
// operators, scripts, fractions, roots, big operators with limits, fonts,
// delimiters and matrix environments) and writes it as Unicode text. Inline
// math is one row. Display math may stack fractions, limits and matrices on
// several rows. Math that the converter cannot read keeps its source text:
// the caller shows the source instead.
package mathtext

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/tui/rendering"
)

// Math limits.
const (
	// maxMathBytes is the longest math source that the converter reads.
	maxMathBytes = 16 << 10
	// maxMathDepth bounds nested groups and unbraced command arguments.
	maxMathDepth = 48
	// maxMathRows is the tallest display box that it makes.
	maxMathRows = 64
)

var errMath = errors.New("math cannot be read")

// mathClass is the TeX class of an item, which sets the spaces around it.
type mathClass uint8

const (
	mathOrd mathClass = iota
	mathOp            // a big operator or a function name such as sin
	mathBin           // a binary operator such as +
	mathRel           // a relation such as =
	mathOpen
	mathClose
	mathPunct
	mathSpace // an explicit space
)

type texKind uint8

const (
	texAtom texKind = iota
	texGroup
	texFrac
	texBinom
	texSqrt
	texScripts
	texDelims  // \left … \right
	texGrid    // a matrix or alignment environment
	texAccent  // a combining mark on its body
	texOverset // a: the body; b: the text above (or below with under)
	texPhantom // spaces as wide as the body
)

// texNode is one parsed math item.
type texNode struct {
	kind  texKind
	text  string // atom text, accent mark, or delimiter of texDelims
	class mathClass
	// limits puts the scripts of a big operator above and below it in
	// display math.
	limits bool
	kids   []*texNode
	a, b   *texNode // frac: num, den; sqrt: body, index; scripts: base
	sub    *texNode
	sup    *texNode
	open   string
	close  string
	under  bool
	rows   [][]*texNode
	// align gives the column alignment of a grid: 'c', 'l' or 'r' for each
	// column, repeated; "rl" alternates as an aligned environment does.
	align string
	gap   int
}

// texParser reads LaTeX math source.
type texParser struct {
	src   string
	pos   int
	depth int
}

// ToUnicode converts LaTeX math to rows of text. Inline math gives one
// row. ok is false when the source uses something the converter cannot
// read.
func ToUnicode(src string, display bool) (rows []string, ok bool) {
	if len(src) > maxMathBytes || strings.TrimSpace(src) == "" {
		return nil, false
	}
	p := &texParser{src: src}
	nodes, err := p.parseRows(true)
	if err != nil || p.pos < len(p.src) {
		return nil, false
	}
	var box mathBox
	if len(nodes) == 1 {
		box, err = layoutSeq(nodes[0], layoutCtx{display: display})
	} else {
		// Rows split by \\ outside an environment.
		box, err = layoutNode(&texNode{kind: texGrid, rows: rowsOf(nodes), align: "c", gap: 0},
			layoutCtx{display: display})
	}
	if err != nil {
		return nil, false
	}
	if !display && len(box.rows) != 1 {
		return nil, false
	}
	out := make([]string, len(box.rows))
	for i, row := range box.rows {
		out[i] = strings.TrimRight(row, " ")
	}
	// Remove empty rows at the top and bottom.
	for len(out) > 1 && out[0] == "" {
		out = out[1:]
	}
	for len(out) > 1 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}
	return out, true
}

func rowsOf(seqs [][]*texNode) [][]*texNode {
	rows := make([][]*texNode, len(seqs))
	for i, seq := range seqs {
		rows[i] = []*texNode{{kind: texGroup, kids: seq}}
	}
	return rows
}

// --- Parser ---

func (p *texParser) eof() bool { return p.pos >= len(p.src) }

func (p *texParser) skipSpace() {
	for p.pos < len(p.src) {
		c := p.src[p.pos]
		switch c {
		case ' ', '\t', '\n', '\r':
			p.pos++
		case '%':
			for p.pos < len(p.src) && p.src[p.pos] != '\n' {
				p.pos++
			}
		default:
			return
		}
	}
}

// peekCommand returns the command name at the read position ("" when the
// next token is not a command). A control symbol such as \, gives ",".
func (p *texParser) peekCommand() string {
	if p.pos >= len(p.src) || p.src[p.pos] != '\\' {
		return ""
	}
	end := p.pos + 1
	for end < len(p.src) && isLetter(p.src[end]) {
		end++
	}
	if end == p.pos+1 && end < len(p.src) {
		_, size := utf8.DecodeRuneInString(p.src[end:])
		return p.src[end : end+size]
	}
	return p.src[p.pos+1 : end]
}

func isLetter(c byte) bool { return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' }

// readCommand reads the command at the read position.
func (p *texParser) readCommand() string {
	name := p.peekCommand()
	p.pos += 1 + len(name)
	return name
}

// atStop reports a token that ends a sequence: }, &, \\, \right, \end or
// \middle.
func (p *texParser) atStop() bool {
	if p.eof() {
		return true
	}
	switch p.src[p.pos] {
	case '}', '&':
		return true
	case '\\':
		switch p.peekCommand() {
		case "\\", "right", "end", "middle", "cr":
			return true
		}
	}
	return false
}

// parseRows reads sequences split by \\ (and by & when cells is true, as
// one sequence per row) until the end of the source or a closing token.
func (p *texParser) parseRows(top bool) ([][]*texNode, error) {
	var rows [][]*texNode
	for {
		seq, err := p.parseSeq()
		if err != nil {
			return nil, err
		}
		rows = append(rows, seq)
		p.skipSpace()
		if p.eof() {
			return rows, nil
		}
		switch {
		case p.src[p.pos] == '&':
			if top {
				// & outside an environment: TeX would fail.
				return nil, errMath
			}
			return rows, nil
		case p.peekCommand() == "\\" || p.peekCommand() == "cr":
			p.readCommand()
			p.skipOptional()
		default:
			return rows, nil
		}
	}
}

// skipOptional skips an optional [..] argument, as after \\.
func (p *texParser) skipOptional() {
	p.skipSpace()
	if p.pos < len(p.src) && p.src[p.pos] == '[' {
		if end := strings.IndexByte(p.src[p.pos:], ']'); end >= 0 {
			p.pos += end + 1
		}
	}
}

// parseSeq reads atoms and their scripts until a closing token.
func (p *texParser) parseSeq() ([]*texNode, error) {
	p.depth++
	defer func() { p.depth-- }()
	if p.depth > maxMathDepth {
		return nil, errMath
	}
	var seq []*texNode
	for {
		p.skipSpace()
		if p.atStop() {
			return seq, nil
		}
		c := p.src[p.pos]
		if c == '^' || c == '_' || c == '\'' {
			// Scripts with no base attach to an empty atom.
			var base *texNode
			if n := len(seq); n > 0 {
				base = seq[n-1]
				seq = seq[:n-1]
			} else {
				base = &texNode{kind: texAtom}
			}
			node, err := p.parseScripts(base)
			if err != nil {
				return nil, err
			}
			seq = append(seq, node)
			continue
		}
		node, err := p.parseAtom()
		if err != nil {
			return nil, err
		}
		if node == nil {
			continue
		}
		if node.kind == texAtom && node.text == "\x00limits" {
			if n := len(seq); n > 0 {
				seq[n-1].limits = true
			}
			continue
		}
		if node.kind == texAtom && node.text == "\x00nolimits" {
			if n := len(seq); n > 0 {
				seq[n-1].limits = false
			}
			continue
		}
		seq = append(seq, node)
	}
}

// parseScripts reads the ^, _ and ' marks after base.
func (p *texParser) parseScripts(base *texNode) (*texNode, error) {
	node := &texNode{kind: texScripts, a: base, limits: base.limits}
	if base.kind == texScripts {
		node = base
	}
	for {
		p.skipSpace()
		if p.eof() {
			return node, nil
		}
		switch c := p.src[p.pos]; c {
		case '\'':
			p.pos++
			prime := &texNode{kind: texAtom, text: "′"}
			if node.sup == nil {
				node.sup = &texNode{kind: texGroup}
			}
			node.sup = &texNode{kind: texGroup, kids: append(flatKids(node.sup), prime)}
		case '^', '_':
			p.pos++
			arg, err := p.parseArg()
			if err != nil {
				return nil, err
			}
			if c == '^' {
				if node.sup != nil && !onlyPrimes(node.sup) {
					return nil, errMath // double superscript
				}
				if node.sup != nil {
					arg = &texNode{kind: texGroup, kids: append(flatKids(node.sup), arg)}
				}
				node.sup = arg
			} else {
				if node.sub != nil {
					return nil, errMath // double subscript
				}
				node.sub = arg
			}
		default:
			return node, nil
		}
	}
}

func flatKids(n *texNode) []*texNode {
	if n.kind == texGroup {
		// The parser owns this group and replaces it on append. Reuse its
		// storage instead of copying the entire run for each new prime.
		return n.kids
	}
	return []*texNode{n}
}

func onlyPrimes(n *texNode) bool {
	for _, k := range flatKids(n) {
		if k.kind != texAtom || k.text != "′" {
			return false
		}
	}
	return true
}

// parseArg reads one argument: a {group} or a single token.
func (p *texParser) parseArg() (*texNode, error) {
	p.skipSpace()
	if p.eof() {
		return nil, errMath
	}
	if p.src[p.pos] == '{' {
		return p.parseGroup()
	}
	if p.atStop() {
		return nil, errMath
	}
	if p.src[p.pos] == '\\' {
		node, err := p.parseNestedAtom()
		if err != nil {
			return nil, err
		}
		if node == nil {
			return &texNode{kind: texGroup}, nil
		}
		return node, nil
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	return charAtom(r)
}

// Unbraced command arguments recurse without going through parseSeq.
func (p *texParser) parseNestedAtom() (*texNode, error) {
	if p.depth >= maxMathDepth {
		return nil, errMath
	}
	p.depth++
	node, err := p.parseAtom()
	p.depth--
	return node, err
}

// parseGroup reads {…}.
func (p *texParser) parseGroup() (*texNode, error) {
	if p.eof() || p.src[p.pos] != '{' {
		return nil, errMath
	}
	p.pos++
	seq, err := p.parseSeq()
	if err != nil {
		return nil, err
	}
	if p.eof() || p.src[p.pos] != '}' {
		return nil, errMath
	}
	p.pos++
	return &texNode{kind: texGroup, kids: seq}, nil
}

// rawGroup reads {…} as text, for \text and environment names.
func (p *texParser) rawGroup() (string, error) {
	p.skipSpace()
	if p.eof() {
		return "", errMath
	}
	if p.src[p.pos] != '{' {
		r, size := utf8.DecodeRuneInString(p.src[p.pos:])
		p.pos += size
		return string(r), nil
	}
	depth := 0
	start := p.pos + 1
	for i := p.pos; i < len(p.src); i++ {
		switch p.src[i] {
		case '\\':
			i++
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				p.pos = i + 1
				return p.src[start:i], nil
			}
		}
	}
	return "", errMath
}

// parseAtom reads one atom. It returns nil for a command that shows
// nothing.
func (p *texParser) parseAtom() (*texNode, error) {
	c := p.src[p.pos]
	switch {
	case c == '{':
		return p.parseGroup()
	case c == '\\':
		return p.parseCommand(p.readCommand())
	case c >= '0' && c <= '9' || c == '.' && p.pos+1 < len(p.src) && p.src[p.pos+1] >= '0' && p.src[p.pos+1] <= '9':
		start := p.pos
		for p.pos < len(p.src) && (p.src[p.pos] >= '0' && p.src[p.pos] <= '9' || p.src[p.pos] == '.' &&
			p.pos+1 < len(p.src) && p.src[p.pos+1] >= '0' && p.src[p.pos+1] <= '9') {
			p.pos++
		}
		return &texNode{kind: texAtom, text: p.src[start:p.pos]}, nil
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	return charAtom(r)
}

// charAtom is the atom of one source character.
func charAtom(r rune) (*texNode, error) {
	atom := func(text string, class mathClass) (*texNode, error) {
		return &texNode{kind: texAtom, text: text, class: class}, nil
	}
	switch r {
	case '+':
		return atom("+", mathBin)
	case '-':
		return atom("−", mathBin)
	case '*':
		return atom("∗", mathBin)
	case '=', '<', '>', ':':
		return atom(string(r), mathRel)
	case ',', ';':
		return atom(string(r), mathPunct)
	case '(', '[':
		return atom(string(r), mathOpen)
	case ')', ']':
		return atom(string(r), mathClose)
	case '~':
		return atom(" ", mathSpace)
	case '#', '$', '}', '&', '^', '_', '\\':
		return nil, errMath
	}
	if r == utf8.RuneError || unicode.IsControl(r) {
		return nil, errMath
	}
	return atom(string(r), mathOrd)
}

// parseCommand reads the arguments of a command and returns its atom.
func (p *texParser) parseCommand(name string) (*texNode, error) {
	if sym, ok := texSymbols[name]; ok {
		return &texNode{kind: texAtom, text: sym.text, class: sym.class, limits: sym.limits}, nil
	}
	if fn, ok := texFunctions[name]; ok {
		return &texNode{kind: texAtom, text: name, class: mathOp, limits: fn}, nil
	}
	if text, ok := texSpaces[name]; ok {
		if text == "" {
			return nil, nil
		}
		return &texNode{kind: texAtom, text: text, class: mathSpace}, nil
	}
	if texIgnored[name] {
		return nil, nil
	}
	if font, ok := texFonts[name]; ok {
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		mapAtoms(arg, font)
		return &texNode{kind: texGroup, kids: []*texNode{arg}}, nil
	}
	if mark, ok := texAccents[name]; ok {
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texAccent, text: mark, a: arg}, nil
	}
	switch name {
	case "limits":
		return &texNode{kind: texAtom, text: "\x00limits"}, nil
	case "nolimits":
		return &texNode{kind: texAtom, text: "\x00nolimits"}, nil
	case "frac", "dfrac", "tfrac", "cfrac":
		num, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		den, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texFrac, a: num, b: den}, nil
	case "binom", "dbinom", "tbinom", "choose":
		if name == "choose" {
			return nil, errMath
		}
		top, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		bottom, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texBinom, a: top, b: bottom}, nil
	case "sqrt":
		var index *texNode
		p.skipSpace()
		if p.pos < len(p.src) && p.src[p.pos] == '[' {
			end := strings.IndexByte(p.src[p.pos:], ']')
			if end < 0 {
				return nil, errMath
			}
			sub := &texParser{src: p.src[p.pos+1 : p.pos+end], depth: p.depth}
			seq, err := sub.parseSeq()
			if err != nil || !sub.eof() {
				return nil, errMath
			}
			index = &texNode{kind: texGroup, kids: seq}
			p.pos += end + 1
		}
		body, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texSqrt, a: body, b: index}, nil
	case "left":
		open, err := p.delimiter()
		if err != nil {
			return nil, err
		}
		var kids []*texNode
		for {
			seq, err := p.parseSeq()
			if err != nil {
				return nil, err
			}
			kids = append(kids, seq...)
			if p.peekCommand() != "middle" {
				break
			}
			p.readCommand()
			mid, err := p.delimiter()
			if err != nil {
				return nil, err
			}
			kids = append(kids, &texNode{kind: texAtom, text: mid, class: mathRel})
		}
		if p.peekCommand() != "right" {
			return nil, errMath
		}
		p.readCommand()
		closing, err := p.delimiter()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texDelims, open: open, close: closing, a: &texNode{kind: texGroup, kids: kids}}, nil
	case "text", "textrm", "textnormal", "textit", "textbf", "textsf", "texttt", "mbox", "hbox", "textup", "emph":
		raw, err := p.rawGroup()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texAtom, text: plainText(raw), class: mathOrd}, nil
	case "operatorname", "operatorname*":
		raw, err := p.rawGroup()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texAtom, text: plainText(raw), class: mathOp, limits: strings.HasSuffix(name, "*")}, nil
	case "overset", "underset", "stackrel":
		top, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		body, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		class := mathOrd
		if body.kind == texAtom {
			class = body.class
		}
		return &texNode{kind: texOverset, a: body, b: top, under: name == "underset", class: class}, nil
	case "overbrace", "underbrace":
		body, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texGroup, kids: []*texNode{body}, class: mathOp, limits: true}, nil
	case "boxed", "fbox", "mathstrut":
		if name == "mathstrut" {
			return nil, nil
		}
		return p.parseArg()
	case "phantom", "hphantom":
		body, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texPhantom, a: body}, nil
	case "vphantom", "label", "tag", "color", "hspace", "vspace", "hspace*", "vspace*":
		if _, err := p.rawGroup(); err != nil {
			return nil, err
		}
		return nil, nil
	case "textcolor", "colorbox":
		if _, err := p.rawGroup(); err != nil {
			return nil, err
		}
		return p.parseArg()
	case "not":
		p.skipSpace()
		if p.eof() {
			return nil, errMath
		}
		next, err := p.parseNestedAtom()
		if err != nil || next == nil || next.kind != texAtom {
			return nil, errMath
		}
		if neg, ok := texNegations[next.text]; ok {
			return &texNode{kind: texAtom, text: neg, class: mathRel}, nil
		}
		return &texNode{kind: texAtom, text: next.text + "̸", class: next.class}, nil
	case "pmod":
		arg, err := p.parseArg()
		if err != nil {
			return nil, err
		}
		return &texNode{kind: texGroup, kids: []*texNode{
			{kind: texAtom, text: " ", class: mathSpace},
			{kind: texAtom, text: "(", class: mathOpen},
			{kind: texAtom, text: "mod ", class: mathOrd}, arg,
			{kind: texAtom, text: ")", class: mathClose}}}, nil
	case "begin":
		return p.parseEnv()
	}
	return nil, errMath
}

// delimiter reads the delimiter after \left, \right or \middle. "." is
// no delimiter.
func (p *texParser) delimiter() (string, error) {
	p.skipSpace()
	if p.eof() {
		return "", errMath
	}
	if p.src[p.pos] == '\\' {
		name := p.readCommand()
		if d, ok := texDelimiters[name]; ok {
			return d, nil
		}
		return "", errMath
	}
	r, size := utf8.DecodeRuneInString(p.src[p.pos:])
	p.pos += size
	switch r {
	case '.':
		return "", nil
	case '(', ')', '[', ']', '|', '/', '<', '>':
		switch r {
		case '<':
			return "⟨", nil
		case '>':
			return "⟩", nil
		}
		return string(r), nil
	}
	return "", errMath
}

// texEnv describes a matrix or alignment environment.
type texEnv struct {
	open, close, align string
	gap                int
	// spec reports a column specification argument after the name.
	spec bool
}

var texEnvs = map[string]texEnv{
	"matrix":      {align: "c", gap: 2},
	"smallmatrix": {align: "c", gap: 1},
	"pmatrix":     {open: "(", close: ")", align: "c", gap: 2},
	"bmatrix":     {open: "[", close: "]", align: "c", gap: 2},
	"Bmatrix":     {open: "{", close: "}", align: "c", gap: 2},
	"vmatrix":     {open: "|", close: "|", align: "c", gap: 2},
	"Vmatrix":     {open: "‖", close: "‖", align: "c", gap: 2},
	"array":       {align: "c", gap: 2, spec: true},
	"cases":       {open: "{", align: "l", gap: 2},
	"dcases":      {open: "{", align: "l", gap: 2},
	"rcases":      {close: "}", align: "l", gap: 2},
	"aligned":     {align: "rl", gap: 1},
	"align":       {align: "rl", gap: 1},
	"align*":      {align: "rl", gap: 1},
	"alignat":     {align: "rl", gap: 1, spec: true},
	"alignat*":    {align: "rl", gap: 1, spec: true},
	"split":       {align: "rl", gap: 1},
	"eqnarray":    {align: "rcl", gap: 1},
	"eqnarray*":   {align: "rcl", gap: 1},
	"gathered":    {align: "c"},
	"gather":      {align: "c"},
	"gather*":     {align: "c"},
	"equation":    {align: "c"},
	"equation*":   {align: "c"},
	"multline":    {align: "c"},
	"multline*":   {align: "c"},
	"displaymath": {align: "c"},
	"math":        {align: "c"},
}

// parseEnv reads an environment after \begin.
func (p *texParser) parseEnv() (*texNode, error) {
	name, err := p.rawGroup()
	if err != nil {
		return nil, err
	}
	env, ok := texEnvs[name]
	if !ok {
		return nil, errMath
	}
	if env.spec {
		spec, err := p.rawGroup()
		if err != nil {
			return nil, err
		}
		if name == "array" {
			env.align = strings.Map(func(r rune) rune {
				if r == 'l' || r == 'c' || r == 'r' {
					return r
				}
				return -1
			}, spec)
			if env.align == "" {
				env.align = "c"
			}
		}
	}
	var rows [][]*texNode
	var cells []*texNode
	for {
		seq, err := p.parseSeq()
		if err != nil {
			return nil, err
		}
		cells = append(cells, &texNode{kind: texGroup, kids: seq})
		p.skipSpace()
		if p.eof() {
			return nil, errMath
		}
		if p.src[p.pos] == '&' {
			p.pos++
			continue
		}
		cmd := p.peekCommand()
		switch cmd {
		case "\\", "cr":
			p.readCommand()
			p.skipOptional()
			rows = append(rows, cells)
			cells = nil
			continue
		case "end":
			p.readCommand()
			end, err := p.rawGroup()
			if err != nil || end != name {
				return nil, errMath
			}
			if !emptyRow(cells) || len(rows) == 0 {
				rows = append(rows, cells)
			}
			return &texNode{kind: texGrid, rows: rows, open: env.open, close: env.close, align: env.align, gap: env.gap}, nil
		}
		return nil, errMath
	}
}

func emptyRow(cells []*texNode) bool {
	for _, c := range cells {
		if len(c.kids) > 0 {
			return false
		}
	}
	return true
}

// plainText is the text of a \text argument: escapes resolved, braces and
// math marks removed, spaces kept.
func plainText(raw string) string {
	var b strings.Builder
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case c == '\\' && i+1 < len(raw):
			i++
			if isLetter(raw[i]) {
				// A command in text: keep its name only when it is a
				// symbol the converter knows.
				end := i
				for end < len(raw) && isLetter(raw[end]) {
					end++
				}
				if sym, ok := texSymbols[raw[i:end]]; ok {
					b.WriteString(sym.text)
				}
				i = end - 1
				continue
			}
			if raw[i] == ' ' || raw[i] == ',' {
				b.WriteByte(' ')
				continue
			}
			b.WriteByte(raw[i])
		case c == '{' || c == '}' || c == '$':
		case c == '~':
			b.WriteByte(' ')
		case c == '\n' || c == '\t':
			b.WriteByte(' ')
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// mapAtoms applies a font to the letters of every atom under n.
func mapAtoms(n *texNode, font func(rune) rune) {
	if n == nil || font == nil {
		return
	}
	if n.kind == texAtom && n.class != mathOp {
		n.text = strings.Map(font, n.text)
	}
	for _, k := range n.kids {
		mapAtoms(k, font)
	}
	mapAtoms(n.a, font)
	mapAtoms(n.b, font)
	mapAtoms(n.sub, font)
	mapAtoms(n.sup, font)
	for _, row := range n.rows {
		for _, k := range row {
			mapAtoms(k, font)
		}
	}
}

// --- Layout ---

// mathBox is a block of text rows of equal width with a baseline row.
type mathBox struct {
	rows []string
	w    int
	base int
}

func (b mathBox) height() int { return len(b.rows) }

// textBox is a box of one row.
func textBox(text string) mathBox {
	return mathBox{rows: []string{text}, w: rendering.VisibleWidth(text)}
}

// pad fills text with spaces to w cells.
func pad(text string, w int) string {
	if n := w - rendering.VisibleWidth(text); n > 0 {
		return text + strings.Repeat(" ", n)
	}
	return text
}

// AlignText places text in w cells: 'l', 'c' or 'r'.
func AlignText(text string, w int, how byte) string {
	n := w - rendering.VisibleWidth(text)
	if n <= 0 {
		return text
	}
	switch how {
	case 'r':
		return strings.Repeat(" ", n) + text
	case 'c':
		left := n / 2
		return strings.Repeat(" ", left) + text + strings.Repeat(" ", n-left)
	}
	return text + strings.Repeat(" ", n)
}

// hcat joins boxes left to right on a shared baseline.
func hcat(boxes ...mathBox) mathBox {
	above, below := 0, 0
	for _, b := range boxes {
		above = max(above, b.base)
		below = max(below, b.height()-b.base-1)
	}
	h := above + below + 1
	rows := make([]strings.Builder, h)
	w := 0
	for _, b := range boxes {
		top := above - b.base
		for y := range h {
			if i := y - top; i >= 0 && i < b.height() {
				rows[y].WriteString(pad(b.rows[i], b.w))
			} else {
				rows[y].WriteString(strings.Repeat(" ", b.w))
			}
		}
		w += b.w
	}
	out := mathBox{rows: make([]string, h), w: w, base: above}
	for y := range rows {
		out.rows[y] = rows[y].String()
	}
	return out
}

// vstack stacks boxes, centered, and takes the baseline from the box at
// index base.
func vstack(boxes []mathBox, base int) mathBox {
	w := 0
	for _, b := range boxes {
		w = max(w, b.w)
	}
	out := mathBox{w: w}
	for i, b := range boxes {
		if i == base {
			out.base = len(out.rows) + b.base
		}
		for _, row := range b.rows {
			out.rows = append(out.rows, AlignText(pad(row, b.w), w, 'c'))
		}
	}
	return out
}

// flatText is the one-row text of a box, or false when it has more rows.
func (b mathBox) flatText() (string, bool) {
	if b.height() != 1 {
		return "", false
	}
	return strings.TrimRight(b.rows[0], " "), true
}

type layoutCtx struct {
	display bool
	// script is set inside a subscript or superscript: no spaces around
	// operators.
	script bool
}

// stacked reports that the context may use more than one row.
func (c layoutCtx) stacked() bool { return c.display }

func layoutSeq(seq []*texNode, ctx layoutCtx) (mathBox, error) {
	box, _, err := layoutItems(seq, ctx)
	return box, err
}

type mathItem struct {
	box   mathBox
	class mathClass
}

// layoutItems lays out a sequence with TeX's spaces between classes.
func layoutItems(seq []*texNode, ctx layoutCtx) (mathBox, []mathItem, error) {
	items := make([]mathItem, 0, len(seq))
	for _, n := range seq {
		box, err := layoutNode(n, ctx)
		if err != nil {
			return mathBox{}, nil, err
		}
		class := n.class
		if n.kind == texScripts && n.a != nil {
			class = n.a.class
		}
		if n.kind != texAtom && n.kind != texScripts && n.kind != texOverset && (n.kind != texGroup || n.class != mathOp) {
			class = mathOrd
		}
		items = append(items, mathItem{box: box, class: class})
	}
	// A binary operator with no left operand is unary.
	for i := range items {
		if items[i].class != mathBin {
			continue
		}
		prev := -1
		for j := i - 1; j >= 0; j-- {
			if items[j].class != mathSpace {
				prev = j
				break
			}
		}
		if prev < 0 {
			items[i].class = mathOrd
			continue
		}
		switch items[prev].class {
		case mathBin, mathRel, mathOpen, mathPunct, mathOp:
			items[i].class = mathOrd
		}
		if i == len(items)-1 {
			items[i].class = mathOrd
		}
	}
	if len(items) == 0 {
		return mathBox{rows: []string{""}}, nil, nil
	}
	boxes := make([]mathBox, 0, 2*len(items))
	for i, it := range items {
		if i > 0 && !ctx.script {
			if gap := mathGap(items[i-1].class, it.class); gap > 0 {
				boxes = append(boxes, textBox(strings.Repeat(" ", gap)))
			}
		}
		boxes = append(boxes, it.box)
	}
	box := hcat(boxes...)
	if box.height() > maxMathRows {
		return mathBox{}, nil, errMath
	}
	return box, items, nil
}

// mathGap is the spaces between two items of these classes.
func mathGap(prev, cur mathClass) int {
	switch {
	case prev == mathSpace || cur == mathSpace:
		return 0
	case prev == mathOpen || cur == mathClose || cur == mathPunct:
		return 0
	case prev == mathRel || cur == mathRel, prev == mathBin || cur == mathBin:
		return 1
	case prev == mathPunct:
		return 1
	case prev == mathOp && (cur == mathOrd || cur == mathOp):
		return 1
	case cur == mathOp && (prev == mathOrd || prev == mathClose):
		return 1
	}
	return 0
}

// isSimple reports text that reads as one operand without parentheses.
func isSimple(text string) bool {
	n := 0
	for _, r := range text {
		n++
		simple := unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '′' || unicode.Is(unicode.Mn, r) ||
			isScriptRune(r)
		if !simple {
			return false
		}
	}
	return n > 0
}

func isScriptRune(r rune) bool {
	for _, m := range [2]map[rune]rune{superscripts, subscripts} {
		for _, v := range m {
			if v == r {
				return true
			}
		}
	}
	return false
}

// paren wraps text in parentheses unless it is simple.
func paren(text string) string {
	if isSimple(text) {
		return text
	}
	return "(" + text + ")"
}

func layoutNode(n *texNode, ctx layoutCtx) (mathBox, error) {
	switch n.kind {
	case texAtom:
		return textBox(n.text), nil
	case texGroup:
		return layoutSeq(n.kids, ctx)
	case texPhantom:
		body, err := layoutNode(n.a, ctx)
		if err != nil {
			return mathBox{}, err
		}
		for i := range body.rows {
			body.rows[i] = strings.Repeat(" ", body.w)
		}
		return body, nil
	case texFrac:
		return layoutFrac(n, ctx)
	case texBinom:
		top, err := layoutNode(n.a, ctx)
		if err != nil {
			return mathBox{}, err
		}
		bottom, err := layoutNode(n.b, ctx)
		if err != nil {
			return mathBox{}, err
		}
		if ctx.stacked() {
			stack := vstack([]mathBox{top, bottom}, 0)
			stack.base = top.height() - 1
			return stretch("(", ")", stack), nil
		}
		t, ok1 := top.flatText()
		b, ok2 := bottom.flatText()
		if !ok1 || !ok2 {
			return mathBox{}, errMath
		}
		return textBox("C(" + t + ", " + b + ")"), nil
	case texSqrt:
		return layoutSqrt(n, ctx)
	case texScripts:
		return layoutScripts(n, ctx)
	case texDelims:
		body, err := layoutNode(n.a, ctx)
		if err != nil {
			return mathBox{}, err
		}
		return stretch(n.open, n.close, body), nil
	case texGrid:
		return layoutGrid(n, ctx)
	case texAccent:
		return layoutAccent(n, ctx)
	case texOverset:
		return layoutOverset(n, ctx)
	}
	return mathBox{}, errMath
}

// vulgarFractions are the fractions Unicode has as one character.
var vulgarFractions = map[string]string{
	"1/2": "½", "1/3": "⅓", "2/3": "⅔", "1/4": "¼", "3/4": "¾", "1/5": "⅕", "2/5": "⅖", "3/5": "⅗",
	"4/5": "⅘", "1/6": "⅙", "5/6": "⅚", "1/7": "⅐", "1/8": "⅛", "3/8": "⅜", "5/8": "⅝", "7/8": "⅞",
	"1/9": "⅑", "1/10": "⅒",
}

func layoutFrac(n *texNode, ctx layoutCtx) (mathBox, error) {
	num, err := layoutNode(n.a, ctx)
	if err != nil {
		return mathBox{}, err
	}
	den, err := layoutNode(n.b, ctx)
	if err != nil {
		return mathBox{}, err
	}
	if ctx.stacked() && !ctx.script {
		w := max(num.w, den.w)
		bar := textBox(strings.Repeat("─", w))
		box := vstack([]mathBox{num, bar, den}, 1)
		box.base = num.height()
		return box, nil
	}
	nt, ok1 := num.flatText()
	dt, ok2 := den.flatText()
	if !ok1 || !ok2 {
		return mathBox{}, errMath
	}
	if v, ok := vulgarFractions[nt+"/"+dt]; ok {
		return textBox(v), nil
	}
	// A product in the denominator must stay grouped when a stacked
	// fraction becomes a slash. A multi-digit number is still one operand.
	if !isSimple(dt) || n.b.kind == texGroup && len(n.b.kids) > 1 && strings.Trim(dt, "0123456789.") != "" {
		dt = "(" + dt + ")"
	}
	return textBox(paren(nt) + "/" + dt), nil
}

func layoutSqrt(n *texNode, ctx layoutCtx) (mathBox, error) {
	body, err := layoutNode(n.a, ctx)
	if err != nil {
		return mathBox{}, err
	}
	sign := "√"
	if n.b != nil {
		ib, err := layoutNode(n.b, layoutCtx{script: true})
		if err != nil {
			return mathBox{}, err
		}
		index, ok := ib.flatText()
		if !ok {
			return mathBox{}, errMath
		}
		switch index {
		case "", "2":
		case "3":
			sign = "∛"
		case "4":
			sign = "∜"
		default:
			if sup, ok := toScript(index, superscripts); ok {
				sign = sup + "√"
			} else {
				sign = "root(" + index + ")"
			}
		}
	}
	if text, ok := body.flatText(); ok {
		return textBox(sign + paren(text)), nil
	}
	signBox := textBox(sign)
	return hcat(signBox, stretch("(", ")", body)), nil
}

func layoutScripts(n *texNode, ctx layoutCtx) (mathBox, error) {
	base, err := layoutNode(n.a, ctx)
	if err != nil {
		return mathBox{}, err
	}
	sctx := layoutCtx{display: ctx.display, script: true}
	var sub, sup *mathBox
	if n.sub != nil {
		b, err := layoutNode(n.sub, sctx)
		if err != nil {
			return mathBox{}, err
		}
		sub = &b
	}
	if n.sup != nil {
		b, err := layoutNode(n.sup, sctx)
		if err != nil {
			return mathBox{}, err
		}
		sup = &b
	}
	limits := n.limits || n.a != nil && n.a.limits
	if limits && ctx.stacked() && !ctx.script {
		parts := []mathBox{}
		at := 0
		if sup != nil {
			parts = append(parts, *sup)
			at = 1
		}
		parts = append(parts, base)
		if sub != nil {
			parts = append(parts, *sub)
		}
		return vstack(parts, at), nil
	}
	// Unicode scripts when every character has one.
	subText, supText := "", ""
	subOK, supOK := true, true
	if sub != nil {
		if t, ok := sub.flatText(); ok {
			subText, subOK = toScript(t, subscripts)
		} else {
			subOK = false
		}
	}
	if sup != nil {
		if t, ok := sup.flatText(); ok {
			supText, supOK = toScript(t, superscripts)
		} else {
			supOK = false
		}
	}
	if subOK && supOK {
		return hcat(base, textBox(subText+supText)), nil
	}
	if ctx.stacked() {
		// Raise the superscript above the base's top row and lower the
		// subscript below its bottom row.
		var column mathBox
		parts := []mathBox{}
		if sup != nil {
			parts = append(parts, *sup)
			column.base = sup.height()
		}
		column.base += base.base
		parts = append(parts, mathBox{rows: make([]string, base.height())})
		if sub != nil {
			parts = append(parts, *sub)
		}
		for _, b := range parts {
			column.w = max(column.w, b.w)
		}
		for _, b := range parts {
			for _, row := range b.rows {
				column.rows = append(column.rows, pad(row, column.w))
			}
		}
		return hcat(base, column), nil
	}
	text, ok := base.flatText()
	if !ok {
		return mathBox{}, errMath
	}
	if sub != nil {
		t, ok := sub.flatText()
		if !ok {
			return mathBox{}, errMath
		}
		if subOK {
			text += subText
		} else {
			text += "_" + ScriptOperand(t)
		}
	}
	if sup != nil {
		t, ok := sup.flatText()
		if !ok {
			return mathBox{}, errMath
		}
		if supOK {
			text += supText
		} else {
			text += "^" + ScriptOperand(t)
		}
	}
	return textBox(text), nil
}

// ScriptOperand is a script written after ^ or _: one character alone,
// otherwise in parentheses.
func ScriptOperand(text string) string {
	if utf8.RuneCountInString(text) == 1 {
		return text
	}
	return "(" + text + ")"
}

// toScript writes text in Unicode superscript or subscript characters, or
// reports false when one of them has none.
func toScript(text string, table map[rune]rune) (string, bool) {
	if text == "" {
		return "", true
	}
	var b strings.Builder
	for _, r := range text {
		m, ok := table[r]
		if !ok {
			return "", false
		}
		b.WriteRune(m)
	}
	return b.String(), true
}

// stretch puts delimiters around a box, as tall as the box.
func stretch(open, closing string, body mathBox) mathBox {
	h := body.height()
	if h <= 1 {
		text, _ := body.flatText()
		if len(body.rows) == 1 {
			text = body.rows[0]
		}
		return mathBox{rows: []string{open + text + closing}, w: rendering.VisibleWidth(open + text + closing),
			base: 0}
	}
	parts := []mathBox{}
	if open != "" {
		parts = append(parts, tallDelimiter(open, h, body.base, true))
	}
	parts = append(parts, body)
	if closing != "" {
		parts = append(parts, tallDelimiter(closing, h, body.base, false))
	}
	return hcat(parts...)
}

// tallDelimiter draws a delimiter h rows tall.
func tallDelimiter(d string, h, base int, left bool) mathBox {
	type pieces struct{ top, mid, bottom, center string }
	var p pieces
	switch d {
	case "(":
		p = pieces{"⎛", "⎜", "⎝", ""}
	case ")":
		p = pieces{"⎞", "⎟", "⎠", ""}
	case "[":
		p = pieces{"⎡", "⎢", "⎣", ""}
	case "]":
		p = pieces{"⎤", "⎥", "⎦", ""}
	case "{":
		p = pieces{"⎧", "⎪", "⎩", "⎨"}
	case "}":
		p = pieces{"⎫", "⎪", "⎭", "⎬"}
	case "⌈":
		p = pieces{"⎡", "⎢", "⎢", ""}
	case "⌉":
		p = pieces{"⎤", "⎥", "⎥", ""}
	case "⌊":
		p = pieces{"⎢", "⎢", "⎣", ""}
	case "⌋":
		p = pieces{"⎥", "⎥", "⎦", ""}
	case "|":
		p = pieces{"│", "│", "│", ""}
	case "‖":
		p = pieces{"‖", "‖", "‖", ""}
	default:
		// Angle brackets and slashes: one character on the baseline.
		rows := make([]string, h)
		w := rendering.VisibleWidth(d)
		for i := range rows {
			rows[i] = strings.Repeat(" ", w)
		}
		rows[base] = d
		return mathBox{rows: rows, w: w, base: base}
	}
	rows := make([]string, h)
	for i := range rows {
		switch {
		case i == 0:
			rows[i] = p.top
		case i == h-1:
			rows[i] = p.bottom
		case p.center != "" && i == h/2:
			rows[i] = p.center
		default:
			rows[i] = p.mid
		}
	}
	if h == 2 && p.center != "" {
		if left {
			rows = []string{"⎰", "⎱"}
		} else {
			rows = []string{"⎱", "⎰"}
		}
	}
	return mathBox{rows: rows, w: 1, base: base}
}

func layoutGrid(n *texNode, ctx layoutCtx) (mathBox, error) {
	// Each row occupies at least one display line. Reject a grid that
	// cannot fit before padding every short row out to its widest row.
	if ctx.stacked() && len(n.rows) > maxMathRows {
		return mathBox{}, errMath
	}
	cells := make([][]mathBox, len(n.rows))
	cols := 0
	for i, row := range n.rows {
		for _, c := range row {
			b, err := layoutNode(c, layoutCtx{display: ctx.display})
			if err != nil {
				return mathBox{}, err
			}
			cells[i] = append(cells[i], b)
		}
		cols = max(cols, len(row))
	}
	if !ctx.stacked() {
		// One row: cells joined by ", " (spaces for alignments), rows by
		// "; ".
		sep := ", "
		if n.open == "" && n.close == "" || n.open == "{" && n.close == "" || n.close == "}" && n.open == "" {
			sep = " "
		}
		var rows []string
		for _, row := range cells {
			var parts []string
			for _, c := range row {
				t, ok := c.flatText()
				if !ok {
					return mathBox{}, errMath
				}
				if t != "" {
					parts = append(parts, t)
				}
			}
			rows = append(rows, strings.Join(parts, sep))
		}
		open, closing := n.open, n.close
		if len(cells) > 1 && open == "" && closing == "" && sep == ", " {
			open, closing = "[", "]"
		}
		return textBox(open + strings.Join(rows, "; ") + closing), nil
	}
	widths := make([]int, cols)
	for _, row := range cells {
		for j, c := range row {
			widths[j] = max(widths[j], c.w)
		}
	}
	align := n.align
	if align == "" {
		align = "c"
	}
	var rowBoxes []mathBox
	for _, row := range cells {
		var parts []mathBox
		for j := range cols {
			b := mathBox{rows: []string{""}}
			if j < len(row) {
				b = row[j]
			}
			how := align[j%len(align)]
			for k := range b.rows {
				b.rows[k] = AlignText(pad(b.rows[k], b.w), widths[j], how)
			}
			b.w = widths[j]
			if j > 0 && n.gap > 0 {
				parts = append(parts, textBox(strings.Repeat(" ", n.gap)))
			}
			parts = append(parts, b)
		}
		if len(parts) == 0 {
			parts = append(parts, textBox(""))
		}
		rowBoxes = append(rowBoxes, hcat(parts...))
	}
	grid := mathBox{}
	for _, rb := range rowBoxes {
		grid.w = max(grid.w, rb.w)
	}
	for _, rb := range rowBoxes {
		for _, row := range rb.rows {
			grid.rows = append(grid.rows, pad(row, grid.w))
		}
	}
	grid.base = (grid.height() - 1) / 2
	if grid.height() > maxMathRows {
		return mathBox{}, errMath
	}
	if n.open == "" && n.close == "" {
		return grid, nil
	}
	return stretch(n.open, n.close, grid), nil
}

func layoutAccent(n *texNode, ctx layoutCtx) (mathBox, error) {
	body, err := layoutNode(n.a, ctx)
	if err != nil {
		return mathBox{}, err
	}
	text, ok := body.flatText()
	if !ok {
		return body, nil
	}
	if text == "" {
		return body, nil
	}
	switch n.text {
	case "̅", "̲":
		// Mark each grapheme once. Marking prior combining marks as
		// separate characters doubles the output at each nesting level.
		var b strings.Builder
		for len(text) > 0 {
			cluster, _ := rendering.FirstGrapheme(text)
			b.WriteString(cluster)
			if cluster != " " {
				b.WriteString(n.text)
			}
			text = text[len(cluster):]
		}
		return textBox(b.String()), nil
	}
	return textBox(text + n.text), nil
}

func layoutOverset(n *texNode, ctx layoutCtx) (mathBox, error) {
	body, err := layoutNode(n.a, ctx)
	if err != nil {
		return mathBox{}, err
	}
	mark, err := layoutNode(n.b, layoutCtx{display: ctx.display, script: true})
	if err != nil {
		return mathBox{}, err
	}
	if ctx.stacked() && !ctx.script {
		if n.under {
			return vstack([]mathBox{body, mark}, 0), nil
		}
		return vstack([]mathBox{mark, body}, 1), nil
	}
	bt, ok1 := body.flatText()
	mt, ok2 := mark.flatText()
	if !ok1 || !ok2 {
		return mathBox{}, errMath
	}
	table, sign := superscripts, "^"
	if n.under {
		table, sign = subscripts, "_"
	}
	if s, ok := toScript(mt, table); ok {
		return textBox(bt + s), nil
	}
	return textBox(bt + sign + ScriptOperand(mt)), nil
}

// Superscript writes text in Unicode superscript characters, or reports
// false when one of them has none.
func Superscript(text string) (string, bool) { return toScript(text, superscripts) }

// Subscript writes text in Unicode subscript characters, or reports false
// when one of them has none.
func Subscript(text string) (string, bool) { return toScript(text, subscripts) }
