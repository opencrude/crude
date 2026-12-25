package syntax

import (
	"cmp"
	"context"
	"crude/types/syntaxdata"
	"slices"
)

// BracketIndex runs only in the existing source-analysis worker. The lexical
// owner supplies excluded string/comment positions; no language is guessed here.
// Endpoints are detached offsets, never native handles or terminal positions.
func BracketIndex(ctx context.Context, source []byte, excluded func(int) bool) ([]syntaxdata.Bracket, bool, error) {
	var stack []int
	var pairs []syntaxdata.Bracket
	for offset, b := range source {
		if offset%4096 == 0 {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
		}
		switch b {
		case '(', '[', '{', ')', ']', '}':
		default:
			continue
		}
		if excluded(offset) {
			continue
		}
		switch b {
		case '(', '[', '{':
			if len(stack) == MaxStructure {
				return nil, true, nil
			}
			stack = append(stack, offset)
		default:
			if len(stack) == 0 {
				continue
			}
			start := stack[len(stack)-1]
			left := source[start]
			matched := left == '(' && b == ')' || left == '[' && b == ']' || left == '{' && b == '}'
			if !matched {
				stack = stack[:0]
				continue
			}
			stack = stack[:len(stack)-1]
			if len(pairs) == MaxStructure {
				return nil, true, nil
			}
			pairs = append(pairs, syntaxdata.Bracket{Offset: uint32(start), Mate: uint32(offset)}, syntaxdata.Bracket{Offset: uint32(offset), Mate: uint32(start)})
		}
	}
	slices.SortFunc(pairs, func(a, b syntaxdata.Bracket) int { return cmp.Compare(a.Offset, b.Offset) })
	return pairs, false, ctx.Err()
}
