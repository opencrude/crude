package rendering

import (
	"sort"
	"strings"

	"crude/tui/bidi"
)

// ProseDirection resolves the complete semantic block before it wraps. Code
// spans are isolates and never vote on the surrounding prose direction.
func (t *CopyText) ProseDirection(enclosing bidi.Direction) bidi.Direction {
	dir, _ := t.proseDirection(t.Value, 0, len(t.Value), enclosing)
	return dir
}

func (t *CopyText) proseDirection(text string, start, end int, enclosing bidi.Direction) (bidi.Direction, int) {
	i := sort.Search(len(t.inlineCode), func(i int) bool { return t.inlineCode[i][1] > start })
	if i == len(t.inlineCode) || t.inlineCode[i][0] >= end {
		return bidi.ProseDirection(text[start:end], enclosing)
	}
	var paragraph strings.Builder
	for _, span := range t.inlineCode[i:] {
		if span[0] >= end {
			break
		}
		paragraph.WriteString(text[start:max(start, span[0])])
		paragraph.WriteByte(' ')
		start = min(end, span[1])
	}
	paragraph.WriteString(text[start:end])
	return bidi.ProseDirection(paragraph.String(), enclosing)
}
