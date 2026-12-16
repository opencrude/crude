package chatprojection

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// replyRows uses the same block layout for completed stream prefixes,
// finished replies and hydrated messages. Thinking has its own budgeted path.
func (c renderContext) replyRows(source, id string) ([]PaintLine, bool) {
	if source == "" || plainMarkdown(source) {
		return nil, false
	}
	var pictures *markdownlive.ReadPictures
	if p, ok := c.pictures.(interface {
		MarkdownPictures() *markdownlive.ReadPictures
	}); ok {
		pictures = p.MarkdownPictures()
	}
	labels := ui.FileLabels{Paths: c.projectPaths, Tokens: c.tokens}
	if labels.Tokens == nil {
		labels.Tokens = ui.NewTokenSet(c.th)
	}
	// Terminal sanitation normalizes line endings. Preserve real CRLF in
	// copy ranges, including mixed line endings in literal code.
	body := rendering.SanitizeForTerminal(source)
	if strings.Contains(source, "\r\n") {
		parts := strings.Split(source, "\r\n")
		for i := range parts {
			parts[i] = rendering.SanitizeForTerminal(parts[i])
		}
		body = strings.Join(parts, "\r\n")
	}
	reader := markdownlive.Reader{Labels: labels, Pictures: pictures}
	rows, used, pending := reader.ReadRows(presentPlan(body, true), c.contentWidth)
	if used && c.notePictures != nil && id != "" {
		c.notePictures(id, pending)
	}
	var retained map[int]*rendering.CopyText
	if cache := c.markdownReflow; cache != nil && id != "" && len(source) <= markdownReflowMaxText {
		entry := cache.entries[id]
		if entry.source != source || entry.reply == nil {
			entry = preparedMarkdown{source: source, reply: make(map[int]*rendering.CopyText)}
		}
		retained = entry.reply
		cache.retain(id, entry)
	}
	return documentRows(rows, c.contentWidth, rendering.MarkdownLinks{}, retained), true
}

// DocumentRows projects document layout into the same paint, bidi and
// action coordinates for notebooks and transcript replies.
func DocumentRows(rows []markdownlive.ReadRow, width int, links rendering.MarkdownLinks) []PaintLine {
	return documentRows(rows, width, links, nil)
}

func documentRows(rows []markdownlive.ReadRow, width int, links rendering.MarkdownLinks, retained map[int]*rendering.CopyText) []PaintLine {
	prose := proseBuilder{independent: true}
	defer prose.finish()
	result := make([]PaintLine, len(rows))
	for i, r := range rows {
		pl := &result[i]
		pl.SourceAware, pl.mappedMarkdown = true, true
		if r.Media != nil {
			pl.picture = &pictureRow{media: r.Media}
		}
		pl.Spans = make([]RowSpan, len(r.Runs))
		for j, run := range r.Runs {
			if links.Base != "" && run.Link.File() {
				run.Link = cell.NewLink(rendering.ResolveMarkdownLink(run.Link.Target(), links), "")
			}
			if t := run.Copy.Text; t != nil && retained != nil {
				if old := retained[t.Block]; old != nil && old.Value == t.Value {
					run.Copy.Text = old
				} else {
					retained[t.Block] = t
				}
			}
			pl.Spans[j] = RowSpan{Text: run.Text, Role: ui.ColorFg, FGSet: !run.FG.IsDefault(), FGColor: run.FG, BGSet: !run.BG.IsDefault(), BGColor: run.BG, Attr: run.Attr, Link: run.Link, Action: ui.LinkAction(run.Link), Copy: run.Copy}
		}
		if r.Media != nil || r.Table {
			pl.prose = boxedProseLine(pl.Spans, r.Geometry)
			if r.Line != nil {
				if pl.prose == nil {
					pl.prose = &proseLine{}
				}
				pl.prose.native = r.Line
			}
		} else {
			pl.prose, pl.code = prose.build(pl.Spans, r.Geometry)
		}
		pl.setBlockWidth(width)
	}
	return result
}
