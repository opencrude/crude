package chatprojection

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// Keep the measurement pass only until this message has finished layout.
// A cache eviction cannot undo a completed measurement.
type pictureMessage struct {
	layout  *markdownlive.ReadLayout
	pending bool
}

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
	// A resize reads the same reply at a new width. Keep its parse, as the
	// earlier reflow cache did, and keep the rows of the two most recent
	// widths, so a divider that moves back and forth lays it out once.
	var entry preparedMarkdown
	cache := c.markdownReflow
	cached := cache != nil && id != "" && len(source) <= markdownReflowMaxText
	if cached {
		entry = cache.entries[id]
		if entry.source != source || entry.reply == nil {
			entry = preparedMarkdown{source: source, reply: make(map[int]*rendering.CopyText)}
		}
		for _, laid := range entry.laidOut {
			if laid.rows != nil && laid.width == c.contentWidth {
				cache.retain(id, entry)
				return laid.rows, true
			}
		}
	}
	if entry.read == nil {
		entry.read = markdownlive.ParseRead(presentPlan(replyBody(source), true))
	}
	reader := markdownlive.Reader{Labels: labels, Pictures: pictures, Layout: c.pictureLayout}
	if reader.Layout == nil {
		reader.Layout = entry.read.Layout()
	}
	rows, used, pending := reader.Read(entry.read, c.contentWidth)
	if used && c.notePictures != nil && id != "" {
		c.notePictures(id, pictureMessage{reader.Layout, pending})
	}
	result := documentRows(rows, c.contentWidth, rendering.MarkdownLinks{}, entry.reply)
	if cached {
		// A reply that names pictures renders again when they change, so
		// only rows without pictures are kept. The theme, the project root
		// and the source each clear the cache.
		if !used {
			entry.laidOut[1], entry.laidOut[0] = entry.laidOut[0], replyWidth{width: c.contentWidth, rows: result}
		}
		cache.retain(id, entry)
	}
	return result, true
}

// replyBody sanitizes a reply for the terminal. Sanitation normalizes line
// endings, so preserve real CRLF in copy ranges, including mixed line
// endings in literal code.
func replyBody(source string) string {
	if !strings.Contains(source, "\r\n") {
		return rendering.SanitizeForTerminal(source)
	}
	parts := strings.Split(source, "\r\n")
	for i := range parts {
		parts[i] = rendering.SanitizeForTerminal(parts[i])
	}
	return strings.Join(parts, "\r\n")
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
			action := ui.LinkAction(run.Link)
			if run.Image != "" && run.Link == nil {
				action = &ui.Action{ID: ui.ImageLinkActionID, Payload: ui.ImageLink{Destination: run.Image, Document: links.Self}}
			}
			pl.Spans[j] = RowSpan{Text: run.Text, Role: ui.ColorFg, FGSet: !run.FG.IsDefault(), FGColor: run.FG, BGSet: !run.BG.IsDefault(), BGColor: run.BG, Attr: run.Attr, Link: run.Link, Action: action, Copy: run.Copy}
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
