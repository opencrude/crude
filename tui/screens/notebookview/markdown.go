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
	"crude/tui/screens/markdownlive"
	"crude/tui/ui"
)

// Markdown cells and outputs use the document layout directly. TeX is
// never escaped and parsed again as Markdown.
func (s *Screen) markdownRows(src string, width int, pics *cellMedia) []paintRow {
	reader := markdownlive.Reader{Labels: ui.FileLabels{Paths: s.projectPaths, Tokens: s.tokens},
		Pictures: s.markdown, Layout: pics.measurements(), Images: pics.image}
	rows, _, pending := reader.ReadRows(rendering.SanitizeForTerminal(src), width)
	pics.pending = pending
	return s.documentRows(rows, width)
}

func (s *Screen) documentRows(rows []markdownlive.ReadRow, width int) []paintRow {
	lines := chatprojection.DocumentRows(rows, width, s.markdownLinks())
	out := make([]paintRow, len(lines))
	for i := range lines {
		out[i].line = lines[i]
	}
	return out
}

// Image MIME types of a cell attachment, in the order the screen prefers
// them.
var attachmentImages = []string{mimePNG, mimeJPEG, mimeGIF, mimeSVG, "image/webp", "image/bmp", "image/tiff", "image/avif", "image/heic", "image/heif", "image/jxl", "image/jp2", "image/x-icon", "image/vnd.microsoft.icon", "image/qoi", "image/vnd.adobe.photoshop", "image/x-exr", "image/x-portable-pixmap", "image/x-portable-graymap", "image/x-portable-bitmap", "image/x-portable-anymap"}

// mediaProgress keeps every dependency of an unfinished output or Markdown
// source across reflows. Completed rows no longer need this working set.
type mediaProgress struct {
	refs   mediaEntries
	layout *markdownlive.ReadLayout
}

func (p *mediaProgress) measurements() *markdownlive.ReadLayout {
	if p.layout == nil {
		p.layout = &markdownlive.ReadLayout{}
	}
	return p.layout
}

// cellMedia resolves one source or output. Markdown images can only come
// from cell attachments and data: addresses, never files or the network.
type cellMedia struct {
	mediaProgress
	s        *Screen
	cell     *nbformat.Cell // nil for an output
	textOnly bool           // offscreen Find must not start picture workers
	// pending reports an image that a worker still draws.
	pending bool
}

func (p *cellMedia) image(destination string, maxCols int) (*ui.Picture, bool) {
	if p.s.pictures == nil || maxCols <= 0 {
		return nil, false
	}
	data, mime, ok := p.resolve(destination)
	if !ok {
		return nil, false
	}
	st := p.pictureFor(data, mime, maxCols)
	return st.picture, st.pending
}

// resolve returns the image data and MIME type that dest names. Data of a
// raster image is base64 text; SVG data is the document text.
func (p *cellMedia) resolve(dest string) (data, mime string, ok bool) {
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
	col = chatprojection.ArrangedLine(pr.line, s.contentW-pr.x).Logical(col)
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
