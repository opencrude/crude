package ui

import (
	"crude/tui/surface"
	"crude/tui/theme"
)

// The phone find bar. A phone has no room for the desktop's find window, so
// Find is a bar under the app bar, as in a phone browser: the query, the
// previous and next match and Close in one touch row, then the count beside
// the filters. A phone on its side is wide and short: all of it is one row.

// FRFindBox and FRReplaceBox are the rounded touch fields around the query
// and the replacement on a phone. A press anywhere in them edits the text.
const (
	FRFindBox    ComponentID = "find-replace/find-box"
	FRReplaceBox ComponentID = "find-replace/replace-box"
)

// phoneFindWide is the width from which the count and the filters stand in the
// query row, and phoneFindCountCols the width of the count there.
const (
	phoneFindWide      = 64
	phoneFindCountCols = 12
)

// phoneFindIconCols is the width of one bare icon of the find bar.
const phoneFindIconCols = 5

// phoneFindRects places the query field and its three icons, previous, next
// and Close, on the find bar's touch row in a bar of width columns, and the
// count with the filters: in the row below them, or before the icons.
func phoneFindRects(width, filters int) (field Rect, icons [3]Rect, count Rect) {
	at := max(0, width-len(icons)*phoneFindIconCols) // Close stands below the app bar's last icon
	count = Rect{X: PhoneMargin, Y: 1 + PhoneTargetRows, W: max(0, width-2*PhoneMargin), H: PhoneTargetRows}
	end := at
	if width >= phoneFindWide {
		cols := phoneFindCountCols + filters*phoneFindChipCols
		count = Rect{X: at - cols - 1, Y: 1, W: cols, H: PhoneTargetRows}
		end = count.X - PhoneMargin
	}
	field = Rect{X: PhoneMargin, Y: 1, W: max(0, end-PhoneMargin), H: PhoneTargetRows}
	for i := range icons {
		icons[i] = Rect{X: at + i*phoneFindIconCols, Y: 1, W: phoneFindIconCols, H: PhoneTargetRows}
	}
	return field, icons, count
}

// newFindIcons creates the previous, next and Close icons.
func newFindIcons(phone bool, surface SemanticColor, tokens *TokenSet) [3]*Button {
	icons := [3]*Button{
		NewButton(NewID(FRActions, "up"), "", "find.prev"),
		NewButton(NewID(FRActions, "down"), "", "find.next"),
		NewButton(NewID(FRActions, "close"), "", "find.close"),
	}
	glyphs := [3]ActionIcon{{Text: "↑", Nerd: "\uf077"}, {Text: "↓", Nerd: "\uf078"}, CloseIcon}
	if phone {
		glyphs[0].Nerd, glyphs[1].Nerd = "\U000f0143", "\U000f0140"
	}
	for i, icon := range icons {
		icon.SetTokens(tokens)
		icon.SetStripIcon(true)
		icon.SetLabel(glyphs[i].ForFont(tokens.NerdFont()))
		icon.SetSurfaceBackground(tokens.Color(surface))
	}
	return icons
}

// findFieldBox places a text field: a row of its window, or on a phone a
// rounded touch field in the search bar's shape (FilterField).
type findFieldBox struct {
	Base
	field  *TextField
	icon   string
	phone  bool
	tokens *TokenSet
}

// newFindFieldBox boxes field. A phone draws icon at the start of the box; an
// empty icon is the search icon.
func newFindFieldBox(id ComponentID, field *TextField, icon string, phone bool, tokens *TokenSet) *findFieldBox {
	if icon == "" {
		icon = SearchIcon(tokens)
	}
	if phone {
		field.SetPrompt("") // the box has the icon
		field.touchClear = true
		field.SetBackgroundColor(FilterSurface(tokens))
	} else {
		field.setFlat(ColorBg)
	}
	return &findFieldBox{Base: NewBase(id), field: field, icon: icon, phone: phone, tokens: tokens}
}

// AcceptsText makes a press beside the text a press in the field.
func (b *findFieldBox) AcceptsText() bool { return b.field.AcceptsText() }

func (b *findFieldBox) Children() []Component { return []Component{b.field} }

func (b *findFieldBox) Measure(_ LayoutContext, cs Constraints) Size {
	if b.phone {
		return cs.ClampSize(Size{W: cs.MaxW, H: PhoneTargetRows})
	}
	return cs.ClampSize(Size{W: cs.MaxW, H: 1})
}

func (b *findFieldBox) Layout(ctx LayoutContext, r Rect) {
	b.SetBounds(r)
	if b.phone {
		b.field.Layout(ctx, searchBarText(r))
		return
	}
	b.field.Layout(ctx, Rect{W: r.W, H: 1})
}

func (b *findFieldBox) Paint(buf *surface.CellBuffer, originX, originY int, _ PaintContext) {
	if b.phone {
		paintSearchBar(buf, originX, originY, b.Bounds(), b.icon, FilterSurface(b.tokens), b.tokens.Color(ColorPopupBg), b.tokens)
	}
}

func (b *findFieldBox) Handle(EventContext, Event) EventResult { return EventResult{} }

func (b *findFieldBox) Semantics() Semantics { return Semantics{Role: RoleGroup, Label: "text field"} }

// phoneFindChipCols is the width of one filter: its two-letter label with
// the pill's ends and a column between filters.
const phoneFindChipCols = 6

func (b *findBody) phoneRows(width int) int {
	_, _, count := phoneFindRects(width, len(b.toggles))
	if b.replace == nil {
		return count.Y + count.H
	}
	return count.Y + count.H + 2*PhoneTargetRows + 2 // a blank row above and below the buttons
}

// layoutPhone places the bar from the top: the query row, the count and
// filters, then Replace.
func (b *findBody) layoutPhone(ctx LayoutContext, r Rect) {
	ctx.Touch = true // only a finger gets this bar
	field, icons, count := phoneFindRects(r.W, len(b.toggles))
	b.find.Layout(ctx, field)
	for i, icon := range b.icons {
		icon.Layout(ctx, icons[i])
	}
	chips := count.X + count.W - len(b.toggles)*phoneFindChipCols
	for i, toggle := range b.toggles {
		toggle.Layout(ctx, Rect{X: chips + i*phoneFindChipCols, Y: count.Y, W: phoneFindChipCols, H: count.H})
	}
	b.status.Layout(ctx, Rect{X: count.X, Y: count.Y + count.H/2, W: max(0, chips-1-count.X), H: 1})
	if b.replace == nil {
		return
	}
	y := count.Y + count.H
	w := max(0, r.W-2*PhoneMargin)
	b.replace.Layout(ctx, Rect{X: PhoneMargin, Y: y, W: w, H: PhoneTargetRows})
	y += PhoneTargetRows + 1
	for i, at := range TouchButtonRects(w, []string{b.replaceOne.label, b.replaceAll.label}) {
		at.X += PhoneMargin
		at.Y += y
		[]*Button{b.replaceOne, b.replaceAll}[i].Layout(ctx, at)
	}
}

// newPhoneFindFrame wraps the phone find bar in a plain edge sheet.
func newPhoneFindFrame(th *theme.Theme, tokens *TokenSet, body *findBody, title string, width int) *ComponentWidget {
	frame := NewWindowFrame(NewID(RootID, FRFrameID), FrameSheet, tokens)
	frame.SetTitle(title)
	frame.SetContent(body)
	size := body.Measure(LayoutContext{Theme: th}, Loose(width, 1<<12))
	return NewComponentWidget(th, frame, width, size.H)
}
