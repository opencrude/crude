package chatprojection

import (
	"strings"

	"crude/tui/rendering"
	"crude/tui/ui"
)

// MarkdownBlockRows renders one top-level block of a parsed document
// (rendering.MarkdownRenderer.ParseBlocks) on its own. A block's own leading
// and trailing margins are layout, not content: a document puts exactly one
// MarkdownBlockSeparator between two blocks, as a whole rendering does. The
// Markdown file preview and the thinking body share this rule, so a block
// paints the same text, styles, links and copy sources in both.
func MarkdownBlockRows(md *rendering.MarkdownRenderer, tokens *ui.TokenSet, doc rendering.MarkdownDocument) []PaintLine {
	projection, err := md.RenderParsedMapped(doc)
	if err != nil {
		return nil
	}
	rows := BridgeSourceRows(projection, tokens)
	for len(rows) > 0 && LayoutOnlyRow(rows[0]) {
		rows = rows[1:]
	}
	for len(rows) > 0 && LayoutOnlyRow(rows[len(rows)-1]) {
		rows = rows[:len(rows)-1]
	}
	return rows
}

// LayoutOnlyRow reports a row with no source text, link, action, picture or
// background.
func LayoutOnlyRow(line PaintLine) bool {
	if line.picture != nil {
		return false
	}
	for _, span := range line.Spans {
		if span.Copy.Valid() && span.Copy.Text.Code || strings.TrimSpace(span.Text) != "" || span.Link != nil || span.Action != nil || span.BgSet || span.BGSet {
			return false
		}
	}
	return true
}

// MarkdownBlockSeparator is the blank full-width row between two blocks: the
// padding row a whole-document rendering puts there.
func MarkdownBlockSeparator(width int) PaintLine {
	return PaintLine{SourceAware: true, Spans: []RowSpan{{Text: strings.Repeat(" ", max(0, width)), Role: ui.ColorFg}}}
}
