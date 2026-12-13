package notebookview

import (
	"encoding/base64"
	"net/url"
	"path"
	"slices"
	"strings"

	"crude/text/nbformat"
	"crude/tui/chatprojection"
	"crude/tui/rendering"
	"crude/tui/ui"
)

// markdownRows renders Markdown for a reader width cells wide: its math
// as Unicode text (display formulas centered on rows of their own) and its
// pictures from pics, which may be nil.
func (s *Screen) markdownRows(src string, width int, pics chatprojection.PictureSource) []paintRow {
	var rows []paintRow
	for _, part := range convertMarkdownMath(src, width) {
		var lines []chatprojection.PaintLine
		if part.rows != nil {
			indent := strings.Repeat(" ", max(0, (width-widest(part.rows))/2))
			for _, row := range part.rows {
				lines = append(lines, textLine(indent+row, ui.ColorFg))
			}
		} else if strings.TrimSpace(part.markdown) != "" {
			lines = chatprojection.MarkdownRows(s.markdown(width), s.tokens, part.markdown, s.markdownLinks(), pics, width)
		}
		if len(lines) == 0 {
			continue
		}
		if len(rows) > 0 {
			rows = append(rows, paintRow{line: chatprojection.MarkdownBlockSeparator(width)})
		}
		for _, pl := range lines {
			rows = append(rows, paintRow{line: pl})
		}
	}
	return rows
}

// Image MIME types of a cell attachment, in the order the screen prefers
// them.
var attachmentImages = []string{mimePNG, mimeJPEG, mimeGIF, mimeSVG, "image/webp", "image/bmp", "image/tiff", "image/avif", "image/heic", "image/heif", "image/jxl", "image/jp2", "image/x-icon", "image/vnd.microsoft.icon", "image/qoi", "image/vnd.adobe.photoshop", "image/x-exr", "image/x-portable-pixmap", "image/x-portable-graymap", "image/x-portable-bitmap", "image/x-portable-anymap"}

// notebookPictures draws the images of a Markdown cell or output through
// the screen's picture workers: attachment:name images from the cell's
// attachments and data: images. Other images (files and web addresses)
// stay links; the screen never reads or fetches them.
type notebookPictures struct {
	s    *Screen
	cell *nbformat.Cell // nil for an output
	// pending reports an image that a worker still draws.
	pending bool
}

// Picture implements chatprojection.PictureSource.
func (p *notebookPictures) Picture(image rendering.MarkdownImage, maxCols int) (*ui.Picture, bool) {
	if p.s.pictures == nil || maxCols <= 0 {
		return nil, false
	}
	data, mime, ok := p.resolve(image.Destination)
	if !ok {
		return nil, false
	}
	st := p.s.pictureFor(data, mime, maxCols)
	if st.pending {
		p.pending = true
		return nil, true
	}
	return st.picture, false
}

// resolve returns the image data and MIME type that dest names. Data of a
// raster image is base64 text; SVG data is the document text.
func (p *notebookPictures) resolve(dest string) (data, mime string, ok bool) {
	if name, found := strings.CutPrefix(dest, "attachment:"); found {
		if p.cell == nil {
			return "", "", false
		}
		return attachmentImage(p.cell, name)
	}
	return dataImage(dest)
}

// attachmentImage returns the image of a cell attachment.
func attachmentImage(c *nbformat.Cell, name string) (data, mime string, ok bool) {
	var found *nbformat.Attachment
	for _, a := range c.Attachments {
		if a.Name == name {
			found = a
			break
		}
	}
	if found == nil {
		if unescaped, err := url.PathUnescape(name); err == nil && unescaped != name {
			for _, a := range c.Attachments {
				if a.Name == unescaped {
					found = a
					break
				}
			}
		}
	}
	if found == nil {
		return "", "", false
	}
	for _, m := range attachmentImages {
		if text, ok := found.Data.Text(m); ok && text != "" {
			return text, m, true
		}
	}
	return "", "", false
}

// dataImage reads a data: address of a supported image.
func dataImage(dest string) (data, mime string, ok bool) {
	if len(dest) < 5 || !strings.EqualFold(dest[:5], "data:") {
		return "", "", false
	}
	head, body, found := strings.Cut(dest[5:], ",")
	if !found {
		return "", "", false
	}
	params := strings.Split(head, ";")
	mime = strings.ToLower(strings.TrimSpace(params[0]))
	encoded := false
	for _, param := range params[1:] {
		if strings.EqualFold(strings.TrimSpace(param), "base64") {
			encoded = true
		}
	}
	switch {
	case mime != mimeSVG && slices.Contains(attachmentImages, mime):
		if !encoded {
			return "", "", false
		}
		return body, mime, true
	case mime == mimeSVG:
		if encoded {
			raw, err := decodeBase64(body)
			if err != nil {
				return "", "", false
			}
			return string(raw), mime, true
		}
		text, err := url.PathUnescape(body)
		if err != nil {
			return "", "", false
		}
		return text, mime, true
	}
	return "", "", false
}

// decodeBase64 decodes base64 text that may hold line breaks.
func decodeBase64(text string) ([]byte, error) {
	return base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
}

// markdownLinks resolves the relative file links of Markdown against the
// notebook's folder.
func (s *Screen) markdownLinks() rendering.MarkdownLinks {
	if s.path == "" {
		return rendering.MarkdownLinks{}
	}
	return rendering.MarkdownLinks{Base: path.Dir(strings.ReplaceAll(s.path, `\`, "/"))}
}

// linkAt returns what a click at column x of a cell row opens: a web
// address or a file. It is nil when no link is there.
func (s *Screen) linkAt(vc visibleCell, row, x int) *ui.Action {
	pr := vc.render.rows[row]
	col := x - s.contentX - pr.x
	if col < 0 || pr.scene != nil {
		return nil
	}
	pos := 0
	for _, span := range pr.line.Spans {
		w := rendering.VisibleWidth(span.Text)
		if col >= pos && col < pos+w {
			a := span.Action
			if a == nil || a.ID != ui.WebLinkActionID && a.ID != ui.FileLinkActionID {
				return nil
			}
			if target, ok := a.Payload.(string); ok && strings.HasPrefix(target, "attachment:") {
				return nil
			}
			return a
		}
		pos += w
	}
	return nil
}
