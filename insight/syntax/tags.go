package syntax

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"crude/types/syntaxdata"
	ts "github.com/tree-sitter/go-tree-sitter"
)

//go:embed tag_profiles.json
var tagProfileData []byte

type tagProfile struct {
	Start, End, Element string
	Names, Void         []string
	Fold                bool
}

var tagProfiles = sync.OnceValues(func() (map[syntaxdata.LanguageID]tagProfile, error) {
	var data struct {
		Source   string
		Profiles map[syntaxdata.LanguageID]tagProfile
	}
	if err := json.Unmarshal(tagProfileData, &data); err != nil {
		return nil, err
	}
	for _, rule := range data.Profiles {
		if rule.Start == "" || rule.End == "" || rule.Element == "" || len(rule.Names) == 0 {
			return nil, errors.New("invalid tag profile")
		}
	}
	return data.Profiles, nil
})

// SupportsTags reports whether the pinned grammar has reviewed tag rules.
func SupportsTags(id syntaxdata.LanguageID) bool {
	rules, _ := tagProfiles()
	_, ok := rules[id]
	return ok
}

// TagRange is a detached, half-open range in the exact source revision.
type TagRange struct{ Start, End int }

// ClosingTag returns a closing suffix for a proved opening tag. Source includes
// the typed greater-than sign, and caret is the original insertion end.
func ClosingTag(ctx context.Context, id syntaxdata.LanguageID, source []byte, caret int) (string, error) {
	if caret < 1 || caret > len(source) || source[caret-1] != '>' {
		return "", nil
	}
	var result string
	err := readTags(ctx, id, source, func(root *ts.Node, rule tagProfile) {
		node := tagAncestor(root, caret-1, caret, rule.Start)
		if node == nil || int(node.EndByte()) != caret || node.HasError() {
			return
		}
		name := tagName(node, rule, source)
		if name == "" || slices.Contains(rule.Void, tagSpelling(name, rule)) {
			return
		}
		if close := tagSibling(node, rule.Element, rule.End); close != nil && tagSpelling(tagName(close, rule, source), rule) == tagSpelling(name, rule) {
			return
		}
		result = "</" + name + ">"
	})
	return result, err
}

// TagNameMate returns the paired name for an edit within one tag name. A
// structurally unmatched tag, comment, or edit beyond the name has no mate.
func TagNameMate(ctx context.Context, id syntaxdata.LanguageID, source []byte, start, end int) (TagRange, TagRange, bool, error) {
	var own, mate TagRange
	found := false
	if start < 0 || end < start || end > len(source) {
		return own, mate, false, nil
	}
	a, b := start, max(start+1, end)
	if b > len(source) {
		return own, mate, false, nil
	}
	err := readTags(ctx, id, source, func(root *ts.Node, rule tagProfile) {
		node := tagAncestor(root, a, b, rule.Start, rule.End)
		if node == nil && start == end && start > 0 {
			node = tagAncestor(root, start-1, start, rule.Start, rule.End)
		}
		if node == nil || node.HasError() {
			return
		}
		name := tagNameNode(node, rule)
		if name == nil || start < int(name.StartByte()) || end > int(name.EndByte()) {
			return
		}
		other := rule.End
		if node.Kind() == rule.End {
			other = rule.Start
		}
		peer := tagSibling(node, rule.Element, other)
		if peer == nil || peer.HasError() {
			return
		}
		target := tagNameNode(peer, rule)
		if target == nil {
			return
		}
		left, right := tagName(node, rule, source), tagName(peer, rule, source)
		if left == "" || tagSpelling(left, rule) != tagSpelling(right, rule) {
			return
		}
		own = TagRange{int(name.StartByte()), int(name.EndByte())}
		mate = TagRange{int(target.StartByte()), int(target.EndByte())}
		found = true
	})
	return own, mate, found, err
}

func readTags(ctx context.Context, id syntaxdata.LanguageID, source []byte, visit func(*ts.Node, tagProfile)) error {
	rules, err := tagProfiles()
	if err != nil {
		return err
	}
	rule, ok := rules[id]
	if !ok {
		return nil
	}
	if len(source) > MaxDocumentBytes {
		return ErrLimit
	}
	if !utf8.Valid(source) {
		return ErrInvalidText
	}
	g, err := bundled(id)
	if err != nil {
		return err
	}
	parser := ts.NewParser()
	defer parser.Close()
	if err := parser.SetLanguage(g.language); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, PreparationLimit)
	defer cancel()
	tree := parser.ParseWithOptions(func(offset int, _ ts.Point) []byte {
		if offset >= len(source) {
			return nil
		}
		return source[offset:min(offset+16<<10, len(source))]
	}, nil, &ts.ParseOptions{ProgressCallback: func(ts.ParseState) bool { return ctx.Err() != nil }})
	if tree == nil {
		if err := ctx.Err(); err != nil {
			return err
		}
		return errors.New("tag parse returned no tree")
	}
	defer tree.Close()
	visit(tree.RootNode(), rule)
	return ctx.Err()
}

func tagAncestor(root *ts.Node, start, end int, kinds ...string) *ts.Node {
	for node := root.DescendantForByteRange(uint(start), uint(end)); node != nil; node = node.Parent() {
		if slices.Contains(kinds, node.Kind()) {
			return node
		}
	}
	return nil
}

func tagSibling(node *ts.Node, parent, kind string) *ts.Node {
	element := node.Parent()
	if element == nil || element.Kind() != parent {
		return nil
	}
	for i := uint(0); i < element.NamedChildCount(); i++ {
		if n := element.NamedChild(i); n != nil && n.Kind() == kind {
			return n
		}
	}
	return nil
}

func tagNameNode(node *ts.Node, rule tagProfile) *ts.Node {
	if name := node.ChildByFieldName("name"); name != nil && slices.Contains(rule.Names, name.Kind()) {
		return name
	}
	for i := uint(0); i < node.NamedChildCount(); i++ {
		if child := node.NamedChild(i); child != nil && slices.Contains(rule.Names, child.Kind()) {
			return child
		}
	}
	return nil
}

func tagName(node *ts.Node, rule tagProfile, source []byte) string {
	name := tagNameNode(node, rule)
	if name == nil || name.IsMissing() {
		return ""
	}
	text := string(source[name.StartByte():name.EndByte()])
	if len(text) > 256 {
		return ""
	}
	for _, r := range text {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_.:-$", r) {
			return ""
		}
	}
	return text
}

func tagSpelling(name string, rule tagProfile) string {
	if rule.Fold {
		return strings.ToLower(name)
	}
	return name
}

// CompleteTagSlash returns the rest of the nearest unmatched closing tag when
// an editor is about to type '/' directly after '<'. The parser sees the source
// without that unfinished delimiter, so it cannot mistake it for a start tag.
func CompleteTagSlash(ctx context.Context, id syntaxdata.LanguageID, source []byte, caret int) (string, error) {
	if caret < 2 || caret > len(source) || source[caret-1] != '<' {
		return "", nil
	}
	anchor := caret - 1
	view := make([]byte, 0, len(source)-1)
	view = append(view, source[:anchor]...)
	view = append(view, source[caret:]...)
	var chosen string
	nearest := uint(0)
	err := readTags(ctx, id, view, func(root *ts.Node, rule tagProfile) {
		cursor := root.Walk()
		defer cursor.Close()
		visited := 0
		for {
			node := cursor.NodeValue()
			if visited >= MaxStructure || ctx.Err() != nil {
				chosen = ""
				return
			}
			visited++
			if node.Kind() == rule.Start && !node.HasError() && node.EndByte() <= uint(anchor) && node.EndByte() >= nearest {
				name := tagName(&node, rule, view)
				if name != "" && !slices.Contains(rule.Void, tagSpelling(name, rule)) {
					close := tagSibling(&node, rule.Element, rule.End)
					if close == nil || close.EndByte() > uint(anchor) {
						chosen = name
						nearest = node.EndByte()
					}
				}
			}
			if node.StartByte() < uint(anchor) && cursor.GotoFirstChild() {
				continue
			}
			for !cursor.GotoNextSibling() {
				if !cursor.GotoParent() {
					return
				}
			}
		}
	})
	if chosen == "" {
		return "", err
	}
	return chosen + ">", err
}
