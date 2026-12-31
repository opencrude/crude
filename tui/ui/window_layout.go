package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
)

// Windows that search, choose or list something share one layout. The window
// is one surface: a field has no fill of its own, and hairlines from edge to
// edge separate the fields from the rows below them. All text starts on the
// column of the window's title, and a selected row fills the whole width.

// WindowInset is the columns between a window's border and its text. A control
// with a blank column of its own, such as a filter or an icon, ends one column
// closer to the border, so that its ink ends with the text.
const WindowInset = 2

// WindowNoter is window content with a short quiet text for the title row,
// such as the count of the matches.
type WindowNoter interface {
	WindowNote() (text string, role SemanticColor)
}

// WindowRuler is window content that draws hairlines from edge to edge. The
// frame gives it the whole width inside the border and joins the listed rows of
// the content to that border. The content keeps WindowInset beside its text.
type WindowRuler interface{ WindowRules() []int }

// PaintWindowRule draws a hairline over r, one row high.
func PaintWindowRule(buf *surface.CellBuffer, originX, originY int, r Rect, tokens *TokenSet) {
	if r.Empty() || tokens == nil {
		return
	}
	line := cell.NewCell(FirstRune(tokens.Glyphs().BorderH, '─'), tokens.Color(ColorPopupDivider), tokens.Color(ColorPopupBg), 0)
	for x := range r.W {
		buf.Set(originX+r.X+x, originY+r.Y, line)
	}
}

// PaintPageRule draws a hairline over r, one row high, on a page of a panel.
func PaintPageRule(buf *surface.CellBuffer, originX, originY int, r Rect, tokens *TokenSet) {
	if r.Empty() || tokens == nil {
		return
	}
	line := cell.NewCell(FirstRune(tokens.Glyphs().BorderH, '─'), tokens.Color(ColorBorder), tokens.Color(ColorBg), 0)
	for x := range r.W {
		buf.Set(originX+r.X+x, originY+r.Y, line)
	}
}

// paintJoints joins the content's hairlines to a border of lines.
func (f *WindowFrame) paintJoints(buf *surface.CellBuffer, ox, oy int, fg, bg cell.Color, lines bool) {
	ruler, ok := f.content.(WindowRuler)
	if !ok || f.padX() > 0 || FirstRune(DefaultGlyphsFromTokens(f.tokens).BorderV, '│') != '│' {
		return
	}
	if !lines {
		return // the line ends at the rim
	}
	left, right := '├', '┤'
	for _, row := range ruler.WindowRules() {
		if y := f.contentR.Y + row; row >= 0 && row < f.content.Bounds().H {
			buf.Set(ox, oy+y, cell.NewCell(left, fg, bg, 0))
			buf.Set(ox+f.Bounds().W-1, oy+y, cell.NewCell(right, fg, bg, 0))
		}
	}
}

// queryList is a query above its rows, the content of a window that chooses.
type queryList struct {
	Base
	query  Component
	list   *List
	tokens *TokenSet
}

func newQueryList(id ComponentID, query Component, list *List, tokens *TokenSet) *queryList {
	list.SetInset(WindowInset)
	list.leads = true
	return &queryList{Base: NewBase(id), query: query, list: list, tokens: tokens}
}

func (q *queryList) Children() []Component { return []Component{q.query, q.list} }

func (q *queryList) Measure(_ LayoutContext, cs Constraints) Size {
	return cs.ClampSize(Size{W: cs.MaxW, H: cs.MaxH})
}

func (q *queryList) Layout(ctx LayoutContext, r Rect) {
	q.SetBounds(r)
	q.query.Layout(ctx, WindowFieldRect(r.W, 0))
	q.list.Layout(ctx, Rect{Y: 2, W: r.W, H: max(0, r.H-2)})
}

func (q *queryList) Paint(buf *surface.CellBuffer, ox, oy int, _ PaintContext) {
	r := q.Bounds()
	PaintWindowRule(buf, ox+r.X, oy+r.Y, Rect{Y: 1, W: r.W, H: min(1, max(0, r.H-1))}, q.tokens)
}

// WindowRules implements WindowRuler.
func (q *queryList) WindowRules() []int {
	rows := []int{1}
	for _, row := range q.list.separatorRows() {
		rows = append(rows, q.list.Bounds().Y+row)
	}
	return rows
}

func (q *queryList) Handle(EventContext, Event) EventResult { return EventResult{} }

func (q *queryList) Semantics() Semantics { return Semantics{Role: RoleGroup} }

// setFlat makes a field a row of the surface that it stands on, with the fill
// of that surface.
func (t *TextField) setFlat(surface SemanticColor) {
	t.flat, t.surface = true, surface
	t.SetBackgroundColor(t.tokens.Color(surface))
}

// WindowFieldRect is the place of a query that has row y of a window with width
// columns to itself. Its end icon has a blank column of its own.
func WindowFieldRect(width, y int) Rect {
	return Rect{X: WindowInset, Y: y, W: max(0, width-2*WindowInset+1), H: 1}
}

// roundRows gives the filled rows of a window's list round ends: half circles
// in the blank cells of the inset, so no text moves. Rows of one fill below
// each other are one block and keep their corners. A scrollbar stands in the
// last column of the inset, so a list that scrolls ends one column earlier.
func roundRows(buf *surface.CellBuffer, r Rect, scroll *ScrollModel, behind cell.Color, tokens *TokenSet) {
	scrolls := scroll != nil && scroll.MaxOffset() > 0
	if scrolls {
		r.W--
	}
	if tokens == nil || !tokens.NerdFont() || r.W < 2*WindowInset {
		return
	}
	left, right := r.X, r.X+r.W-1
	fill := func(y int) cell.Color {
		if y < r.Y || y >= r.Y+r.H {
			return behind
		}
		a, b := buf.Get(left, y), buf.Get(right, y)
		if !a.BG.Equal(b.BG) {
			return behind
		}
		return a.BG
	}
	blank := func(y int) bool { return buf.Get(left, y).Char == ' ' && buf.Get(right, y).Char == ' ' }
	above := behind
	for y := r.Y; y < r.Y+r.H; y++ {
		bg := fill(y)
		if !bg.Equal(behind) && !bg.Equal(above) && !bg.Equal(fill(y+1)) && blank(y) {
			buf.Set(left, y, cell.NewCell(roundLeft, bg, behind, 0))
			buf.Set(right, y, cell.NewCell(roundRight, bg, behind, 0))
			if scrolls {
				buf.Set(right+1, y, cell.BlankCell(behind))
			}
		}
		above = bg
	}
}

// RoundRows gives the filled rows in r round ends, for a list that a screen
// lays out itself. Its rows keep their first and last column blank.
func RoundRows(buf *surface.CellBuffer, r Rect, behind cell.Color, tokens *TokenSet) {
	roundRows(buf, r, nil, behind, tokens)
}

// The round ends of a chip or a row, from the icon font.
const (
	roundLeft  = '\ue0b6'
	roundRight = '\ue0b4'
)

// PaintChipFill fills r, one row on buf, as a chip with round ends. The text of
// the chip keeps off its first and last column.
func PaintChipFill(buf *surface.CellBuffer, r Rect, fill, behind cell.Color) {
	FillRect(buf, 0, 0, r, cell.BlankCell(fill))
	if r.W >= 2 {
		buf.Set(r.X, r.Y, cell.NewCell(roundLeft, fill, behind, 0))
		buf.Set(r.X+r.W-1, r.Y, cell.NewCell(roundRight, fill, behind, 0))
	}
}
