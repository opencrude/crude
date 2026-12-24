package pdfview

import (
	"math"

	"crude/tui/pdfdoc"
)

// Zoom limits, in pixels per point. 1.0 is 72 dots per inch.
const (
	minScale = 0.1
	maxScale = 12
	// A page that fits the pane may be smaller than a person can zoom out: the
	// cell preview has one pixel for each column.
	minFitScale = 0.02
	// pointsPerInch over the 96 dots per inch that a zoom of 100% means.
	actualSize = 96.0 / 72.0
)

// fitMode keeps the zoom tied to the pane's size.
type fitMode uint8

const (
	fitWidth fitMode = iota
	fitPage
	fitNone
)

// docLayout places the pages of a document at one scale in pixels. Pages
// stack from top to bottom with a gap, each centred across the document's
// width, which is at least the view's width.
type docLayout struct {
	scale  float64
	cellW  int // pixel size of a cell
	cellH  int
	gap    int // pixels above the first page, between pages and below the last
	width  int // document width in pixels
	height int // document height in pixels
	pages  []pageBox
	viewW  int // view size in pixels
	viewH  int
}

// pageBox is a page's place in document pixels.
type pageBox struct{ x, y, w, h int }

// newLayout places pages at scale for a view of viewW × viewH pixels.
func newLayout(pages []pdfdoc.Page, scale float64, cellW, cellH, viewW, viewH int) docLayout {
	l := docLayout{scale: scale, cellW: cellW, cellH: cellH, viewW: viewW, viewH: viewH}
	l.gap = max(cellH/2, 4)
	widest := 0
	l.pages = make([]pageBox, len(pages))
	y := l.gap
	for i, p := range pages {
		if p.W == 0 {
			p = pages[0]
		}
		w := max(1, int(math.Round(p.W*scale)))
		h := max(1, int(math.Round(p.H*scale)))
		l.pages[i] = pageBox{w: w, h: h, y: y}
		y += h + l.gap
		widest = max(widest, w)
	}
	l.height = y
	l.width = max(viewW, widest+2*max(cellW, l.gap))
	for i := range l.pages {
		l.pages[i].x = (l.width - l.pages[i].w) / 2
	}
	return l
}

// fitScale returns the scale that fits the widest page, or the tallest
// page too for fitPage, into the view.
func fitScale(pages []pdfdoc.Page, mode fitMode, cellW, cellH, viewW, viewH int) float64 {
	wide, tall := 1.0, 1.0
	for _, p := range pages {
		wide, tall = math.Max(wide, p.W), math.Max(tall, p.H)
	}
	margin := 2 * max(cellW, max(cellH/2, 4))
	s := float64(max(1, viewW-margin)) / wide
	if mode == fitPage {
		s = math.Min(s, float64(max(1, viewH-2*max(cellH/2, 4)))/tall)
	}
	return math.Max(minFitScale, math.Min(s, maxScale))
}

func clampScale(s float64) float64 {
	if math.IsNaN(s) || s < minScale {
		return minScale
	}
	return math.Min(s, maxScale)
}

// maxScroll returns the largest scroll offsets.
func (l docLayout) maxScroll() (x, y float64) {
	return float64(max(0, l.width-l.viewW)), float64(max(0, l.height-l.viewH))
}

// pageAt returns the page that holds document height y, or the nearest
// page above it.
func (l docLayout) pageAt(y float64) int {
	lo, hi := 0, len(l.pages)-1
	if hi < 0 {
		return 0
	}
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if float64(l.pages[mid].y) <= y {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// visiblePages returns the range of pages that meet the rows y0..y1.
func (l docLayout) visiblePages(y0, y1 float64) (first, last int) {
	first = l.pageAt(y0)
	if first < len(l.pages) && float64(l.pages[first].y+l.pages[first].h) <= y0 && first+1 < len(l.pages) {
		first++
	}
	last = l.pageAt(y1)
	return first, last
}

// currentPage is the page the reader is on: the one under the upper third
// of the view.
func (l docLayout) currentPage(scrollY float64) int {
	if len(l.pages) == 0 {
		return 0
	}
	return l.pageAt(scrollY + float64(l.viewH)/3)
}

// toDoc maps a point on page in points to document pixels.
func (l docLayout) toDoc(page int, x, y float64) (float64, float64) {
	p := l.pages[page]
	return float64(p.x) + x*l.scale, float64(p.y) + y*l.scale
}

// toPage maps document pixels to a page and a point on it in points. ok is
// false outside every page.
func (l docLayout) toPage(x, y float64) (page int, px, py float64, ok bool) {
	if len(l.pages) == 0 {
		return 0, 0, 0, false
	}
	page = l.pageAt(y)
	p := l.pages[page]
	px, py = (x-float64(p.x))/l.scale, (y-float64(p.y))/l.scale
	inside := x >= float64(p.x) && x < float64(p.x+p.w) && y >= float64(p.y) && y < float64(p.y+p.h)
	return page, px, py, inside
}

// Tiles cut the document into a grid so the terminal keeps each picture
// once and only moves it while the view scrolls. Each tile's picture also
// covers one cell past its right and bottom edges, so every cell of the
// view falls inside a single tile at any pixel offset.
type tileGrid struct {
	w, h int // tile size without the extra cell
	cols int
	rows int
}

// maxTileCells keeps a tile within the cell grid a placeholder can address.
const maxTileCells = 240

func (l docLayout) grid() tileGrid {
	cw, ch := max(1, l.cellW), max(1, l.cellH)
	// Divide a viewport evenly. An almost empty last tile must not
	// force a decode of another half page on open.
	rows := min(16, max(4, 512/ch))
	height := max(1, l.viewH/ch)
	count := (height + rows - 1) / rows
	rows = max(4, (height+count-1)/count)
	cols := min(maxTileCells-1, max(8, min(l.viewW/cw, 1536/cw)))
	// On a wide page, a photograph in one column must not delay the
	// text in the other. Keep both halves on whole cell boundaries.
	if cols*cw >= 800 {
		cols = (cols + 1) / 2
	}
	g := tileGrid{w: cols * cw, h: rows * ch}
	g.cols = max(1, (l.width+g.w-1)/g.w)
	g.rows = max(1, (l.height+g.h-1)/g.h)
	return g
}

// tileRect is the picture of tile (row, col) in document pixels, including
// the extra cell.
func (l docLayout) tileRect(g tileGrid, row, col int) (x, y, w, h int) {
	return col * g.w, row * g.h, g.w + l.cellW, g.h + l.cellH
}

// span is a run of view cells that show one tile, with the pixel offset of
// its first cell inside the tile.
type span struct {
	tile   int // index of the tile row or column
	first  int // first view cell
	count  int
	offset int // pixel offset in the tile of the first cell
}

// spans splits n cells of size cell, starting at document pixel at, into
// runs that each fall in one tile of size tile. Cells past limit are left
// out.
func spans(out []span, at, cell, n, tile, limit int) []span {
	out = out[:0]
	for i := range n {
		px := at + i*cell
		if px >= limit {
			break
		}
		t := px / tile
		if len(out) > 0 && out[len(out)-1].tile == t {
			out[len(out)-1].count++
			continue
		}
		out = append(out, span{tile: t, first: i, count: 1, offset: px - t*tile})
	}
	return out
}
