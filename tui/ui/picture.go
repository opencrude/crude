package ui

import (
	"image"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// Picture is an image that text shows in a grid of Cols × Rows cells. Pixels
// fill exactly that grid at the terminal's cell size (imagepreview.Fit
// prepares them); Resource, when the terminal draws images, shows the same
// pixels natively. A picture is immutable once shown. Its cell preview and
// placeholders are derived on the UI goroutine, once per background.
type Picture struct {
	Cols, Rows int
	Pixels     image.Image
	Resource   *tea.TerminalImage
	visible    func() *Picture

	preview   []cell.Color // top and bottom colour of each cell
	previewBG cell.Color
	markers   rendering.ImagePlaceholders
}

// DocumentPictureBudget bounds reusable drawings per document cache. Visible
// placements and a single new drawing can outlive their cache entries.
const DocumentPictureBudget = 32 << 20

// RasterBytes estimates the cost of the pixels and their terminal encoding.
// A measured row has no resident pixels of its own.
func (p *Picture) RasterBytes() int64 {
	if p == nil || p.Pixels == nil {
		return 0
	}
	b := p.Pixels.Bounds()
	return int64(b.Dx()) * int64(b.Dy()) * 8
}

// NewPicture returns a picture of pixels for a cols × rows grid.
func NewPicture(cols, rows int, pixels image.Image, resource *tea.TerminalImage) *Picture {
	return &Picture{Cols: max(0, cols), Rows: max(0, rows), Pixels: pixels, Resource: resource}
}

// MeasuredPicture keeps layout independent of raster residency. Only the
// visible rows ask for pixels, not copy, search or off-screen reflow.
func MeasuredPicture(cols, rows int, visible func() *Picture) *Picture {
	return &Picture{Cols: cols, Rows: rows, visible: visible}
}

// Visible returns the drawing for a visible row, or nil while it reloads.
func (p *Picture) Visible() *Picture {
	if p != nil && p.visible != nil {
		return p.visible()
	}
	return p
}

// ImageGraphics is how the terminal draws images: its confirmed protocol and
// its measured cell size. The zero value draws cell previews only.
type ImageGraphics struct {
	Protocol              tea.ImageProtocol
	CellWidth, CellHeight int
}

// CurveCellSize bounds the raster used for a single antialiased edge.
func (g ImageGraphics) CurveCellSize() bool {
	return g.CellWidth > 0 && g.CellHeight >= 2 && g.CellWidth <= 128 && g.CellHeight <= 256
}

// CanDrawCurves reports whether this output can place a one-cell curve.
func (g ImageGraphics) CanDrawCurves() bool {
	return g.CurveCellSize() && (g.Protocol == tea.ImageKitty || g.Protocol == tea.ImageSixel && tea.SixelSizeSupported(1, 1, g.CellWidth, g.CellHeight))
}

// Native reports whether the terminal draws p itself. Paint visible cells
// with their original coordinates; the writer clips the full placement.
func (g ImageGraphics) Native(p *Picture) bool {
	if p == nil || !p.Resource.Supports(g.Protocol) || g.CellWidth <= 0 || g.CellHeight <= 0 || p.Cols <= 0 || p.Rows <= 0 {
		return false
	}
	return g.Protocol != tea.ImageSixel || tea.SixelSizeSupported(p.Cols, p.Rows, g.CellWidth, g.CellHeight)
}

// Placement describes p for the terminal writer.
func (g ImageGraphics) Placement(p *Picture) tea.ImagePlacement {
	return tea.ImagePlacement{Image: p.Resource, Columns: p.Cols, Rows: p.Rows,
		Protocol: g.Protocol, CellWidth: g.CellWidth, CellHeight: g.CellHeight}
}

// PaintRow paints row of p at (x, y), at most cols cells wide. A native
// picture paints the placeholders that the terminal replaces with it;
// otherwise each cell shows the average colour of its two halves over bg.
func (p *Picture) PaintRow(buf *surface.CellBuffer, x, y, row, cols int, native bool, bg cell.Color) {
	if p == nil || buf == nil || row < 0 || row >= p.Rows {
		return
	}
	cols = min(cols, p.Cols)
	if native {
		fg := rendering.ImagePlaceholderColor(p.Resource.ID())
		markers := p.placeholders()
		for col := range cols {
			buf.Set(x+col, y, cell.NewClusterCell(markers.At(row, col), 1, fg, bg, 0))
		}
		return
	}
	preview := p.cellPreview(bg)
	for col := range cols {
		at := (row*p.Cols + col) * 2
		buf.Set(x+col, y, cell.NewCell('▀', preview[at], preview[at+1], 0))
	}
}

// PaintCell overlays one native picture cell without replacing its link or
// selection background. The original image coordinates survive clipping.
func (p *Picture) PaintCell(buf *surface.CellBuffer, x, y, col, row int, bg cell.Color, link *cell.Link) {
	if col < 0 || row < 0 || col >= p.Cols || row >= p.Rows {
		return
	}
	g := cell.NewClusterCell(p.placeholders().At(row, col), 1, rendering.ImagePlaceholderColor(p.Resource.ID()), bg, 0)
	g.Link = link
	buf.Set(x, y, g)
}

func (p *Picture) placeholders() rendering.ImagePlaceholders {
	if p.markers.Empty() {
		p.markers = rendering.NewImagePlaceholders(p.Resource.ID(), p.Cols, p.Rows)
	}
	return p.markers
}

// cellPreview returns the average colour of each half cell, composited over
// bg. It is computed once per picture and background.
func (p *Picture) cellPreview(bg cell.Color) []cell.Color {
	if p.preview != nil && p.previewBG.Equal(bg) {
		return p.preview
	}
	out := make([]cell.Color, p.Cols*p.Rows*2)
	p.preview, p.previewBG = out, bg
	if p.Pixels == nil || p.Pixels.Bounds().Empty() {
		for i := range out {
			out[i] = bg
		}
		return out
	}
	b := p.Pixels.Bounds()
	for half := range p.Rows * 2 {
		y0, y1 := b.Min.Y+half*b.Dy()/(p.Rows*2), b.Min.Y+(half+1)*b.Dy()/(p.Rows*2)
		for col := range p.Cols {
			x0, x1 := b.Min.X+col*b.Dx()/p.Cols, b.Min.X+(col+1)*b.Dx()/p.Cols
			region := image.Rect(x0, y0, max(x1, x0+1), max(y1, y0+1))
			out[((half/2)*p.Cols+col)*2+half%2] = rendering.AverageImageCell(p.Pixels, region, bg)
		}
	}
	return out
}

// ImagePlacer is a component that shows pictures the terminal draws itself.
type ImagePlacer interface {
	// AppendImagePlacements appends the placements of the pictures that the
	// component paints as placeholders now. The result depends only on its
	// content, scroll position and bounds, so the frame that paints the
	// placeholders publishes the same placements.
	AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement
}

// AppendImagePlacements collects the pictures published by the mounted layout.
// Do not walk Children again: some controls build their child list on demand.
func (h *Host) AppendImagePlacements(out []tea.ImagePlacement) []tea.ImagePlacement {
	if h == nil {
		return out
	}
	for _, placer := range h.imagePlacers {
		out = placer.AppendImagePlacements(out)
	}
	return out
}
