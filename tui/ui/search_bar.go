package ui

import (
	"crude/tui/cell"
	"crude/tui/surface"
	"slices"
)

// searchBar gives a single-line field the shape of a phone's search bar when
// its owner grants a touch target's height: a rounded field with the search
// icon at its start and the text on its middle row. FilterField and
// SearchField share it, so every search on a phone looks and presses alike.
type searchBar struct {
	on    bool
	inner Rect // the field, local to the bar
	// prompt is the owner's prompt. The bar draws a leading icon instead.
	prompt  string
	inset   int           // FilterField.SetInset
	surface SemanticColor // what it stands on
}

// The search bar's inner padding and the gap between its icon and text.
const (
	searchBarPad = 2
	searchBarGap = 2
)

// LayoutSearchRow places a search field in r with its buttons at the end of the
// row, one column apart; an icon has that space in itself. Every list that can
// be filtered has this row.
func LayoutSearchRow(ctx LayoutContext, r Rect, field Component, buttons ...*Button) {
	end := r.X + r.W
	for _, button := range slices.Backward(buttons) {
		w := min(button.Measure(ctx, Loose(r.W, r.H)).W, max(0, end-r.X))
		end -= w
		button.Layout(ctx, Rect{X: end, Y: r.Y, W: w, H: r.H})
		if !ctx.Touch || !button.iconOnly() {
			end--
		}
	}
	field.Layout(ctx, Rect{X: r.X, Y: r.Y, W: max(0, end-r.X), H: r.H})
}

// setSurface gives the field the fill of what it stands on: a search is a row
// of its panel or window, and the line or the space below it ends it. A fill of
// its own would touch that line. A phone's search bar keeps its own shape.
func (b *searchBar) setSurface(field *TextField, surface SemanticColor) {
	b.surface = surface
	b.paintOn(field)
}

func (b *searchBar) paintOn(field *TextField) {
	if field.tokens == nil {
		return
	}
	if !b.on {
		field.setFlat(b.surface)
		return
	}
	field.flat = false
	field.SetBackgroundColor(FilterSurface(field.tokens))
}

func (b *searchBar) setPrompt(field *TextField, prompt string) {
	b.prompt = prompt
	if !b.on {
		field.SetPrompt(prompt)
	}
}

func (b *searchBar) layout(ctx LayoutContext, field *TextField, r Rect) {
	on := ctx.Touch && r.H >= PhoneTargetRows && r.W >= 12
	if on != b.on {
		b.on, field.touchClear = on, on
		if on {
			field.SetPrompt("")
		} else {
			field.SetPrompt(b.prompt)
		}
		b.paintOn(field)
	}
	b.inner = Rect{W: r.W, H: r.H}
	if on {
		b.inner = searchBarText(r)
	} else if b.inset > 0 && r.W >= 6*b.inset {
		b.inner.X, b.inner.W = b.inset, r.W-2*b.inset+1 // the end icon has a column after it
	}
	field.Layout(ctx, b.inner)
}

func (b *searchBar) paint(buf *surface.CellBuffer, originX, originY int, r Rect, field *TextField) {
	tokens := field.tokens
	if tokens == nil || !b.on && b.inner.X == 0 {
		return
	}
	fill := FilterSurface(tokens)
	if field.bgSet {
		fill = field.bg
	}
	if !b.on {
		FillRect(buf, originX, originY, r, cell.BlankCell(fill))
		return
	}
	icon := SearchIcon(tokens)
	if !tokens.NerdFont() {
		icon = "/"
	}
	// The page or sheet around the bar is painted already and shows behind
	// the rounded corners.
	behind := buf.Get(originX+r.X, originY+r.Y).BG
	if behind.IsDefault() {
		behind = tokens.Color(ColorBg)
	}
	paintSearchBar(buf, originX, originY, r, icon, fill, behind, tokens)
}

// local maps a press anywhere in the bar to its text, and a press at its end
// to Clear.
func (b *searchBar) local(ctx EventContext, evt Event) EventContext {
	if (b.on || b.inner.X > 0) && evt.IsMouse() {
		ctx.LocalX = min(max(0, ctx.LocalX-b.inner.X), b.inner.W-1)
		ctx.LocalY = 0
	}
	return ctx
}

// searchBarText is the row of the text inside a search bar at r, local to
// the bar.
func searchBarText(r Rect) Rect {
	start := searchBarPad + LargeIconCols + searchBarGap
	return Rect{X: start, Y: (r.H - 1) / 2, W: max(1, r.W-start-searchBarPad), H: 1}
}

// paintSearchBar draws the shape of a search bar: a rounded fill with its
// icon at the start.
func paintSearchBar(buf *surface.CellBuffer, originX, originY int, r Rect, icon string, fill, behind cell.Color, tokens *TokenSet) {
	PaintRoundedRect(buf, originX, originY, r, fill, behind, tokens)
	PaintIcon(buf, originX+r.X+searchBarPad, originY+r.Y+searchBarText(r).Y, icon, tokens.Color(ColorMuted), fill, true, false)
}
