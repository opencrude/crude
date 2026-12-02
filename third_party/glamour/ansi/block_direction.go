package ansi

import (
	"html"
	"strings"

	"github.com/yuin/goldmark/ast"
	astext "github.com/yuin/goldmark/extension/ast"
)

type blockDirection uint8

const (
	noBlockDirection blockDirection = iota
	leftToRight
	rightToLeft
)

func (s BlockStack) direction() blockDirection {
	for i := len(s) - 1; i >= 0; i-- {
		if dir := s[i].direction; dir != noBlockDirection {
			return dir
		}
	}
	return leftToRight
}

// scanContainerDirections uses the first prose phrase in a list or quote.
// A lone label is a fallback, not a decision for every following item. Mark a semantic block once even when it contributes
// to several enclosing containers. An unset direction inherits at render time.
func scanContainerDirections(container ast.Node, source []byte, trace SourceTrace, directions map[ast.Node]blockDirection) {
	var stack []ast.Node
	var prose strings.Builder
	var single map[ast.Node]blockDirection
	flush := func() {
		if prose.Len() == 0 {
			return
		}
		rtl, words := trace.Direction(prose.String())
		prose.Reset()
		if words == 0 {
			return
		}
		dir := leftToRight
		if rtl {
			dir = rightToLeft
		}
		for i := len(stack) - 1; i >= 0 && directions[stack[i]] == noBlockDirection; i-- {
			if words == 1 {
				if single == nil {
					single = make(map[ast.Node]blockDirection)
				}
				if single[stack[i]] == noBlockDirection {
					single[stack[i]] = dir
				}
			} else {
				directions[stack[i]] = dir
			}
		}
	}
	_ = ast.Walk(container, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if node.Type() == ast.TypeBlock {
			// Authored isolate controls don't extend across prose blocks.
			flush()
		}
		switch node.Kind() {
		case ast.KindList, ast.KindBlockquote:
			if entering {
				directions[node] = noBlockDirection
				stack = append(stack, node)
			} else {
				stack = stack[:len(stack)-1]
			}
			return ast.WalkContinue, nil
		}
		if !entering {
			return ast.WalkContinue, nil
		}
		switch node.Kind() {
		case ast.KindCodeSpan, ast.KindAutoLink:
			prose.WriteByte(' ')
			return ast.WalkSkipChildren, nil
		case astext.KindTable, ast.KindCodeBlock, ast.KindFencedCodeBlock:
			return ast.WalkSkipChildren, nil
		}
		if len(stack) == 0 || directions[stack[len(stack)-1]] != noBlockDirection {
			if node.Type() == ast.TypeInline {
				return ast.WalkSkipChildren, nil
			}
			return ast.WalkContinue, nil
		}
		switch n := node.(type) {
		case *ast.Text:
			prose.WriteString(escapeReplacer.Replace(html.UnescapeString(string(n.Segment.Value(source)))))
			if n.SoftLineBreak() || n.HardLineBreak() {
				prose.WriteByte(' ')
			}
		case *ast.String:
			prose.Write(n.Value)
		}
		return ast.WalkContinue, nil
	})
	for n, dir := range single {
		if directions[n] == noBlockDirection {
			directions[n] = dir
		}
	}
}
