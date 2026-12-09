package chatprojection

import (
	"strings"
	"unicode/utf8"

	"crude/tui/rendering"
	"crude/tui/theme"
	"crude/tui/ui"
)

// MarkdownReaderImage prepares an image that the Markdown names for at most
// maxCols cells. It returns false to keep the image as text.
type MarkdownReaderImage func(image rendering.MarkdownImage, maxCols int) (ui.TextImage, bool)

// MarkdownReaderContent lays out Markdown for a read-only text reader. It
// keeps the chat renderer's styles, without its links and trailing padding.
// Prepared images take their own rows before the rest of their block, with
// their description beside them. Run it off the UI goroutine.
func MarkdownReaderContent(source string, width int, th *theme.Theme, images MarkdownReaderImage) (string, []ui.TextStyleRun, []ui.TextImage) {
	if th == nil {
		th = theme.DefaultDark()
	}
	width = max(1, width)
	md := rendering.MakeMdRenderer(width, th)
	tokens := ui.NewTokenSet(th)
	var text strings.Builder
	var runs []ui.TextStyleRun
	var shown []ui.TextImage
	offset, line := 0, 0
	newline := func(n int) {
		text.WriteString(strings.Repeat("\n", n))
		offset, line = offset+n, line+n
	}
	for _, block := range md.ParseBlocks(source, rendering.MarkdownLinks{}).Blocks {
		var blockImages []ui.TextImage
		var captions []string
		if images != nil {
			// A reader line must fit beside the reader's scrollbar.
			maxCols := max(1, width-1)
			block.Document.RemoveImages(func(img rendering.MarkdownImage) bool {
				if ready, ok := images(img, maxCols); ok && ready.Cols > 0 && ready.Cols <= maxCols && ready.Rows > 0 {
					blockImages, captions = append(blockImages, ready), append(captions, img.Alt)
					return true
				}
				return false
			})
		}
		lines := MarkdownBlockRows(md, tokens, block.Document)
		if len(lines) == 0 && len(blockImages) == 0 {
			continue
		}
		if text.Len() > 0 {
			newline(2)
		}
		started := false
		for i, img := range blockImages {
			for row := range img.Rows {
				if started {
					newline(1)
				}
				started = true
				if row == 0 {
					img.Line = line
				}
				text.WriteString(strings.Repeat(" ", img.Cols))
				offset += img.Cols
				if caption := strings.TrimSpace(captions[i]); row == 0 && caption != "" && width-1-img.Cols > 3 {
					caption = rendering.TruncateVisual(caption, width-1-img.Cols-2, "…")
					text.WriteString("  " + caption)
					n := utf8.RuneCountInString(caption)
					runs = append(runs, ui.TextStyleRun{Start: offset + 2, End: offset + 2 + n, Style: ui.TextStyle{Role: ui.ColorMuted}})
					offset += 2 + n
				}
			}
			shown = append(shown, img)
		}
		for _, row := range lines {
			if started {
				newline(1)
			}
			started = true
			offset = appendReaderLine(&text, &runs, row, offset)
		}
	}
	return text.String(), runs, shown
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
