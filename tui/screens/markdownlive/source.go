package markdownlive

import (
	"strconv"

	"crude/text/mdsyntax"
	"crude/tui/bidi"
	"crude/tui/cell"
)

// sourceLines lays out a block of source code: each line after its number,
// left to right as code editors show it, in the lexer's colors. The line
// that holds the caret shows its number in the text color.
func (c *layoutCtx) sourceLines(n *mdsyntax.Node, out *[]row) {
	pal := c.pal
	colors := highlight(pal, c.lexer, c.src, n.Lines)
	var cont []vcell
	if c.gutter > 0 {
		cont = pad(nil, c.gutter+1, cell.NoColor)
	}
	for i, ln := range n.Lines {
		first := cont
		if c.gutter > 0 {
			num := strconv.Itoa(c.line + i)
			fg := pal.muted
			if c.caretLo <= ln.End && ln.Start <= c.caretHi {
				fg = pal.fg
			}
			first = pad(nil, c.gutter-len(num), cell.NoColor)
			first = decor(first, num, style{fg: fg})
			first = pad(first, 1, cell.NoColor)
		}
		in := c.inline(nil, false)
		if colors == nil {
			in.text(ln.Start, ln.End, style{fg: pal.fg})
		} else {
			for _, run := range colors[i] {
				in.text(ln.Start+run.start, ln.Start+run.end, style{fg: run.fg})
			}
		}
		*out = append(*out, in.wrap(wrapSpec{width: c.width, first: first, cont: cont, end: int32(c.rel(ln.End)), dir: bidi.LeftToRight})...)
	}
}
