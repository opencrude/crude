package chatprojection

import (
	"strings"
	"unicode/utf8"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// MarkdownReaderText lays out Markdown for a plain read-only text reader with
// the chat's renderer: the same blocks, wrapping, colours and emphasis, joined
// by one blank line, without row chrome or links. Trailing layout padding is
// removed so the reader can measure and copy the text. It does CPU work; call
// it off the UI goroutine.
func MarkdownReaderText(source string, width int, th *theme.Theme) (string, []ui.TextStyleRun) {
	if th == nil {
		th = theme.DefaultDark()
	}
	width = max(1, width)
	md := rendering.MakeMdRenderer(width, th)
	tokens := ui.NewTokenSet(th)
	var text strings.Builder
	var runs []ui.TextStyleRun
	offset := 0
	for _, block := range md.ParseBlocks(source, rendering.MarkdownLinks{}).Blocks {
		lines := MarkdownBlockRows(md, tokens, block.Document)
		if len(lines) == 0 {
			continue
		}
		if text.Len() > 0 {
			text.WriteString("\n\n")
			offset += 2
		}
		for i, line := range lines {
			if i > 0 {
				text.WriteByte('\n')
				offset++
			}
			offset = appendReaderLine(&text, &runs, line, offset)
		}
	}
	return text.String(), runs
}

// appendReaderLine writes one painted row and returns the next rune offset.
func appendReaderLine(text *strings.Builder, runs *[]ui.TextStyleRun, line PaintLine, offset int) int {
	keep := 0
	for _, span := range line.Spans {
		keep += utf8.RuneCountInString(span.Text)
	}
	keep -= trailingSpaces(line.Spans)
	for _, span := range line.Spans {
		if keep <= 0 {
			break
		}
		value := span.Text
		if n := utf8.RuneCountInString(value); n > keep {
			value = string([]rune(value)[:keep])
		}
		n := utf8.RuneCountInString(value)
		text.WriteString(value)
		style := ui.TextStyle{Role: span.Role, FG: span.FGColor, FGSet: span.FGSet,
			BgRole: span.BgRole, BgSet: span.BgSet, BG: span.BGColor, BGSet: span.BGSet, Attr: span.Attr}
		if n > 0 && style != (ui.TextStyle{Role: ui.ColorFg}) {
			if last := len(*runs) - 1; last >= 0 && (*runs)[last].End == offset && (*runs)[last].Style == style {
				(*runs)[last].End += n
			} else {
				*runs = append(*runs, ui.TextStyleRun{Start: offset, End: offset + n, Style: style})
			}
		}
		offset += n
		keep -= n
	}
	return offset
}

func trailingSpaces(spans []RowSpan) int {
	count := 0
	for i := len(spans) - 1; i >= 0; i-- {
		value := spans[i].Text
		trimmed := strings.TrimRight(value, " ")
		count += utf8.RuneCountInString(value) - utf8.RuneCountInString(trimmed)
		if trimmed != "" {
			break
		}
	}
	return count
}
