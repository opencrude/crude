package diffview

import (
	"context"
	"crude/text/textsearch"
	"crude/tui/rendering"
	"iter"
	"sort"
	"strings"
	"unicode"
)

type sourceUnit struct {
	raw, display          string
	offset, column, width int
}

const sourceCheckpointBytes = 512
const indexedLineBytes = 4096

type sourcePoint struct{ offset, column int }
type sourceLineIndex struct {
	points []sourcePoint
	width  int
}

// SourceLines is immutable source geometry prepared off Update. Only long lines
// retain sparse grapheme-boundary checkpoints; ordinary lines keep no map.
// Looking up a far-right viewport scans at most one checkpoint interval rather
// than every hidden grapheme before it. No source bytes are copied or clipped.
type SourceLines struct {
	owner *sourceOwner
}

type sourceGeometry struct {
	indexes map[int]sourceLineIndex
	widths  []int32 // display width of every line, for wrapping
	width   int
}

type sourceOwner struct {
	lines      []string
	geometry   sourceGeometry
	generation uint64
	pending    bool
	err        error
	cancel     context.CancelFunc
}

func PrepareSourceLinesContext(ctx context.Context, lines []string) (SourceLines, error) {
	source := SourceLines{owner: &sourceOwner{lines: lines}}
	source.owner.geometry.widths = make([]int32, len(lines))
	for number, text := range lines {
		if err := ctx.Err(); err != nil {
			return SourceLines{}, err
		}
		var index sourceLineIndex
		nextCheck, nextPoint := 0, sourceCheckpointBytes
		for unit := range sourceRange(text, 0, int(^uint(0)>>1)) {
			if unit.offset >= nextCheck {
				if err := ctx.Err(); err != nil {
					return SourceLines{}, err
				}
				nextCheck = unit.offset + 4096
			}
			if len(text) >= indexedLineBytes && unit.offset >= nextPoint {
				index.points = append(index.points, sourcePoint{unit.offset, unit.column})
				nextPoint = unit.offset + sourceCheckpointBytes
			}
			index.width = unit.column + unit.width
		}
		source.owner.geometry.width = max(source.owner.geometry.width, index.width)
		source.owner.geometry.widths[number] = int32(index.width)
		if len(index.points) > 0 {
			if source.owner.geometry.indexes == nil {
				source.owner.geometry.indexes = make(map[int]sourceLineIndex)
			}
			source.owner.geometry.indexes[number+1] = index
		}
	}
	return source, ctx.Err()
}

func (source SourceLines) Width() int {
	if source.owner == nil {
		return 0
	}
	return source.owner.geometry.width
}

func (source SourceLines) LineWidth(number int) int {
	if source.owner == nil {
		return 0
	}
	if number <= 0 || number > len(source.owner.lines) {
		return 0
	}
	return int(source.owner.geometry.widths[number-1])
}

// wrapScanColumns is the widest line that wraps at words. A wider line, such
// as minified code, has no words to keep whole and wraps at the row width
// without a scan.
const wrapScanColumns = 4096

// WrapColumns adds to dst the first column of each row that shows a line in
// rows of at most width columns. A row breaks after its last space that fits,
// and inside a word only when the word is wider than the row: the policy of
// rendering.WrapCode. Every column stays in exactly one row.
func (source SourceLines) WrapColumns(dst []int32, number, width int) []int32 {
	dst = append(dst, 0)
	total := source.LineWidth(number)
	if width <= 0 || total <= width {
		return dst
	}
	if total > wrapScanColumns {
		for column := width; column < total; column += width {
			dst = append(dst, int32(column))
		}
		return dst
	}
	start, breakAt, word := 0, 0, false
	cursor := source.cursor(number, 0, total)
	for unit, ok := cursor.next(); ok; unit, ok = cursor.next() {
		for unit.column+unit.width-start > width && unit.column > start {
			if breakAt > start {
				start = breakAt
			} else {
				start = unit.column
			}
			dst = append(dst, int32(start))
			breakAt = start
		}
		if space := unit.raw == " " || unit.raw == "\t"; !space {
			word = true
		} else if word {
			breakAt = unit.column + unit.width // not inside the indentation
		}
	}
	return dst
}

func (source SourceLines) rangeUnits(number, from, to int) iter.Seq[sourceUnit] {
	return func(yield func(sourceUnit) bool) {
		cursor := source.cursor(number, from, to)
		for unit, ok := cursor.next(); ok; unit, ok = cursor.next() {
			if !yield(unit) {
				return
			}
		}
	}
}

func (source SourceLines) cursor(number, from, to int) sourceCursor {
	if source.owner == nil || number <= 0 || number > len(source.owner.lines) {
		return sourceCursor{}
	}
	point := sourcePoint{}
	if index, ok := source.owner.geometry.indexes[number]; ok {
		i := sort.Search(len(index.points), func(i int) bool { return index.points[i].column > from }) - 1
		if i >= 0 {
			point = index.points[i]
		}
	}
	return newSourceCursor(source.owner.lines[number-1], from, to, point)
}

func (source SourceLines) Range(number, from, to int) iter.Seq[SourceUnit] {
	return func(yield func(SourceUnit) bool) {
		cursor := source.Iterator(number, from, to)
		for unit, ok := cursor.Next(); ok; unit, ok = cursor.Next() {
			if !yield(unit) {
				return
			}
		}
	}
}

// SourceIterator is a value cursor over visible graphemes. Unlike nested iterator
// closures it does not escape on the cross-package paint path.
type SourceIterator struct{ cursor sourceCursor }

func (source SourceLines) Iterator(number, from, to int) SourceIterator {
	return SourceIterator{cursor: source.cursor(number, from, to)}
}

func (it *SourceIterator) Next() (SourceUnit, bool) {
	u, ok := it.cursor.next()
	return SourceUnit{Raw: u.raw, Display: u.display, Offset: u.offset, Column: u.column, Width: u.width}, ok
}

// sourceRange streams only the requested display columns. Painting and pointer
// landing must not allocate a grapheme map for an entire minified source line.
func sourceRange(text string, from, to int) iter.Seq[sourceUnit] {
	return sourceRangeAt(text, from, to, sourcePoint{})
}

func sourceRangeAt(text string, from, to int, start sourcePoint) iter.Seq[sourceUnit] {
	return func(yield func(sourceUnit) bool) {
		cursor := newSourceCursor(text, from, to, start)
		for unit, ok := cursor.next(); ok; unit, ok = cursor.next() {
			if !yield(unit) {
				return
			}
		}
	}
}

type sourceCursor struct {
	text                     string
	column, offset, from, to int
}

func newSourceCursor(text string, from, to int, start sourcePoint) sourceCursor {
	if before, ok := strings.CutSuffix(text, "\r\n"); ok {
		text = before
	} else {
		text = strings.TrimSuffix(text, "\n")
	}
	if start.offset >= len(text) {
		return sourceCursor{}
	}
	return sourceCursor{text: text[start.offset:], column: start.column, offset: start.offset, from: from, to: to}
}

func (it *sourceCursor) next() (sourceUnit, bool) {
	for it.text != "" && it.column < it.to {
		cluster, width := rendering.FirstGrapheme(it.text)
		if cluster == "" {
			break
		}
		display := cluster
		if cluster == "\t" {
			width = 4 - it.column%4
			display = "    "[:width]
		} else {
			for _, r := range cluster {
				if unicode.IsControl(r) {
					display, width = "�", 1
					break
				}
			}
		}
		unit := sourceUnit{cluster, display, it.offset, it.column, width}
		it.column += width
		it.offset += len(cluster)
		it.text = it.text[len(cluster):]
		if it.column > it.from {
			return unit, true
		}
	}
	return sourceUnit{}, false
}

func sourceWidth(text string) int {
	width, _ := SourceWidthContext(context.Background(), text)
	return width
}

func SourceWidthContext(ctx context.Context, text string) (int, error) {
	column := 0
	nextCheck := 0
	for unit := range sourceRange(text, 0, int(^uint(0)>>1)) {
		if unit.offset >= nextCheck {
			if err := ctx.Err(); err != nil {
				return 0, err
			}
			nextCheck = unit.offset + 4096
		}
		column = unit.column + unit.width
	}
	return column, ctx.Err()
}

// SourceMatches projects exact source-byte matches in one grapheme pass. Search
// never builds a per-character array or lowercases the source (which shifts
// Unicode byte offsets). Matches inside a grapheme are not selectable targets.
type SourceMatch struct{ Start, End int }

func sourceMatches(ctx context.Context, text string, matcher *textsearch.Matcher, limit int) ([]SourceMatch, error) {
	text = strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r")
	hits := matcher.FindAll(text, limit)
	if len(hits) == 0 {
		return nil, nil
	}
	var out []SourceMatch
	index, start := 0, -1
	nextCheck := 0
	for unit := range sourceRange(text, 0, int(^uint(0)>>1)) {
		if unit.offset >= nextCheck {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			nextCheck = unit.offset + 4096
		}
		if index == len(hits) {
			break
		}
		for index < len(hits) && hits[index].Start < unit.offset && start < 0 {
			index++
		}
		if index == len(hits) {
			break
		}
		hit := hits[index]
		if hit.Start == unit.offset {
			start = unit.column
		}
		end := unit.offset + len(unit.raw)
		if start >= 0 && hit.End <= end {
			if hit.End == end {
				out = append(out, SourceMatch{Start: start, End: unit.column + unit.width})
			}
			index++
			start = -1
		}
	}
	return out, ctx.Err()
}
