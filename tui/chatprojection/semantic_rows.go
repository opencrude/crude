package chatprojection

import (
	"slices"
	"sort"
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/ui"
)

func buildUserHeader(username, timeLabel string, innerW int, suppressHeader bool, actions ...RowSpan) PaintLine {
	if suppressHeader {
		return PaintLine{}
	}
	label := username + " "
	pl := PaintLine{Spans: []RowSpan{
		{Text: label, Role: ui.ColorFg, Attr: cell.AttrBold},
	}}
	return padHeaderWithTime(pl, timeLabel, innerW, actions...)
}

func buildAssistantHeader(modelName string, incomplete bool, timeLabel string, innerW int, suppressHeader bool, actions ...RowSpan) PaintLine {
	if suppressHeader {
		return PaintLine{}
	}
	var label string
	var role ui.SemanticColor
	var attr cell.Attrs
	if incomplete {
		label = "Crude " + modelName + " · partial "
		role = ui.ColorMuted
		attr = cell.AttrBold
	} else {
		label = "Crude " + modelName + " "
		role = ui.ColorAccent2
		attr = cell.AttrBold
	}
	pl := PaintLine{Spans: []RowSpan{{Text: label, Role: role, Attr: attr}}}
	return padHeaderWithTime(pl, timeLabel, innerW, actions...)
}

// padHeaderWithTime puts the time at the right end of a header and the last
// action after it, where every message has one. The other actions stand before
// the time, so that a message without them leaves no gap: the rule goes on
// instead. Without room the actions go first, then the time.
func padHeaderWithTime(header PaintLine, timeLabel string, innerW int, actions ...RowSpan) PaintLine {
	if len(actions) > 0 {
		actions = slices.Clone(actions)
		for i := range actions[:len(actions)-1] {
			// The rule already ends with a space, and an icon can paint into the
			// cell after it: move the free cells to the side of the time. The
			// wide action for a finger keeps its place.
			if label := strings.TrimLeft(actions[i].Text, " "); len(actions[i].Text)-len(label) == 2 {
				actions[i].Text = label + " "
			}
		}
		width := 0
		for _, action := range actions {
			width += rendering.VisibleWidth(action.Text)
		}
		if header.VisibleWidth()+4+rendering.VisibleWidth(timeLabel)+width <= innerW {
			line := padHeaderWithTime(header, timeLabel, innerW-width)
			at, last := len(line.Spans), len(actions)-1
			if timeLabel != "" {
				at--
			}
			line.Spans = append(slices.Insert(line.Spans, at, actions[:last]...), actions[last])
			return line
		}
	}
	lineW := header.VisibleWidth()
	timeW := rendering.VisibleWidth(timeLabel)
	if lineW+1+timeW > innerW {
		timeLabel = ""
		timeW = 0
	}
	sp := innerW - lineW - timeW
	spans := append([]RowSpan{}, header.Spans...)
	// A faint rule carries the header across available space without putting a
	// colored block behind the name. Keep short/narrow headers readable.
	if sp >= 3 {
		spans = append(spans, RowSpan{Text: " ", Role: ui.ColorBorder},
			RowSpan{Text: strings.Repeat("─", sp-2), Role: ui.ColorBorder})
		if timeLabel != "" {
			spans = append(spans, RowSpan{Text: " ", Role: ui.ColorBorder})
		} else {
			spans = append(spans, RowSpan{Text: "─", Role: ui.ColorBorder})
		}
	} else if timeLabel != "" {
		spans = append(spans, RowSpan{Text: " ", Role: ui.ColorFg})
	}
	if timeLabel != "" {
		spans = append(spans, RowSpan{Text: timeLabel, Role: ui.ColorMuted})
	}
	return PaintLine{Spans: spans, HeaderRule: true}
}

func buildPlainBodyLine(text string) PaintLine {
	if text == "" {
		return PaintLine{Spans: []RowSpan{{Text: "", Role: ui.ColorFg}}}
	}
	return PaintLine{Spans: []RowSpan{{Text: text, Role: ui.ColorFg}}}
}

func buildPlainBodyLines(texts []string) []PaintLine {
	out := make([]PaintLine, len(texts))
	for i, t := range texts {
		out[i] = buildPlainBodyLine(t)
	}
	return out
}

type referenceTextRange struct {
	start int
	end   int
}

// userReferenceLabels falls back to generated attachment labels for sessions
// persisted before reference-label display metadata existed.
func userReferenceLabels(content string, labels []string) []string {
	if len(labels) > 0 {
		return labels
	}
	var inferred []string
	seen := make(map[string]bool)
	for offset := 0; offset < len(content); {
		start := strings.IndexByte(content[offset:], '[')
		if start < 0 {
			break
		}
		start += offset
		closeAt := strings.IndexByte(content[start:], ']')
		if closeAt < 0 {
			break
		}
		end := start + closeAt + 1
		label := content[start:end]
		if generatedReferenceLabel(label) && !seen[label] {
			seen[label] = true
			inferred = append(inferred, label)
		}
		offset = end
	}
	return inferred
}

func generatedReferenceLabel(label string) bool {
	if len(label) < 3 || label[0] != '[' || label[len(label)-1] != ']' {
		return false
	}
	inner := label[1 : len(label)-1]
	for _, prefix := range []string{"Pasted Text File", "Pasted Text", "Pasted IMG", "File"} {
		if !strings.HasPrefix(inner, prefix) {
			continue
		}
		suffix := inner[len(prefix):]
		if suffix == "" {
			return false
		}
		for _, ch := range suffix {
			if ch < '0' || ch > '9' {
				return false
			}
		}
		return true
	}
	return false
}

// styleReferenceLabels gives sent attachment labels the same semantic chip
// treatment as the composer: bold Accent2 text on Selection background. It
// splits existing markdown spans rather than flattening them, so surrounding
// user markdown keeps its original styling.
func styleReferenceLabels(line PaintLine, labels []string) PaintLine {
	if len(labels) == 0 || len(line.Spans) == 0 {
		return line
	}
	plain := line.PlainText()
	ranges := referenceLabelRanges(plain, labels)
	if len(ranges) == 0 {
		return line
	}

	styled := line
	styled.Spans = nil
	spanStart := 0
	for _, span := range line.Spans {
		spanEnd := spanStart + len(span.Text)
		cuts := []int{0, len(span.Text)}
		for _, rr := range ranges {
			if rr.end <= spanStart || rr.start >= spanEnd {
				continue
			}
			cuts = append(cuts,
				max(0, rr.start-spanStart),
				min(len(span.Text), rr.end-spanStart),
			)
		}
		sort.Ints(cuts)
		uniqueCuts := cuts[:0]
		for _, cut := range cuts {
			if len(uniqueCuts) == 0 || uniqueCuts[len(uniqueCuts)-1] != cut {
				uniqueCuts = append(uniqueCuts, cut)
			}
		}
		for i := 0; i+1 < len(uniqueCuts); i++ {
			start, end := uniqueCuts[i], uniqueCuts[i+1]
			if start == end {
				continue
			}
			fragment := span.Slice(start, end)
			absolute := spanStart + start
			if referenceRangeContains(ranges, absolute) {
				fragment.Role = ui.ColorAccent2
				fragment.BgRole = ui.ColorSelection
				fragment.BgSet = true
				fragment.FGSet = false
				fragment.BGSet = false
				fragment.Attr |= cell.AttrBold
			}
			styled.Spans = append(styled.Spans, fragment)
		}
		spanStart = spanEnd
	}
	return styled
}

func referenceLabelRanges(text string, labels []string) []referenceTextRange {
	var ranges []referenceTextRange
	for _, label := range labels {
		if label == "" {
			continue
		}
		for offset := 0; offset <= len(text)-len(label); {
			index := strings.Index(text[offset:], label)
			if index < 0 {
				break
			}
			start := offset + index
			end := start + len(label)
			ranges = append(ranges, referenceTextRange{start: start, end: end})
			offset = end
		}
	}
	sort.Slice(ranges, func(i, j int) bool {
		if ranges[i].start == ranges[j].start {
			return ranges[i].end > ranges[j].end
		}
		return ranges[i].start < ranges[j].start
	})
	filtered := ranges[:0]
	lastEnd := -1
	for _, rr := range ranges {
		if rr.start < lastEnd {
			continue
		}
		filtered = append(filtered, rr)
		lastEnd = rr.end
	}
	return filtered
}

func referenceRangeContains(ranges []referenceTextRange, offset int) bool {
	for _, rr := range ranges {
		if offset >= rr.start && offset < rr.end {
			return true
		}
		if rr.start > offset {
			return false
		}
	}
	return false
}

func buildThinkingBodyLine(line string, firstLine bool, spinFrame int, active, interrupted bool) PaintLine {
	return thinkingBodyRow([]RowSpan{{Text: line}}, firstLine, spinFrame, active, interrupted)
}

// thinkingBodyRow paints text spans in thought ink behind the thinking rail.
// The spans keep their copy sources.
func thinkingBodyRow(text []RowSpan, firstLine bool, spinFrame int, active, interrupted bool) PaintLine {
	spans := make([]RowSpan, 1, 2+len(text))
	spans[0] = RowSpan{Text: "│ ", Role: ui.ColorBorder}
	if firstLine {
		dot := "● "
		dotRole := ui.ColorMuted
		switch {
		case active:
			dot = ui.ActivityDot(spinFrame) + " "
			dotRole = ui.ColorAccent
		case interrupted:
			dotRole = ui.ColorWarning
		}
		spans = append(spans, RowSpan{Text: dot, Role: dotRole})
	} else {
		spans = append(spans, RowSpan{Text: "  ", Role: ui.ColorBorder})
	}
	for _, span := range text {
		span.Role, span.Attr = ui.ColorMuted, cell.AttrItalic
		spans = append(spans, span)
	}
	return PaintLine{Spans: spans}
}

// insertBlockCursor inserts the streaming caret before span at. When layout
// padding follows, the caret replaces its first cell, so the row keeps its
// width and background.
func insertBlockCursor(pl PaintLine, at, frame int, activeTyping bool) PaintLine {
	caret := RowSpan{Text: "█", Role: ui.ColorAccent}
	if !activeTyping && !ui.BlinkOn(frame) {
		caret = RowSpan{Text: " ", Role: ui.ColorFg}
	}
	at = max(0, min(at, len(pl.Spans)))
	spans := make([]RowSpan, 0, len(pl.Spans)+2)
	spans = append(spans, pl.Spans[:at]...)
	rest := pl.Spans[at:]
	if len(rest) > 0 && isLayoutPadding(rest[0]) {
		pad := rest[0]
		caret.BgRole, caret.BgSet, caret.BGColor, caret.BGSet = pad.BgRole, pad.BgSet, pad.BGColor, pad.BGSet
		spans = append(spans, caret)
		if pad.Text = pad.Text[1:]; pad.Text != "" {
			spans = append(spans, pad)
		}
		rest = rest[1:]
	} else {
		spans = append(spans, caret)
	}
	pl.Spans = append(spans, rest...)
	return pl
}

// isLayoutPadding reports a span that only fills the row: spaces with no
// source, link or action.
func isLayoutPadding(span RowSpan) bool {
	return span.Text != "" && strings.Trim(span.Text, " ") == "" && !span.Copy.Valid() && span.Link == nil && span.Action == nil
}
