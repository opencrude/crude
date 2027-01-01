package ui

import (
	"strconv"

	"crude/tui/cell"
	"crude/tui/surface"
)

// PaintOutline draws a rounded one-cell border without changing its interior.
func PaintOutline(buf *surface.CellBuffer, panel Rect, tokens *TokenSet, borderFG, bg cell.Color) {
	if panel.W < 2 || panel.H < 2 {
		return
	}
	g := DefaultGlyphsFromTokens(tokens)
	set := func(px, py int, ch rune) {
		buf.Set(panel.X+px, panel.Y+py, cell.NewCell(ch, borderFG, bg, 0))
	}
	set(0, 0, FirstRune(g.CornerTL, '╭'))
	set(panel.W-1, 0, FirstRune(g.CornerTR, '╮'))
	set(0, panel.H-1, FirstRune(g.CornerBL, '╰'))
	set(panel.W-1, panel.H-1, FirstRune(g.CornerBR, '╯'))
	hBorder := FirstRune(g.BorderH, '─')
	vBorder := FirstRune(g.BorderV, '│')
	for col := 1; col < panel.W-1; col++ {
		set(col, 0, hBorder)
		set(col, panel.H-1, hBorder)
	}
	for row := 1; row < panel.H-1; row++ {
		set(0, row, vBorder)
		set(panel.W-1, row, vBorder)
	}
}

// The edge of a window: a line on the outer rim of its outer cells, so that the
// window ends where the line ends. The horizontal strokes are an eighth of a
// row, and a row is twice as high as a column is wide: a softer color gives all
// four sides one weight.
const (
	WindowEdgeTop = '▔'
	edgeBottom    = '▁'
	edgeLeft      = '▏'
	edgeRight     = '▕'
)

// EdgeColors are the colors of the upright and of the level lines of an edge.
func EdgeColors(line, fill cell.Color) (upright, level cell.Color) {
	return line, fill.Blend(line, .62)
}

// PaintEdge draws the rim of a window that has fill. A window with a title row
// starts with the fill of that row, and it needs no line above it.
func PaintEdge(buf *surface.CellBuffer, r Rect, line, fill cell.Color, titled bool) {
	if r.W < 2 || r.H < 2 {
		return
	}
	upright, level := EdgeColors(line, fill)
	right, bottom := r.X+r.W-1, r.Y+r.H-1
	for x := r.X + 1; x < right; x++ {
		if !titled {
			buf.Set(x, r.Y, cell.NewCell(WindowEdgeTop, level, buf.Get(x, r.Y).BG, 0))
		}
		buf.Set(x, bottom, cell.NewCell(edgeBottom, level, buf.Get(x, bottom).BG, 0))
	}
	paintEdgeSides(buf, r, upright)
}

func paintEdgeSides(buf *surface.CellBuffer, r Rect, line cell.Color) {
	right := r.X + r.W - 1
	for y := r.Y; y < r.Y+r.H; y++ {
		buf.Set(r.X, y, cell.NewCell(edgeLeft, line, buf.Get(r.X, y).BG, 0))
		buf.Set(right, y, cell.NewCell(edgeRight, line, buf.Get(right, y).BG, 0))
	}
}

// CornerSteps take a quarter off the corners of a box that PaintEdge drew: the
// top left, top right, bottom left and bottom right one. They stand in for the
// round corners where the terminal shows no pictures and the font has them.
var CornerSteps = [4]rune{'▟', '▙', '▜', '▛'}

// PaintCornerSteps takes the corners off the box r. page is the color around it.
func PaintCornerSteps(buf *surface.CellBuffer, r Rect, tokens *TokenSet, page cell.Color) {
	if r.W < 4 || r.H < 2 || tokens.Lines() || !tokens.NerdFont() {
		return
	}
	for i, step := range CornerSteps {
		x, y := r.X+i%2*(r.W-1), r.Y+i/2*(r.H-1)
		if c := buf.Get(x, y); IsWindowCorner(c) {
			buf.Set(x, y, cell.NewCell(step, c.BG, page, 0))
		}
	}
}

// RoundBoxer is a component that draws boxes with the edge of a window
// (PaintEdge) in its own page. The shell gives them the round corners of one.
type RoundBoxer interface {
	RoundBoxes() []Rect // in the component's own columns and rows
}

// RoundBox is one box of a mounted component, on the surface of its host.
type RoundBox struct {
	Rect
	ID    ComponentID
	Index int // among the boxes of the component
}

// Key names the box on its host.
func (b RoundBox) Key() string {
	if b.Index == 0 {
		return string(b.ID)
	}
	return string(b.ID) + "#" + strconv.Itoa(b.Index)
}

// RoundBoxes are the boxes of every mounted component that has some.
func (h *Host) RoundBoxes(boxes []RoundBox) []RoundBox {
	for id, component := range h.registry {
		boxer, ok := component.(RoundBoxer)
		if !ok {
			continue
		}
		at := h.screen[id]
		if at.Empty() {
			continue
		}
		for i, box := range boxer.RoundBoxes() {
			box.X, box.Y = box.X+at.X, box.Y+at.Y
			boxes = append(boxes, RoundBox{Rect: box, ID: id, Index: i})
		}
	}
	return boxes
}

// IsWindowCorner reports a corner cell that PaintEdge drew, which a picture of a
// round corner can replace.
func IsWindowCorner(c cell.Cell) bool { return c.Char == edgeLeft || c.Char == edgeRight }
