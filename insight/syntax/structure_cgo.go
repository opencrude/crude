//go:build cgo

package syntax

import (
	"context"

	"crude/types/syntaxdata"

	ts "github.com/tree-sitter/go-tree-sitter"
)

func selectionRanges(ctx context.Context, root *ts.Node) ([]syntaxdata.Range, bool, error) {
	cursor := root.Walk()
	defer cursor.Close()
	var ranges []syntaxdata.Range
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		node := cursor.NodeValue()
		if node.IsNamed() && !node.IsError() && !node.IsMissing() && node.StartByte() < node.EndByte() {
			candidate := syntaxdata.Range{Start: uint32(node.StartByte()), End: uint32(node.EndByte())}
			if len(ranges) == 0 || ranges[len(ranges)-1] != candidate {
				if len(ranges) == MaxStructure {
					return ranges, true, nil
				}
				ranges = append(ranges, candidate)
			}
		}
		if cursor.GotoFirstChild() {
			continue
		}
		for !cursor.GotoNextSibling() {
			if !cursor.GotoParent() {
				return ranges, false, nil
			}
		}
	}
}

func (s *Session) structure(ctx context.Context, root *ts.Node, text []byte, result *syntaxdata.Result) error {
	var err error
	result.Selections, result.StructureTruncated, err = selectionRanges(ctx, root)
	if err != nil {
		return err
	}
	index := 0
	var truncated bool
	result.Brackets, truncated, err = BracketIndex(ctx, text, func(offset int) bool {
		for index < len(result.Spans) && result.Spans[index].End <= uint32(offset) {
			index++
		}
		if index == len(result.Spans) {
			return true
		}
		kind := result.Spans[index].Kind
		return kind == String || kind == Comment
	})
	result.StructureTruncated = result.StructureTruncated || truncated
	return err
}
