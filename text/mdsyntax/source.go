package mdsyntax

// sourceLines is the most lines a block of source code holds.
const sourceLines = 64

// parseSourceBlocks reads src from start as source code: code blocks that
// hold every line, the blank ones too, so each line keeps its place. A
// block ends after a blank line or after sourceLines lines. Where a block
// starts depends only on the text before it, so an edit parses again only
// up to the next blank line after it. When src ends with a newline, the
// last block holds the empty line after it.
func parseSourceBlocks(src string, start int, stop func(offset int) bool) *Fragment {
	f := &Fragment{Start: start, Clean: []int{start}, Refs: Refs{}, End: len(src)}
	pos := start
	var n *Node
	for {
		if n == nil {
			if len(f.Blocks) > 0 {
				if stop != nil && stop(pos) {
					f.End = pos
					break
				}
				f.Clean = append(f.Clean, pos)
			}
			n = &Node{Kind: CodeBlock, Span: Span{pos, pos}}
			f.Blocks = append(f.Blocks, n)
		}
		le := lineEndOf(src, pos)
		n.Lines = append(n.Lines, Line{Span: Span{pos, le}})
		n.End = le
		if le >= len(src) {
			break
		}
		blank := true
		for i := pos; i < le; i++ {
			if !isSpace(src[i]) {
				blank = false
				break
			}
		}
		pos = le + 1
		if blank || len(n.Lines) >= sourceLines {
			n = nil
		}
	}
	return f
}
