package ui

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/surface"
)

// The shape of a filled row says what it is (docs/reference/design-language.md).
// A place is where a person is or writes: a row of a list, a field. It has small
// soft corners. A drop is what a person presses: a button, a chip, a switch. Its
// ends are half circles. Both take the blank cells at the ends, so no text moves.
type shape int

const (
	shapePlace shape = iota
	shapeDrop
)

// The ends of a drop, from the icon font. Crude's own font draws the corners of a
// place; without it a place has plain ends.
const (
	dropLeft  = '\ue0b6'
	dropRight = '\ue0b4'
)

func (ts *TokenSet) roundDrops() bool { return ts.Curves() && ts.NerdFont() }

// paintEnd draws one end of a fill at x, y. top and bottom are the corners that a
// place rounds there.
func (s shape) paintEnd(buf *surface.CellBuffer, x, y int, right, top, bottom bool, fill, behind cell.Color, tokens *TokenSet) {
	c := cell.BlankCell(fill)
	switch {
	case !tokens.roundDrops():
		// The end is part of the fill. Do not lose its padding or icon support.
	case s == shapeDrop && right:
		c = cell.NewCell(dropRight, fill, behind, 0)
	case s == shapeDrop:
		c = cell.NewCell(dropLeft, fill, behind, 0)
	case tokens.CrudeFont() && (top || bottom):
		c = cell.NewCell(fileicons.RowCorner(right, top, bottom), behind, fill, 0)
	}
	buf.Set(x, y, c)
}

// paintEnds draws both ends of one filled row of w columns.
func (s shape) paintEnds(buf *surface.CellBuffer, x, y, w int, fill, behind cell.Color, tokens *TokenSet) {
	if w < 2 {
		return
	}
	s.paintEnd(buf, x, y, false, true, true, fill, behind, tokens)
	s.paintEnd(buf, x+w-1, y, true, true, true, fill, behind, tokens)
}

func (s shape) paint(buf *surface.CellBuffer, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	FillRect(buf, 0, 0, r, cell.BlankCell(fill))
	s.paintEnds(buf, r.X, r.Y, r.W, fill, behind, tokens)
}

// PaintPlace fills r, one row on buf, as a place. Its text keeps off the first and
// the last column.
func PaintPlace(buf *surface.CellBuffer, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	shapePlace.paint(buf, r, fill, behind, tokens)
}

// PaintDrop fills r, one row on buf, as a drop. Its text keeps off the first and
// the last column.
func PaintDrop(buf *surface.CellBuffer, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	shapeDrop.paint(buf, r, fill, behind, tokens)
}

// PaintCard fills r, several rows on buf, as one place with four corners.
func PaintCard(buf *surface.CellBuffer, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	FillRect(buf, 0, 0, r, cell.BlankCell(fill))
	if r.W < 2 {
		return
	}
	for y := range r.H {
		top, bottom := y == 0, y == r.H-1
		shapePlace.paintEnd(buf, r.X, r.Y+y, false, top, bottom, fill, behind, tokens)
		shapePlace.paintEnd(buf, r.X+r.W-1, r.Y+y, true, top, bottom, fill, behind, tokens)
	}
}
