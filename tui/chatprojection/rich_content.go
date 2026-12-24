package chatprojection

import (
	"slices"
	"strings"
	"unicode/utf8"

	"crude/tui/bidi"
	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// Rich content is one contract for every surface that shows documents: the
// chat, the SVG status and the editor's documentation readers
// project their content into PaintLine rows. A row keeps its links (with the
// action a click runs, ui.LinkAction), its copy source and its pictures; no
// surface flattens rows into styled text. See docs/reference/rich-content.md.

// PictureSource prepares the images that a document names. Picture returns
// the picture of an image for at most maxCols cells, or nil to keep the image
// as a link in the text. pending reports an image that is still being
// prepared: the source asks the surface's owner to render again when it is
// ready. A source on a worker may prepare the picture before it returns.
type PictureSource interface {
	Picture(image rendering.MarkdownImage, maxCols int) (picture *ui.Picture, pending bool)
}

// PictureWatch passes pictures through from Source and records whether any
// was still being prepared, so its owner knows to render again when the
// pictures are ready.
type PictureWatch struct {
	Source  PictureSource
	Layout  *markdownlive.ReadLayout
	Pending bool
}

// Picture implements PictureSource.
func (w *PictureWatch) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	var picture *ui.Picture
	var pending bool
	if p, ok := w.Source.(interface {
		PictureWithLayout(rendering.MarkdownImage, int, *markdownlive.ReadLayout) (*ui.Picture, bool)
	}); ok {
		if w.Layout == nil {
			w.Layout = &markdownlive.ReadLayout{}
		}
		picture, pending = p.PictureWithLayout(image, maxCols, w.Layout)
	} else {
		picture, pending = w.Source.Picture(image, maxCols)
	}
	w.Pending = w.Pending || pending
	return picture, pending
}

// PictureRows lays out a picture at content column x of a document width
// cells wide. The first row describes the picture beside it when there is
// room. open is what a click on the picture opens; nil opens nothing.
func PictureRows(picture *ui.Picture, caption string, open *cell.Link, x, width int) []PaintLine {
	return pictureRows(picture, caption, open, ui.LinkAction(open), x, width)
}

func pictureRows(picture *ui.Picture, caption string, open *cell.Link, action *ui.Action, x, width int) []PaintLine {
	if picture == nil || picture.Rows <= 0 || picture.Cols <= 0 {
		return nil
	}
	x = max(0, min(x, width-picture.Cols))
	caption = strings.Join(strings.Fields(caption), " ")
	room := width - x - picture.Cols - 2
	rows := make([]PaintLine, picture.Rows)
	for row := range picture.Rows {
		spans := make([]RowSpan, 0, 4)
		if x > 0 {
			spans = append(spans, RowSpan{Text: strings.Repeat(" ", x), Role: ui.ColorFg})
		}
		spans = append(spans, RowSpan{Text: strings.Repeat(" ", picture.Cols), Role: ui.ColorFg, Link: open, Action: action})
		if row == 0 && caption != "" && room >= 4 {
			spans = append(spans, RowSpan{Text: "  ", Role: ui.ColorFg},
				RowSpan{Text: rendering.TruncateVisual(caption, room, "…"), Role: ui.ColorMuted, Link: open, Action: action})
		}
		rows[row] = PaintLine{Spans: spans, SourceAware: true, picture: &pictureRow{picture: picture, row: row, x: x}}
	}
	return rows
}

// MarkdownBlockContent renders one top-level block (see MarkdownBlockRows)
// with its images. Each image that pictures prepares takes its own rows
// before the block's text, with its description beside it. Any other image
// stays in the text as a link to its file or address. It changes doc.
func MarkdownBlockContent(md *rendering.MarkdownRenderer, tokens *ui.TokenSet, doc rendering.MarkdownDocument, pictures PictureSource, width int) []PaintLine {
	var lifted []PaintLine
	if pictures != nil {
		doc.RemoveImages(func(image rendering.MarkdownImage) bool {
			picture, _ := pictures.Picture(image, width)
			if picture == nil || picture.Cols > width {
				return false
			}
			link := pictureLink(image)
			action := ui.LinkAction(link)
			if image.Link == "" && link == nil {
				action = &ui.Action{ID: ui.ImageLinkActionID, Payload: ui.ImageLink{Destination: image.Destination}}
			}
			lifted = append(lifted, pictureRows(picture, md.ImageCaption(image), link, action, 0, width)...)
			return true
		})
	}
	return append(lifted, MarkdownBlockRows(md, tokens, doc)...)
}

// MarkdownRows renders a Markdown document block by block for a
// read-only surface that is width cells wide. links resolve the
// document's relative destinations.
func MarkdownRows(md *rendering.MarkdownRenderer, tokens *ui.TokenSet, source string, links rendering.MarkdownLinks, pictures PictureSource, width int) []PaintLine {
	var rows []PaintLine
	for _, block := range md.ParseBlocks(source, links).Blocks {
		lines := MarkdownBlockContent(md, tokens, block.Document, pictures, width)
		if len(lines) == 0 {
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, MarkdownBlockSeparator(width))
		}
		rows = append(rows, lines...)
	}
	return rows
}

// pictureLink keeps the enclosing link of a badge or the image file address.
// Embedded bytes belong only in the viewer action.
func pictureLink(image rendering.MarkdownImage) *cell.Link {
	target := image.Link
	if target == "" && (len(image.Destination) <= 5 || !strings.EqualFold(image.Destination[:5], "data:")) {
		target = image.Destination
	}
	if target == "" {
		return nil
	}
	return cell.NewLink(target, "")
}

// TextRows wraps plain text for a reader that is width cells wide. Its web
// addresses and file references are links (rendering.TextLinks), so a plain
// reader opens the same links as a document. roles gives single runes a
// color, by rune offset. Tabs show as four spaces.
func TextRows(text string, width int, roles map[int]ui.SemanticColor) []PaintLine {
	return ProjectTextRows(text, width, roles, ui.FileLabels{})
}

// ProjectTextRows keeps original destinations while wrapping the displayed
// file names. Role offsets belong to source text, before icons and shortening.
func ProjectTextRows(text string, width int, roles map[int]ui.SemanticColor, labels ui.FileLabels) []PaintLine {
	var colors []textRowColor
	if len(roles) > 0 {
		index, tabs := 0, 0
		for offset, r := range text {
			if role, ok := roles[index]; ok {
				colors = append(colors, textRowColor{at: offset + tabs*3, role: role})
			}
			if r == '\t' {
				tabs++
			}
			index++
		}
	}
	text = strings.ReplaceAll(text, "\t", "    ")
	text, links := labels.TextLinks(text)
	if len(colors) > 0 && labels.Paths != nil {
		index, shift := 0, 0
		for _, link := range links {
			for index < len(colors) && colors[index].at < link.OriginalEnd {
				colors[index].at += shift
				index++
			}
			shift = link.End - link.OriginalEnd
		}
		for ; index < len(colors); index++ {
			colors[index].at += shift
		}
	}
	// Reuse the action for every wrapped fragment of a link.
	actions := make([]*ui.Action, len(links))
	for i, l := range links {
		actions[i] = ui.LinkAction(l.Link)
	}
	source := &rendering.CopyText{Value: text}
	var rows []PaintLine
	// The whole copy source participates in bidi, including hidden gaps.
	// Share it instead of rebuilding all other lines for every RTL line.
	paragraph := proseBuilder{literal: true}
	base := 0
	for line := range strings.SplitSeq(text, "\n") {
		rtl := bidi.NeedsLayout(line)
		for _, wrapped := range rendering.WordWrapRanges(line, max(1, width)) {
			start, end := base+wrapped.Start, base+wrapped.End
			var spans []RowSpan
			for at := start; at < end; {
				next, span := end, RowSpan{Role: ui.ColorFg}
				for len(links) != 0 && links[0].End <= at {
					links, actions = links[1:], actions[1:]
				}
				if len(links) != 0 {
					l := links[0]
					if l.Start <= at {
						span.Role, span.Attr, span.Link, span.Action = ui.LinkRole, ui.LinkAttr, l.Link, actions[0]
						next = min(next, l.End)
					} else {
						next = min(next, l.Start)
					}
				}
				for len(colors) != 0 && colors[0].at < at {
					colors = colors[1:]
				}
				if len(colors) != 0 {
					if colors[0].at == at {
						span.Role = colors[0].role
						_, size := utf8.DecodeRuneInString(text[at:])
						next = min(next, at+size)
					} else {
						next = min(next, colors[0].at)
					}
				}
				span.Text, span.Copy = text[at:next], rendering.CopyRange{Text: source, Start: at, End: next}
				spans = append(spans, span)
				at = next
			}
			if len(spans) == 0 {
				spans = []RowSpan{{Text: "", Role: ui.ColorFg}}
			}
			row := PaintLine{Spans: slices.Clip(spans), SourceAware: true}
			if rtl {
				row.prose, _ = paragraph.build(row.Spans, nil)
				row.setBlockWidth(width)
			}
			rows = append(rows, row)
		}
		base += len(line) + 1
	}
	paragraph.finish()
	return rows
}

type textRowColor struct {
	at   int
	role ui.SemanticColor
}

// ReflowReaderRows retains semantic spans when the available reader width
// drops after rendering. Pictures keep their rows and use the cell preview
// when clipped. Rerendering a Markdown document at a new width is preferred
// when the caller owns the source and an asynchronous projector.
func ReflowReaderRows(rows []PaintLine, width int) []PaintLine {
	out, _ := ReflowReaderWindow(rows, width, 0, false)
	return out
}

// ReflowReaderWindow returns at most limit rows from the beginning or end
// of the reflow and whether any rows were omitted. Zero keeps all rows.
// Choose the visible range before allocating paint spans for a long line.
func ReflowReaderWindow(rows []PaintLine, width, limit int, tail bool) ([]PaintLine, bool) {
	type part struct {
		index  int
		ranges []rendering.WrapRange
		rtl    bool
	}
	parts := make([]part, 0, len(rows))
	total, cut := 0, false
	for i := range rows {
		if limit > 0 && total == limit {
			cut = true
			break
		}
		index := i
		if tail {
			index = len(rows) - 1 - i
		}
		row := rows[index]
		p := part{index: index}
		if !LayoutOnlyRow(row) && row.picture == nil {
			text := row.PlainText()
			ranges, omitted := rendering.WordWrapWindow(text, max(1, width), limit-total, tail)
			if omitted || len(ranges) > 1 || len(ranges) == 1 && ranges[0].End < len(text) {
				p.ranges, cut = ranges, omitted
				p.rtl = bidi.NeedsLayout(text)
			}
		}
		total += max(1, len(p.ranges))
		parts = append(parts, p)
	}
	if tail {
		slices.Reverse(parts)
	}
	paragraph := proseBuilder{literal: true}
	out := make([]PaintLine, 0, total)
	for _, p := range parts {
		row := rows[p.index]
		if p.ranges == nil {
			out = append(out, row)
			continue
		}
		// Prose geometry belongs to the old rows. Build layout for the new
		// spans while retaining the original copy ranges and link actions.
		row.prose = nil
		row.mappedMarkdown = false
		start := len(out)
		out = appendWrapped(out, row, p.ranges)
		if p.rtl {
			for i := start; i < len(out); i++ {
				out[i].prose, _ = paragraph.build(out[i].Spans, nil)
				out[i].setBlockWidth(width)
			}
		}
	}
	paragraph.finish()
	return out, cut
}
