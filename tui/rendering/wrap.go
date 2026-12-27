package rendering

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
)

func SanitizeForTerminal(s string) string {
	if s == "" {
		return s
	}
	if utf8.ValidString(s) && !strings.ContainsRune(s, '\r') && !needsSanitization(s) {
		return s
	}
	if !utf8.ValidString(s) {
		logInvalidUTF8("SanitizeForTerminal", s)
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "")
	var b strings.Builder
	b.Grow(len(s))
	i := 0
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			b.WriteByte('?')
			i++
			continue
		}
		switch {
		case r == '\n' || r == '\t':
			b.WriteRune(r)
		case unicode.IsControl(r):
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
		i += size
	}
	return b.String()
}

func needsSanitization(s string) bool {
	for _, r := range s {
		if r < ' ' && r != '\n' && r != '\t' {
			return true
		}
		if r == 0x7F {
			return true
		}
	}
	return false
}

func Max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func Min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func Clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func WrapText(text string, width int) []string {
	if width <= 0 {
		return []string{text}
	}
	var result []string
	for para := range strings.SplitSeq(text, "\n") {
		if VisibleWidth(para) <= width {
			result = append(result, para)
			continue
		}
		words := strings.Fields(para)
		if len(words) == 0 {
			result = append(result, "")
			continue
		}
		current := words[0]
		for _, w := range words[1:] {
			if VisibleWidth(current)+1+VisibleWidth(w) <= width {
				current += " " + w
			} else {
				result = append(result, current)
				current = w
			}
		}
		result = append(result, current)
	}
	if len(result) == 0 {
		result = []string{""}
	}
	return result
}

func HardWrap(s string, maxWidth int) []string {
	if maxWidth <= 0 {
		return []string{s}
	}
	var result []string
	var cur strings.Builder
	curW := 0
	rest := s
	var state byte
	for len(rest) > 0 {
		cluster, cw, _, newState := ansi.DecodeSequence(rest, state, nil)
		if curW+cw > maxWidth && curW > 0 {
			result = append(result, cur.String())
			cur.Reset()
			curW = 0
		}
		cur.WriteString(cluster)
		curW += cw
		rest = rest[len(cluster):]
		state = newState
	}
	if cur.Len() > 0 || len(result) == 0 {
		result = append(result, cur.String())
	}
	return result
}

// WrapCode splits code into rows of at most maxWidth columns. A row breaks
// after its last space that fits, and inside a token only when the token is
// wider than the row. Every byte stays in exactly one row (the space ends its
// row), so copying the rows gives back the line.
func WrapCode(s string, maxWidth int) []string {
	if maxWidth <= 0 || VisibleWidth(s) <= maxWidth {
		return []string{s}
	}
	var result []string
	start, width := 0, 0
	breakAt, breakWidth := -1, 0 // after the row's last space, and the width before it
	var state byte
	for pos := 0; pos < len(s); {
		cluster, cw, _, next := ansi.DecodeSequence(s[pos:], state, nil)
		if width+cw > maxWidth && width > 0 {
			if breakAt > start {
				result = append(result, s[start:breakAt])
				start, width = breakAt, width-breakWidth
			} else {
				result = append(result, s[start:pos])
				start, width = pos, 0
			}
			breakAt = -1
			continue // measure this cluster again on the new row
		}
		pos += len(cluster)
		width += cw
		state = next
		if cluster == " " {
			breakAt, breakWidth = pos, width
		}
	}
	return append(result, s[start:])
}

// ExpandTabs expands horizontal tabs to spaces at fixed tab stops while
// measuring intervening text through the canonical grapheme-width path.
func ExpandTabs(s string, tabWidth int) string {
	if tabWidth < 1 {
		tabWidth = 4
	}
	if !strings.ContainsRune(s, '\t') {
		return s
	}
	var out strings.Builder
	out.Grow(len(s) + tabWidth)
	col := 0
	rest := s
	for len(rest) > 0 {
		if rest[0] == '\t' {
			advance := tabWidth - col%tabWidth
			out.WriteString(strings.Repeat(" ", advance))
			col += advance
			rest = rest[1:]
			continue
		}
		cluster, width := FirstGrapheme(rest)
		if cluster == "" {
			break
		}
		out.WriteString(cluster)
		col += width
		rest = rest[len(cluster):]
	}
	return out.String()
}

// WrapRange is a byte interval in the original immutable text. Wrapping owns
// these boundaries; paint and source projection must not infer them afterward.
type WrapRange struct{ Start, End int }

func WordWrap(s string, maxWidth int) []string {
	ranges, _ := WordWrapBreaks(s, maxWidth, 0, false)
	if ranges == nil {
		return []string{s}
	}
	lines := make([]string, len(ranges))
	for i, r := range ranges {
		lines[i] = s[r.Start:r.End]
	}
	return lines
}

// WordWrapRanges applies the existing word/grapheme wrap policy and returns
// source slices instead of rebuilding strings. Text, copy offsets and composer
// rune starts all derive from this one segmentation.
func WordWrapRanges(s string, maxWidth int) []WrapRange {
	rows, _ := WordWrapWindow(s, maxWidth, 0, false)
	return rows
}

// WordWrapWindow returns the first or last limit ranges of WordWrapRanges
// without allocating the ranges outside that window. A nonpositive limit
// keeps every range. The second result reports omitted rows.
func WordWrapWindow(s string, maxWidth, limit int, tail bool) ([]WrapRange, bool) {
	ranges, cut := WordWrapBreaks(s, maxWidth, limit, tail)
	if ranges == nil {
		return []WrapRange{{0, len(s)}}, false
	}
	return ranges, cut
}

// WordWrapBreaks is WordWrapWindow for callers that can reuse a fitting
// line. It returns nil in that case, without allocating a single-row slice.
func WordWrapBreaks(s string, maxWidth, limit int, tail bool) ([]WrapRange, bool) {
	if maxWidth <= 0 || VisibleWidth(s) <= maxWidth {
		return nil, false
	}
	var ranges []WrapRange
	cut, next := false, 0
	walkWordWrap(s, maxWidth, nil, func(start, end, _ int) {
		if limit <= 0 || len(ranges) < limit {
			ranges = append(ranges, WrapRange{start, end})
			return
		}
		cut = true
		if tail {
			ranges[next] = WrapRange{start, end}
			next = (next + 1) % limit
		}
	})
	if next != 0 {
		ranges = slices.Concat(ranges[next:], ranges[:next])
	}
	return ranges, cut
}

// walkWordWrap emits source boundaries and their display widths from the
// same segmentation. Only the last space and the text after it can affect
// the next break. Keep those offsets, not a cluster table for the input.
func walkWordWrap(s string, maxWidth int, objects []WrapRange, emit func(start, end, cells int)) {
	var state byte
	start, cells := 0, 0
	space, before, after := -1, 0, 0
	for pos := 0; pos < len(s); {
		at, limit := pos, len(s)
		if len(objects) > 0 {
			limit = objects[0].Start
		}
		var width int
		if pos == limit {
			end := objects[0].End
			width = VisibleWidth(s[pos:end])
			pos = end
			objects = objects[1:]
		} else {
			cluster, cw, _, next := ansi.DecodeSequence(s[pos:limit], state, nil)
			pos += len(cluster)
			width = cw
			state = next
		}
		// An oversized grapheme or object still takes one whole row.
		for at > start && cells+width > maxWidth {
			if space < 0 {
				emit(start, at, cells)
				start, cells = at, 0
			} else {
				emit(start, space, before)
				start, cells, space = space+1, cells-after, -1
			}
		}
		if s[at:pos] == " " {
			if at > start {
				space, before, after = at, cells, cells+width
			} else if start != 0 {
				start = pos // discard spaces only at a continuation boundary
				continue
			}
		}
		cells += width
	}
	if start < len(s) || s == "" {
		emit(start, len(s), cells)
	}
}

// TruncateStart keeps the end of plain text that fits in width cells, on one
// line: the newest words of a transcript.
func TruncateStart(s string, width int) string {
	plain := strings.Join(strings.Fields(StripAnsi(s)), " ")
	total := VisibleWidth(plain)
	if total <= width {
		return plain
	}
	for total > max(0, width-VisibleWidth("…")) {
		cluster, w := FirstGrapheme(plain)
		if cluster == "" {
			break
		}
		plain, total = plain[len(cluster):], total-w
	}
	return "…" + strings.TrimLeft(plain, " ")
}

func TruncateLine(s string, max int) string {
	plain := StripAnsi(s)
	if VisibleWidth(plain) <= max {
		return s
	}
	tailW := VisibleWidth("…")
	target := max - tailW
	if target < 0 {
		target = 0
	}
	rest := plain
	var result strings.Builder
	w := 0
	var state byte
	for len(rest) > 0 {
		cluster, cw, _, newState := ansi.DecodeSequence(rest, state, nil)
		if w+cw > target {
			break
		}
		result.WriteString(cluster)
		w += cw
		rest = rest[len(cluster):]
		state = newState
	}
	result.WriteString("…")
	return result.String()
}

// RuneRange is a half-open interval of logical runes on one line.
type RuneRange struct{ Start, End int }

// RuneWrapRow describes the source range and display width of one wrapped row.
type RuneWrapRow struct {
	RuneRange
	Cells int
}

// WordWrapRuneRows wraps one input line. Objects are ordered, disjoint
// rune ranges. Each consumes its full display width as a single wrap unit.
// An object wider than the column occupies a row by itself.
func WordWrapRuneRows(line []rune, width int, objects []RuneRange) []RuneWrapRow {
	text := string(line)
	if cells := VisibleWidth(text); width <= 0 || cells <= width {
		return []RuneWrapRow{{RuneRange: RuneRange{0, len(line)}, Cells: cells}}
	}
	// Move between source bytes and editor runes once in each direction.
	var spans []WrapRange
	rp, bp := 0, 0
	for _, obj := range objects {
		if obj.Start < rp || obj.End <= obj.Start || obj.End > len(line) {
			continue
		}
		bp += len(string(line[rp:obj.Start]))
		end := bp + len(string(line[obj.Start:obj.End]))
		spans = append(spans, WrapRange{bp, end})
		rp, bp = obj.End, end
	}
	var rows []RuneWrapRow
	rp, bp = 0, 0
	walkWordWrap(text, width, spans, func(start, end, cells int) {
		rp += utf8.RuneCountInString(text[bp:start])
		last := rp + utf8.RuneCountInString(text[start:end])
		rows = append(rows, RuneWrapRow{RuneRange: RuneRange{rp, last}, Cells: cells})
		rp, bp = last, end
	})
	return rows
}
