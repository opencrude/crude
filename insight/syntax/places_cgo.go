//go:build cgo

package syntax

import (
	"context"
	"fmt"

	"crude/types/syntaxdata"

	ts "github.com/tree-sitter/go-tree-sitter"
)

// placeRule is one pattern of a places query with its settings.
type placeRule struct {
	language, open, close string
	parse                 bool
}

type placeQuery struct {
	query *ts.Query
	rules []placeRule
}

func newPlaceQuery(g grammar) (*placeQuery, error) {
	if g.places == "" {
		return nil, nil
	}
	query, queryErr := ts.NewQuery(g.language, g.places)
	if queryErr != nil {
		return nil, fmt.Errorf("syntax places query: %w", *queryErr)
	}
	q := &placeQuery{query: query, rules: make([]placeRule, query.PatternCount())}
	for i := range q.rules {
		for _, setting := range query.PropertySettings(uint(i)) {
			value := ""
			if setting.Value != nil {
				value = *setting.Value
			}
			switch setting.Key {
			case "language":
				q.rules[i].language = value
			case "open":
				q.rules[i].open = value
			case "close":
				q.rules[i].close = value
			case "parse":
				q.rules[i].parse = true
			}
		}
	}
	return q, nil
}

func (q *placeQuery) close() {
	if q != nil {
		q.query.Close()
	}
}

// find adds the parts below root. own is the style of the grammar's language.
func (q *placeQuery) find(ctx context.Context, set *placeSet, root *ts.Node, text []byte, own uint8) error {
	cursor := ts.NewQueryCursor()
	defer cursor.Close()
	cursor.SetMatchLimit(8192)
	matches := cursor.MatchesWithOptions(q.query, root, text, ts.QueryCursorOptions{
		ProgressCallback: func(ts.QueryCursorState) bool { return ctx.Err() != nil },
	})
	names := q.query.CaptureNames()
	inner := map[string][]ts.Range{}
	for match := matches.Next(); match != nil; match = matches.Next() {
		if err := ctx.Err(); err != nil {
			return err
		}
		rule := q.rules[match.PatternIndex]
		style := set.style(syntaxdata.PlaceStyle{Language: rule.language, Open: rule.open, Close: rule.close})
		for _, c := range match.Captures {
			at := c.Node.Range()
			start, end := uint32(at.StartByte), uint32(at.EndByte)
			switch names[c.Index] {
			case "content":
				set.add(start, end, style)
				if rule.parse && start < end {
					inner[rule.language] = append(inner[rule.language], at)
				}
			case "place":
				set.add(start+1, end, style)
			case "code":
				set.add(start+1, end, own)
			}
		}
	}
	if cursor.DidExceedMatchLimit() {
		return fmt.Errorf("%w: native query match budget", ErrLimit)
	}
	for language, ranges := range inner {
		if err := set.parse(ctx, syntaxdata.LanguageID(language), text, ranges, set.style(syntaxdata.PlaceStyle{Language: language})); err != nil {
			return err
		}
	}
	return nil
}

// parse reads text, or only its ranges, with a linked grammar and adds the
// places that the grammar knows.
func (s *placeSet) parse(ctx context.Context, id syntaxdata.LanguageID, text []byte, ranges []ts.Range, own uint8) error {
	session, err := New(id)
	if err != nil {
		return err
	}
	defer session.Close()
	if session.places == nil {
		return nil
	}
	if len(ranges) > 0 {
		if err := session.parser.SetIncludedRanges(ranges); err != nil {
			return err
		}
	}
	tree, err := session.parseTree(ctx, text, nil)
	if err != nil {
		return err
	}
	defer tree.Close()
	return session.places.find(ctx, s, tree.RootNode(), text, own)
}

func (s *Session) placesOf(ctx context.Context, root *ts.Node, text []byte, result *syntaxdata.Result) error {
	if s.places == nil {
		return nil
	}
	var set placeSet
	err := s.places.find(ctx, &set, root, text, 0)
	if err == nil {
		result.Places, result.PlaceStyles, err = set.result(ctx, len(text))
	}
	return err
}
