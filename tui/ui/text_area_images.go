package ui

import (
	"image"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// TextImage is an image shown in a read-only text. It covers the first Cols
// cells of Rows lines from Line; the text keeps those cells blank, so copy
// and search see only the text around it. Pixels fill the cells exactly (see
// imagepreview.Inline). Resource, when the terminal draws images, shows the
// same pixels natively.
type TextImage struct {
	Line, Cols, Rows int
	Pixels           image.Image
	Resource         *tea.TerminalImage
}

// textAreaImages holds the images of a read-only text and the cell preview
// of each one, which depends only on the pixels and the background.
type textAreaImages struct {
	images                []TextImage
	protocol              tea.ImageProtocol
	cellWidth, cellHeight int
	preview               [][]cell.Color // per image: top and bottom colour of each cell
	previewBG             cell.Color
	placeholders          [][]string
}

// SetImages replaces the images of the text. Each image's lines must hold
// at least Cols blank cells and fit the text width on one row.
func (t *TextArea) SetImages(images []TextImage) {
	if !t.readOnly || len(images) == 0 {
		t.images = nil
		return
	}
	t.images = &textAreaImages{images: images, protocol: tea.ImageNone}
}

// Images returns the images of the text.
func (t *TextArea) Images() []TextImage {
	if t.images == nil {
		return nil
	}
	return t.images.images
}

// SetImageGraphics sets the terminal's image protocol and measured cell size.
// Without both, images use the cell preview.
func (t *TextArea) SetImageGraphics(protocol tea.ImageProtocol, cellWidth, cellHeight int) {
	if t.images != nil {
		t.images.protocol, t.images.cellWidth, t.images.cellHeight = protocol, max(0, cellWidth), max(0, cellHeight)
	}
}

// AppendImagePlacements describes the images that the terminal draws now: images
// with a resource for the protocol whose rows are all visible. Other images
// use the cell preview. The result depends only on the text, its scroll
// position and its bounds, so the frame that paints the placeholders
// publishes the same placements.
func (t *TextArea) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	for i := range t.Images() {
		if img := &t.images.images[i]; t.imageNative(img) {
			out = append(out, tea.ImagePlacement{Image: img.Resource, Columns: img.Cols, Rows: img.Rows,
				Protocol: t.images.protocol, CellWidth: t.images.cellWidth, CellHeight: t.images.cellHeight})
		}
	}
	return out
}

func (t *TextArea) imageNative(img *TextImage) bool {
	s := t.images
	if !img.Resource.Supports(s.protocol) || s.cellWidth <= 0 || s.cellHeight <= 0 || img.Cols > t.textWidth {
		return false
	}
	if s.protocol == tea.ImageSixel && !tea.SixelSizeSupported(img.Cols, img.Rows, s.cellWidth, s.cellHeight) {
		return false
	}
	first, last, ok := t.imageRows(img)
	return ok && first >= t.ScrollOffset() && last < t.ScrollOffset()+t.Bounds().H
}

// imageRows returns the first and last visual row of an image, which has one
// row per line.
func (t *TextArea) imageRows(img *TextImage) (int, int, bool) {
	w := t.edit.wrapped(max(t.textWidth, 1))
	if img.Rows <= 0 || img.Cols <= 0 || img.Line < 0 || img.Rows > len(w.lines)-img.Line {
		return 0, 0, false
	}
	return w.lines[img.Line].first, w.lines[img.Line+img.Rows-1].first, true
}

// paintImages paints each image over its blank cells: placeholders that the
// terminal replaces with the image, or the cell preview.
func (t *TextArea) paintImages(buf *surface.CellBuffer, textX, oy, height int, bg cell.Color) {
	if len(t.images.images) == 0 {
		return
	}
	first := t.ScrollOffset()
	w := t.edit.wrapped(max(t.textWidth, 1))
	for i := range t.images.images {
		img := &t.images.images[i]
		top, bottom, ok := t.imageRows(img)
		if !ok || bottom < first || top >= first+height {
			continue
		}
		native := t.imageNative(img)
		var preview []cell.Color
		var markers []string
		if native {
			markers = t.imageMarkers(i)
		} else {
			preview = t.imagePreview(i, bg)
		}
		cols := min(img.Cols, max(t.textWidth, 1))
		for row := range img.Rows {
			y := oy + w.lines[img.Line+row].first - first
			if y < oy || y >= oy+height {
				continue
			}
			for col := range cols {
				if native {
					buf.Set(textX+col, y, cell.NewClusterCell(markers[row*img.Cols+col], 1, rendering.ImagePlaceholderColor(img.Resource.ID()), bg, 0))
					continue
				}
				top, bottom := preview[(row*img.Cols+col)*2], preview[(row*img.Cols+col)*2+1]
				buf.Set(textX+col, y, cell.NewCell('▀', top, bottom, 0))
			}
		}
	}
}

func (t *TextArea) imageMarkers(i int) []string {
	s := t.images
	if s.placeholders == nil {
		s.placeholders = make([][]string, len(s.images))
	}
	if s.placeholders[i] == nil {
		img := s.images[i]
		out := make([]string, img.Cols*img.Rows)
		for i := range out {
			out[i] = rendering.ImagePlaceholder(img.Resource.ID(), i/img.Cols, i%img.Cols)
		}
		s.placeholders[i] = out
	}
	return s.placeholders[i]
}

// imagePreview returns the cell preview of one image: the average colour of
// each half cell, composited over the background. It is computed once per
// image and background.
func (t *TextArea) imagePreview(i int, bg cell.Color) []cell.Color {
	s := t.images
	if !s.previewBG.Equal(bg) || len(s.preview) != len(s.images) {
		s.preview, s.previewBG = make([][]cell.Color, len(s.images)), bg
	}
	if s.preview[i] != nil {
		return s.preview[i]
	}
	img := &s.images[i]
	out := make([]cell.Color, img.Cols*img.Rows*2)
	if img.Pixels == nil {
		for j := range out {
			out[j] = bg
		}
		s.preview[i] = out
		return out
	}
	b := img.Pixels.Bounds()
	for half := range img.Rows * 2 {
		y0, y1 := b.Min.Y+half*b.Dy()/(img.Rows*2), b.Min.Y+(half+1)*b.Dy()/(img.Rows*2)
		for col := range img.Cols {
			x0, x1 := b.Min.X+col*b.Dx()/img.Cols, b.Min.X+(col+1)*b.Dx()/img.Cols
			region := image.Rect(x0, y0, max(x1, x0+1), max(y1, y0+1))
			out[((half/2)*img.Cols+col)*2+half%2] = rendering.AverageImageCell(img.Pixels, region, bg)
		}
	}
	s.preview[i] = out
	return out
}
