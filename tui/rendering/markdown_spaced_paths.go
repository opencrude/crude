package rendering

import (
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"

	"crude/text/mdsyntax"
)

// spacedPathLinks is Goldmark's link parser for links to files with spaces in
// their names. CommonMark needs angle brackets around such a destination;
// people and models leave them out. Goldmark still parses the link: it reads
// the bare path as if the brackets were there. The source does not change.
type spacedPathLinks struct{ parser.InlineParser }

var _ parser.CloseBlocker = spacedPathLinks{}

// withSpacedPaths replaces the link parser among Goldmark's inline parsers.
func withSpacedPaths(values []util.PrioritizedValue) []util.PrioritizedValue {
	links := parser.NewLinkParser()
	for i, value := range values {
		if value.Value == any(links) {
			values[i].Value = spacedPathLinks{links}
		}
	}
	return values
}

func (p spacedPathLinks) Parse(parent ast.Node, block text.Reader, pc parser.Context) ast.Node {
	line, segment := block.PeekLine()
	if len(line) > 2 && line[0] == ']' && line[1] == '(' {
		value := string(line[:min(len(line), 2*mdsyntax.MaxSpacedPath)])
		if start, end, ok := mdsyntax.SpacedPath(value, 2); ok {
			block = &bracketedPath{Reader: block, at: segment.Start + start, path: value[start:end]}
		}
	}
	return p.InlineParser.Parse(parent, block, pc)
}

// CloseBlock forwards the end of the block, which settles unclosed links.
func (p spacedPathLinks) CloseBlock(parent ast.Node, block text.Reader, pc parser.Context) {
	if closer, ok := p.InlineParser.(parser.CloseBlocker); ok {
		closer.CloseBlock(parent, block, pc)
	}
}

// bracketedPath shows the path at source offset at inside angle brackets.
type bracketedPath struct {
	text.Reader
	at   int
	path string
}

func (r *bracketedPath) here() bool {
	_, segment := r.Position()
	return segment.Start == r.at
}

func (r *bracketedPath) Peek() byte {
	if r.here() {
		return '<'
	}
	return r.Reader.Peek()
}

func (r *bracketedPath) PeekLine() ([]byte, text.Segment) {
	line, segment := r.Reader.PeekLine()
	if r.here() {
		line = append([]byte("<"+r.path+">"), line[len(r.path):]...)
	}
	return line, segment
}

func (r *bracketedPath) Advance(n int) {
	if r.here() {
		n -= len("<>")
	}
	r.Reader.Advance(n)
}
