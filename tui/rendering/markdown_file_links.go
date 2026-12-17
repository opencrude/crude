package rendering

import (
	"bytes"
	"iter"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/internal/filelink"

	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/text"
)

// fileReferences runs once in the existing Markdown parse. It changes no source
// bytes and never checks the filesystem. Generated autolinks reuse Glamour's
// link styling, wrapping and source-copy projection.
type fileReferences struct{}

func (fileReferences) Transform(doc *ast.Document, reader text.Reader, _ parser.Context) {
	source := reader.Source()
	var visit func(ast.Node)
	visit = func(parent ast.Node) {
		for node := parent.FirstChild(); node != nil; {
			next := node.NextSibling()
			switch n := node.(type) {
			case *ast.Link, *ast.AutoLink, *ast.Image, *ast.FencedCodeBlock, *ast.CodeBlock:
				// Authored destinations win; code blocks remain literal.
			case *ast.CodeSpan:
				first, ok := n.FirstChild().(*ast.Text)
				if ok && first.NextSibling() == nil && filelink.Candidate(string(first.Segment.Value(source))) {
					parent.ReplaceChild(parent, n, fileAutoLink(first.Segment))
				}
			case *ast.Text:
				// Goldmark can split literal text around an unmatched link
				// opener. Reuse its own merge contract before finding paths.
				for next != nil && n.Segment.Stop > 0 && !n.SoftLineBreak() && !n.HardLineBreak() && n.Merge(next, source) {
					parent.RemoveChild(parent, next)
					next = n.NextSibling()
				}
				linkFileText(parent, n, source)
			default:
				visit(node)
			}
			node = next
		}
	}
	visit(doc)
}

func linkFileText(parent ast.Node, node *ast.Text, source []byte) {
	value := node.Segment.Value(source)
	last := 0
	for from, stop := range fileReferenceRanges(value) {
		if from > last {
			parent.InsertBefore(parent, node, ast.NewTextSegment(text.NewSegment(node.Segment.Start+last, node.Segment.Start+from)))
		}
		segment := text.NewSegment(node.Segment.Start+from, node.Segment.Start+stop)
		parent.InsertBefore(parent, node, fileAutoLink(segment))
		last = stop
	}
	if last == 0 {
		return
	}
	// Preserve line-break flags on the final text node, including an empty tail.
	node.Segment = text.NewSegment(node.Segment.Start+last, node.Segment.Stop)
}

// fileReferenceRanges yields the file reference tokens of value in order:
// rendered Markdown links them in prose, and TextLinks in plain text.
func fileReferenceRanges(value []byte) iter.Seq2[int, int] {
	return func(yield func(int, int) bool) {
		// Most prose needs no token scan or allocation.
		if !bytes.ContainsAny(value, `/\.`) {
			return
		}
		for start := 0; start < len(value); {
			_, size := utf8.DecodeRune(value[start:])
			if fileBoundary(value[start:]) {
				start += size
				continue
			}
			end := start
			for end < len(value) && !fileBoundary(value[end:]) {
				_, size := utf8.DecodeRune(value[end:])
				end += size
			}
			from, stop := fileTokenBounds(value, start, end)
			// Copy the token only when it can be a candidate.
			if bytes.ContainsAny(value[from:stop], `/\.`) && filelink.Candidate(string(value[from:stop])) && !yield(from, stop) {
				return
			}
			start = end
		}
	}
}

func fileAutoLink(segment text.Segment) *ast.AutoLink {
	node := ast.NewAutoLink(ast.AutoLinkURL, ast.NewTextSegment(segment))
	node.SetAttributeString("crude-source-reference", true)
	return node
}

func fileBoundary(value []byte) bool {
	r, _ := utf8.DecodeRune(value)
	return unicode.IsSpace(r) || strings.ContainsRune("<>\"'`,;", r)
}

// fileTokenBounds trims the prose around a file reference token: trailing
// punctuation, one enclosing pair such as "(main.go)", and a bracket that
// the token does not open or close, as in "(see main.go:12)". Brackets inside
// a real name, such as app/(auth)/page.tsx, stay.
func fileTokenBounds(value []byte, start, end int) (int, int) {
	for end > start && strings.ContainsRune(".,;:!?", rune(value[end-1])) {
		end--
	}
	if end-start < 2 {
		return start, end
	}
	start, end = enclosingPair(value, start, end)
	if end-start < 2 {
		return start, end
	}
	start, end = unbalancedBracket(value, start, end)
	for end > start && strings.ContainsRune(".,;:!?", rune(value[end-1])) {
		end--
	}
	return start, end
}

// enclosingPair strips one pair of brackets that encloses the whole token.
// One linear pass bounds the work.
func enclosingPair(value []byte, start, end int) (int, int) {
	var close byte
	switch value[start] {
	case '(':
		close = ')'
	case '[':
		close = ']'
	case '{':
		close = '}'
	}
	if close == 0 || value[end-1] != close {
		return start, end
	}
	depth := 0
	for i := start; i < end; i++ {
		if value[i] == value[start] {
			depth++
		} else if value[i] == close {
			depth--
			if depth == 0 {
				if i == end-1 {
					return start + 1, end - 1
				}
				break
			}
		}
	}
	return start, end
}

// unbalancedBracket strips a closing bracket at the end, or an opening one at
// the start, that has no partner in the token.
func unbalancedBracket(value []byte, start, end int) (int, int) {
	for _, pair := range [...][2]byte{{'(', ')'}, {'[', ']'}, {'{', '}'}} {
		token := value[start:end]
		opens, closes := bytes.Count(token, pair[:1]), bytes.Count(token, pair[1:])
		switch {
		case value[end-1] == pair[1] && closes > opens:
			return start, end - 1
		case value[start] == pair[0] && opens > closes:
			return start + 1, end
		}
	}
	return start, end
}
