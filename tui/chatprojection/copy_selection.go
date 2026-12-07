package chatprojection

import (
	"strings"

	"crude/tui/bidi"
	"crude/tui/rendering"
)

// CopySelection reads semantic source ranges from native rows. A soft wrap has
// no source newline; decoration has no source range. Non-Markdown rows retain
// their established visible-text copy behavior. Only selected rows are visited.
func CopySelection(rows []MessageRow, startLine, startCol, endLine, endCol int) string {
	var out strings.Builder
	var prior rendering.CopyRange
	lastRow := -1
	lineIndex := 0
	emit := func(text string, source rendering.CopyRange, line int) {
		if text == "" && !source.Valid() {
			return
		}
		if source.Valid() {
			if prior.Text == source.Text && prior.Valid() && source.Start >= prior.Start && source.End <= prior.End {
				return
			}
			if prior.Text == source.Text && prior.Valid() && source.Start >= prior.End {
				out.WriteString(source.Text.Value[prior.End:source.End])
			} else {
				if out.Len() > 0 {
					if prior.Valid() && source.Text.Separator != "" {
						out.WriteString(source.Text.Separator)
					} else if line > lastRow {
						out.WriteString("\n")
					}
				}
				out.WriteString(source.String())
			}
			prior = source
		} else {
			if out.Len() > 0 && line > lastRow {
				out.WriteString(strings.Repeat("\n", line-lastRow))
			}
			out.WriteString(text)
			prior = rendering.CopyRange{}
		}
		lastRow = line
	}
	var table rendering.CopyRange
	tableLine := 0
	flushTable := func() {
		if table.Valid() {
			emit("", table, tableLine)
			table = rendering.CopyRange{}
		}
	}
	collect := func(text string, source rendering.CopyRange, line int) {
		if source.Valid() && source.Text.Table {
			if table.Text != source.Text {
				flushTable()
				table, tableLine = source, line
			} else {
				table.Start, table.End = min(table.Start, source.Start), max(table.End, source.End)
			}
			return
		}
		if text != "" || source.Valid() {
			flushTable()
			emit(text, source, line)
		}
	}
	for _, row := range rows {
		for index, plain := range row.Lines {
			line := lineIndex
			lineIndex++
			if line < startLine {
				continue
			}
			if line > endLine {
				flushTable()
				return out.String()
			}
			start, end := 0, 1<<30
			if line == startLine {
				start = startCol
			}
			if line == endLine {
				end = endCol
			}
			if index >= len(row.Native) {
				collect(rendering.ExtractVisibleRange(rendering.StripAnsi(plain), start, end), rendering.CopyRange{}, line)
				continue
			}
			native := row.Native[index]
			if native.prose != nil {
				for _, box := range native.prose.boxes {
					if box.Cell.Source.Start == box.Cell.Source.End && start <= box.Start+native.prose.shift && end >= box.End+native.prose.shift {
						collect("", box.Cell.Source, line)
					}
				}
			}
			col := 0
			for _, span := range native.Spans {
				width := rendering.VisibleWidth(span.Text)
				from, to := max(start-col, 0), min(end-col, width)
				if to > from && span.Copy.Valid() {
					source := span.Copy
					if source.End-source.Start == len(span.Text) {
						source.Start += cellBoundary(span.Text, from, false)
						source.End = span.Copy.Start + cellBoundary(span.Text, to, true)
					}
					collect("", source, line)
				}
				if to > from && !span.Copy.Valid() && !native.SourceAware {
					collect(rendering.ExtractVisibleRange(span.Text, from, to), rendering.CopyRange{}, line)
				}
				col += width
			}
		}
	}
	flushTable()
	return out.String()
}

// CopyAnchor retains source identity while a selected message reflows. It is a
// derivative of the immutable render source, not another text or selection owner.
type CopyAnchor struct {
	MessageID string
	Source    *rendering.CopyText
	Offset    int
	Trailing  bool
}

// cellBoundary converts a column to a byte boundary without ever counting a
// wide grapheme twice. The trailing edge includes a partially hit grapheme.
func cellBoundary(text string, col int, trailing bool) int {
	offset := 0
	for col > 0 && offset < len(text) {
		g, width := rendering.FirstGrapheme(text[offset:])
		if g == "" || (col < width && !trailing) {
			break
		}
		offset += len(g)
		col -= width
	}
	return offset
}

// DragBoundary resolves the ambiguous caret at the far edge of a bidi run.
// A drag in reading order uses the trailing edge of the run it started in,
// not an unrelated source position under the next visual cell. Table padding
// has its own edge affinity in AnchorAt, so leave a hit on that padding alone.
func (pl PaintLine) DragBoundary(line *bidi.Line, anchor, visual int) (int, bool) {
	if line == nil || anchor < 0 || anchor >= line.Span() {
		return 0, false
	}
	if pl.prose != nil && len(pl.prose.boxes) > 0 {
		target := line.Logical(visual) - pl.prose.shift
		inText := false
		for _, box := range pl.prose.boxes {
			if target >= box.ContentStart && target < box.ContentEnd && anchor-pl.prose.shift >= box.ContentStart && anchor-pl.prose.shift < box.ContentEnd {
				inText = true
				break
			}
		}
		if !inText {
			return 0, false
		}
	}
	from := line.Visual(anchor)
	if visual == from {
		return 0, false
	}
	step := 1
	if visual < from {
		step = -1
	}
	adjacent := line.BlocksFrom(visual - step)
	if len(adjacent) == 0 {
		return 0, false
	}
	b := adjacent[0]
	end := b.Logical + b.Width
	forward := (step == 1 && b.Level%2 == 0 && visual == b.Visual+b.Width) || (step < 0 && b.Level%2 == 1 && visual == b.Visual-1)
	return end, b.Unit >= 0 && forward && end-anchor == (visual-from)*step
}

// AnchorAt maps a projected row and logical column to a source anchor.
// The trailing edge includes a grapheme that the selection partly covers.
func AnchorAt(rows []MessageRow, line, col int, trailing bool) (CopyAnchor, bool) {
	global := 0
	for _, row := range rows {
		if line >= global+len(row.Lines) {
			global += len(row.Lines)
			continue
		}
		at := line - global
		if at < 0 || at >= len(row.Native) || !row.Native[at].SourceAware {
			return CopyAnchor{}, false
		}
		native := row.Native[at]
		var domain rendering.CopyRange
		if native.prose != nil {
			shift := native.prose.shift
			for _, box := range native.prose.boxes {
				if col >= box.Start+shift && col < box.End+shift {
					domain = box.Cell.Source
					if box.Cell.RTL && bidi.Current().Arrange {
						switch {
						case col < box.ContentStart+shift:
							col = box.ContentEnd + shift
						case col >= box.ContentEnd+shift:
							col = box.ContentStart + shift
						}
					}
					break
				}
			}
		}
		x := 0
		var last CopyAnchor
		for _, span := range native.Spans {
			width := rendering.VisibleWidth(span.Text)
			if span.Copy.Valid() && (!domain.Valid() || span.Copy.Text == domain.Text && span.Copy.Start >= domain.Start && span.Copy.End <= domain.End) {
				if col < x && last.Source != nil {
					return last, true
				}
				last = CopyAnchor{MessageID: row.ID, Source: span.Copy.Text, Offset: span.Copy.End, Trailing: true}
				if col < x+width || (trailing && col == x+width) {
					offset := span.Copy.Start
					if span.Copy.End-span.Copy.Start == len(span.Text) {
						offset += cellBoundary(span.Text, max(0, col-x), trailing)
					} else if trailing && col > x {
						offset = span.Copy.End
					}
					last.Offset = offset
					last.Trailing = trailing
					return last, true
				}
			}
			x += width
		}
		if last.Source == nil && domain.Valid() {
			last = CopyAnchor{MessageID: row.ID, Source: domain.Text, Offset: domain.End}
		}
		return last, last.Source != nil
	}
	return CopyAnchor{}, false
}

// LocateAnchor finds the projected row and logical column for a retained
// source anchor after reflow.
func LocateAnchor(rows []MessageRow, anchor CopyAnchor) (line, col int, ok bool) {
	if anchor.Source == nil {
		return 0, 0, false
	}
	global := 0
	for _, row := range rows {
		if row.ID != anchor.MessageID {
			global += len(row.Lines)
			continue
		}
		for y, native := range row.Native {
			x := 0
			for _, span := range native.Spans {
				r := span.Copy
				at := anchor.Offset
				inRange := r.Start <= at && at < r.End
				if anchor.Trailing {
					inRange = r.Start < at && at <= r.End
				}
				if inRange && r.Valid() && (r.Text == anchor.Source ||
					(r.Text.Fragment == anchor.Source.Fragment && r.Text.Block == anchor.Source.Block &&
						strings.HasPrefix(r.Text.Value, anchor.Source.Value))) {
					col := 0
					if r.End-r.Start == len(span.Text) {
						col = rendering.VisibleWidth(span.Text[:anchor.Offset-r.Start])
					} else if anchor.Offset == r.End {
						col = rendering.VisibleWidth(span.Text)
					}
					return global + y, x + col, true
				}
				x += rendering.VisibleWidth(span.Text)
			}
		}
		return 0, 0, false
	}
	return 0, 0, false
}

// SourceSelectionRanges projects one logical source selection into a painted row.
// Only spans from that source are highlighted, not adjacent table cells, rails
// or wrap padding. Expanded source units remain atomic in both copy and paint.
func SourceSelectionRanges(dst []bidi.ColumnRange, line PaintLine, selection rendering.CopyRange) []bidi.ColumnRange {
	col := 0
	for _, span := range line.Spans {
		width := rendering.VisibleWidth(span.Text)
		source := span.Copy
		if source.Valid() && source.Text == selection.Text {
			from, to := max(source.Start, selection.Start), min(source.End, selection.End)
			if to > from {
				a, b := col, col+width
				if source.End-source.Start == len(span.Text) {
					a += rendering.VisibleWidth(span.Text[:from-source.Start])
					b = col + rendering.VisibleWidth(span.Text[:to-source.Start])
				}
				if n := len(dst); n > 0 && dst[n-1].End == a {
					dst[n-1].End = b
				} else {
					dst = append(dst, bidi.ColumnRange{Start: a, End: b})
				}
			}
		}
		col += width
	}
	return dst
}
