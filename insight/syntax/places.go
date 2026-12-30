package syntax

import (
	"context"
	"slices"
	"strings"

	"crude/insight/catalog"
	"crude/text/mdsyntax"
	"crude/types/syntaxdata"
)

// Some documents hold more than one language, and each one has its own
// comment marks. A places query finds those parts in the syntax tree:
//
//   - @content is a part from its first byte, such as the text of a script.
//   - @place is a part inside a node. The first byte of the node belongs to the
//     part around it: "<Item" stands between the tags of its parent.
//   - @code is like @place and returns to the language of the grammar.
//
// (#set! language "css") names the language of a part. (#set! open) and
// (#set! close) give marks that no language has. (#set! parse) reads the part
// again with the grammar of its language, for the places inside it.

// MarkdownPlaces is the catalog value of a document that keeps other languages
// in code fences.
const MarkdownPlaces = "markdown"

// placeSet collects the parts of one document.
type placeSet struct {
	captures []capture
	styles   []syntaxdata.PlaceStyle
	excess   bool
}

// add records one part. Style 0 is the document itself.
func (s *placeSet) add(start, end uint32, style uint8) {
	switch {
	case start >= end:
	case len(s.captures) == MaxCaptures:
		s.excess = true
	default:
		s.captures = append(s.captures, capture{start: start, end: end, pattern: uint(len(s.captures)), kind: syntaxdata.Kind(style)})
	}
}

func (s *placeSet) style(style syntaxdata.PlaceStyle) uint8 {
	if style == (syntaxdata.PlaceStyle{}) {
		return 0
	}
	at := slices.Index(s.styles, style)
	if at < 0 && len(s.styles) < 255 {
		at = len(s.styles)
		s.styles = append(s.styles, style)
	}
	return uint8(at + 1)
}

// result keeps the innermost part at each byte, without the document's own.
func (s *placeSet) result(ctx context.Context, length int) ([]syntaxdata.Place, []syntaxdata.PlaceStyle, error) {
	if s.excess {
		return nil, nil, ErrLimit
	}
	if len(s.captures) == 0 {
		return nil, nil, ctx.Err()
	}
	spans, err := flatten(ctx, s.captures, uint32(length))
	if err != nil {
		return nil, nil, err
	}
	var places []syntaxdata.Place
	for _, span := range spans {
		if span.Kind != Plain {
			places = append(places, syntaxdata.Place{Start: span.Start, End: span.End, Style: uint8(span.Kind) - 1})
		}
	}
	return places, s.styles, nil
}

// HasPlaces reports whether documents of a language can hold parts with other
// comment marks.
func HasPlaces(language catalog.Language) bool {
	if id, ok := LanguageFor(language); ok && grammars[id].places != "" {
		return true
	}
	return language.Places != "" || language.FrontMatter != ""
}

// DocumentPlaces finds the parts of a document whose own grammar is not linked.
// The catalog names the grammar that reads its page structure.
func DocumentPlaces(ctx context.Context, language catalog.Language, text []byte) ([]syntaxdata.Place, []syntaxdata.PlaceStyle, error) {
	if len(text) > MaxDocumentBytes {
		return nil, nil, ErrLimit
	}
	var set placeSet
	switch language.Places {
	case "":
	case MarkdownPlaces:
		set.markdown(string(text))
	default:
		if err := set.parse(ctx, syntaxdata.LanguageID(language.Places), text, nil, 0); err != nil {
			return nil, nil, err
		}
	}
	if start, end, ok := frontMatter(text); ok && language.FrontMatter != "" {
		set.add(start, end, set.style(syntaxdata.PlaceStyle{Language: language.FrontMatter}))
	}
	return set.result(ctx, len(text))
}

// markdown adds the code fences that name a known language.
func (s *placeSet) markdown(text string) {
	mdsyntax.Parse(text, mdsyntax.Extended).Walk(func(n *mdsyntax.Node) bool {
		if n.Kind != mdsyntax.CodeBlock {
			return n.Kind.IsBlock()
		}
		name := strings.Fields(strings.Trim(text[n.Info.Start:n.Info.End], "{}. \t"))
		if len(n.Lines) == 0 || len(name) == 0 {
			return false
		}
		if language, ok := catalog.Current().LanguageNamed(name[0]); ok {
			s.add(uint32(n.Lines[0].Start), uint32(n.Lines[len(n.Lines)-1].End+1), s.style(syntaxdata.PlaceStyle{Language: language.ID}))
		}
		return false
	})
}

// frontMatter finds the lines between a first line "---" and the next one.
func frontMatter(text []byte) (start, end uint32, ok bool) {
	at, first := 0, true
	for line := range strings.Lines(string(text)) {
		if strings.TrimRight(line, " \t\r\n") == "---" {
			if !first {
				return start, uint32(at), true
			}
			start = uint32(len(line))
		} else if first {
			return 0, 0, false
		}
		at, first = at+len(line), false
	}
	return 0, 0, false
}
