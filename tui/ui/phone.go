package ui

import (
	"unicode/utf8"

	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/rendering"
	"crude/tui/surface"
)

// The phone grid. Every phone surface (the app bar, lists, forms, sheets
// and the dock) places its content on these columns and rows, so screens
// line up with one another the way the screens of a native app do: one
// side margin, one icon column, one label column and one target height.
const (
	// PhoneMargin is the side margin, in columns, between the screen edge
	// and content. Text, icons and controls never start closer to an edge.
	PhoneMargin = 2
	// PhoneLabelCol is the column of a label after a leading large icon
	// at PhoneMargin: the icon's two cells, then two cells of space. A row
	// without an icon starts its label at PhoneMargin.
	PhoneLabelCol = PhoneMargin + LargeIconCols + 2
	// PhoneTargetRows is the height of one touch target: about 46 CSS
	// pixels at the default phone text size, the size of a native control.
	PhoneTargetRows = 3
	// PhoneNotedRows is the height of a row with a title and one note. A
	// button in it takes the whole height, so both icons are in one line.
	PhoneNotedRows = PhoneTargetRows + 1
	// PhoneGroupGap is the blank rows between two groups of a page: the search
	// bar and its results, or one section and the next. A heading has one blank
	// row below it, so the eye takes it with its own rows and not with what is
	// above it.
	PhoneGroupGap = 2
	// PhoneButtonPad is the space on each side of a touch button's label.
	PhoneButtonPad = 3
)

// phoneSideRows is the most rows of a phone on its side. A tablet has more.
const phoneSideRows = 28

// PhoneScreen tells a phone on its side from a tablet or a desktop window: it
// is wide but short. The on-screen keyboard also makes a screen short, so the
// keyboard never changes the answer at one width. The program's owner asks it
// only for a finger.
type PhoneScreen struct{ width, rows int }

// Resize records the screen's grid. keyboard reports that the on-screen
// keyboard covers part of the screen.
func (s *PhoneScreen) Resize(width, rows int, keyboard bool) {
	if keyboard && width == s.width {
		rows = max(rows, s.rows)
	}
	s.width, s.rows = width, rows
}

// Sideways reports a phone on its side.
func (s PhoneScreen) Sideways() bool {
	return s.width > compactWidthLimit && s.rows > 0 && s.rows <= phoneSideRows
}

// Shape pieces that the browser terminal draws as exact shapes
// (third_party/ghostty-web, drawShape). The foreground is the shape's color
// and the background is the surface behind it. Touch layouts use them; a
// touch viewer is always that browser terminal.
const (
	RoundTopLeft     = "\U0010F000"
	RoundTopRight    = "\U0010F001"
	RoundBottomLeft  = "\U0010F002"
	RoundBottomRight = "\U0010F003"
	// ruleTop is a hairline on the top edge of its cell: between two groups of
	// touch rows, with the same space above it and below it.
	ruleTop = "\U0010F006"
	// PillLeft and PillRight are half circles that end a one-row pill.
	PillLeft  = "◖"
	PillRight = "◗"
	// LargeIconMark after a glyph asks the browser page to draw that glyph
	// large, centred on the glyph's cell and the mark's (crude.js paintIcon).
	// Every icon has the same scale: a picture is up to 1.4 rows tall and a
	// cross or an arrowhead stays small beside it. LargeIconPillMark also puts a
	// pill of the glyph cell's background behind it. The terminal draws
	// neither cell itself.
	LargeIconMark     = "\U0010F010"
	LargeIconPillMark = "\U0010F011"
	// LargeIconLowMark centres the large glyph half a row lower, between
	// its row and the next: the icon of a two-line row.
	LargeIconLowMark = "\U0010F012"
	// LargeIconStartMark and LargeIconEndMark put the ink of the glyph on the
	// first or the last edge of its two cells: the outer icons of a bar, whose
	// ink the person sees in line with the fields and the text below.
	LargeIconStartMark = "\U0010F015"
	LargeIconEndMark   = "\U0010F016"
	// endLowIconMark is LargeIconEndMark centred half a row lower.
	endLowIconMark = "\U0010F01C"
	// barIconMark is a destination of the tab bar, as large as the active one
	// in its pill.
	barIconMark = "\U0010F017"
	// A switch is one drawing of the page over its PhoneSwitchCols columns, as
	// tall as a native one: a mark in the color of its track, then switchKnob in
	// the color of its knob.
	switchOff  = "\U0010F018"
	switchOn   = "\U0010F019"
	switchBusy = "\U0010F01A"
	switchKnob = "\U0010F01B"
)

// largeGlyphs are the drawings of small icons at the large size. A desktop
// row draws an icon as small as a letter, in thin lines; large, those lines
// look weak beside the filled ones. So every large icon comes from one family
// (Material Design), as every icon of a native app does.
var largeGlyphs = map[rune]string{
	'\uf0c9': "\U000f035c", // menu
	'\uf142': "\U000f01d9", // more, upright
	'\ueb10': "\U000f01d9",
	'\uf141': "\U000f01d8", // more, flat
	'\uf067': "\U000f0415", // plus
	'\uf002': "\U000f0349", // search
	'\uea6d': "\U000f0349",
	'\ueab2': "\U000f012c", // check
	'\uf00c': "\U000f012c",
	'\uea76': "\U000f0156", // close
	'\uf00d': "\U000f0156",
	'\uea6c': "\U000f002a", // warning
	'\uf071': "\U000f0026",
	'\uf04c': "\U000f03e4", // pause
	'\uf0b0': "\U000f0236", // filter: three lines, lighter than a funnel
	'\uf0c7': "\U000f0193", // save
	'\uf07b': "\U000f024b", // folder
	'\uf07c': "\U000f0770",
	'\ueaf7': "\U000f0770",
	'\ueec7': "\U000f0257",
	'\uf120': "\U000f018d", // terminal
	'\uea85': "\U000f018d",
	'\uebca': "\U000f018d",
	'\uf126': "\U000f062c",
	'\uf418': "\U000f062c", // branch
	'\ueaf5': "\U000f084c", // fold and unfold
	'\ueb73': "\U000f084e",
	'\ueb08': "\U000f06a9", // agent
	'\ueb09': "\U000f0687", // inbox
	'\uea6b': "\U000f017a", // comment
	'\uea73': "\U000f03eb", // edit
	'\uea82': "\U000f02da", // history
	'\uf040': "\U000f03eb", // pencil
	'\uf075': "\U000f017a", // comment
	'\uf021': "\U000f0450", // refresh
	'\uf0e2': "\U000f054c", // undo
	'\uf01e': "\U000f044e", // redo
	'\uf06e': "\U000f0208", // eye
	'\uf15b': "\U000f0214", // file
	'\uf007': "\U000f0004", // person
	'\uf0ac': "\U000f059f", // web
	'\uf188': "\U000f00e4", // bug
	'\uf093': "\U000f0552", // upload
	'\uf019': "\U000f01da", // download
	'\uf0ed': "\U000f0162", // fetch
	'\uf187': "\U000f003c", // archive
	'\uf01c': "\U000f0687", // inbox
	'\uf1da': "\U000f02da",
	'\ueaa2': "\U000f009a", // bell
	'\uf0f3': "\U000f009a",
	'\uf1f8': "\U000f01b4", // bin
	'\uf014': "\U000f01b4",
	'\uf061': "\U000f0054", // arrows
	'\uf062': "\U000f005d",
	'\uf063': "\U000f0045",
	'\uf013': "\U000f0493", // gear
	'\ueaf8': "\U000f0493",
}

// LargeIcon is icon as the page draws it large, with mark after it. Text and
// icons without a large form stay as they are.
func LargeIcon(icon, mark string) string {
	if !IsLargeIcon(icon) {
		return icon
	}
	icon = singleGlyph(icon)
	r, _ := utf8.DecodeRuneInString(icon)
	if glyph, ok := largeGlyphs[r]; ok {
		icon = glyph
	}
	return icon + mark
}

// singleGlyph is the form of an icon that the page can draw at any size. The
// stack of the chats has two cells in Crude's own font, as the logos beside it
// have, and only a single glyph can grow.
func singleGlyph(icon string) string {
	if icon != "" && icon == fileicons.AgentLogo("chat") {
		return chatStackGlyph
	}
	return icon
}

// CloseIcon is the cross that closes a sheet, a bar or an open item. Every
// phone screen draws it as a large icon (PaintIcon), so it has one size.
var CloseIcon = ActionIcon{Text: "×", Nerd: "\U000f0156"}

// LargeIconCols is the width of a large icon: its glyph cell and its mark.
const LargeIconCols = 2

// LargeIconHeroMark draws the glyph before it as a hero icon, about three
// rows tall, centred on its two cells: the picture of an empty state.
const LargeIconHeroMark = "\U0010F013"

// textIconMark draws the glyph before it as tall as the text of its row: an
// icon in a row of text, such as the commands at the end of a tab strip, must
// not shout over the names beside it. A bar of its own height has large icons.
const textIconMark = "\U0010F014"

// PaintTextIcon writes icon at (x, y) as tall as the text of its row, where
// the viewer is a phone (IsLargeIcon), over the two cells of a large icon.
func PaintTextIcon(buf *surface.CellBuffer, x, y int, icon string, fg, bg cell.Color) {
	buf.WriteString(x, y, singleGlyph(icon), fg, bg, 0)
	buf.WriteString(x+1, y, textIconMark, fg, bg, 0)
}

// largeIconBadge after a large icon's mark asks the browser page to draw a
// badge on the icon's top-right corner, as a native tab bar does
// (crude.js paintBadge). largeIconBadge alone is a dot; largeIconBadge+n
// carries the count n, and maxIconBadge shows as "99+".
const (
	largeIconBadge = 0x10F020
	maxIconBadge   = 100
)

// PaintIconBadge writes the badge of the large icon whose glyph cell is at
// (x, y): count, or a dot when count is 0. fill colors the badge and bg is
// the surface around the icon, which also writes the count. The terminal
// draws nothing in the badge cell.
func PaintIconBadge(buf *surface.CellBuffer, x, y, count int, fill, bg cell.Color) {
	n := min(max(0, count), maxIconBadge)
	buf.WriteString(x+LargeIconCols, y, string(rune(largeIconBadge+n)), fill, bg, 0)
}

// PhoneSwitchCols is the width of a phone switch (PaintTouchSwitch).
const PhoneSwitchCols = 5

// PaintTouchSwitch paints a phone switch whose middle row is y, from column x:
// a track with a round knob, which is white on the accent while the switch is
// on. A busy switch has its knob in the middle; a disabled one is quiet. behind
// is the surface around it.
func PaintTouchSwitch(buf *surface.CellBuffer, x, y int, on, busy, disabled bool, tokens *TokenSet, behind cell.Color) {
	mark, track, knob := switchOff, tokens.Color(ColorBorder), tokens.Color(ColorMuted)
	if on {
		mark, track, knob = switchOn, tokens.Color(ColorAccent), cell.ContrastColor(cell.Black)
	}
	if busy {
		mark = switchBusy
	} else if disabled {
		track, knob = tokens.Color(ColorPopupSubtleBg), tokens.Color(ColorBorder)
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: PhoneSwitchCols, H: 1}, cell.BlankCell(behind))
	if !tokens.ShapeCells() {
		// Keep the entire switch target and all three positions in cell mode.
		offset := 0
		if busy {
			offset = 1
		} else if on {
			offset = PhoneSwitchCols - 2
		}
		FillRect(buf, 0, 0, Rect{X: x, Y: y, W: PhoneSwitchCols, H: 1}, cell.BlankCell(track))
		FillRect(buf, 0, 0, Rect{X: x + offset, Y: y, W: 2, H: 1}, cell.BlankCell(knob))
		return
	}
	buf.WriteString(x, y, mark, track, behind, 0)
	buf.WriteString(x+1, y, switchKnob, knob, behind, 0)
}

// PaintLargeIcon writes a destination of the tab bar at (x, y): the glyph cell
// and its mark, in fg on bg. With pill, the page draws a pill of bg behind it.
// Only a touch viewer, which is always the browser page, gets large icons.
func PaintLargeIcon(buf *surface.CellBuffer, x, y int, icon string, fg, bg cell.Color, pill bool) {
	mark := barIconMark
	if pill {
		mark = LargeIconPillMark
	}
	buf.WriteString(x, y, LargeIcon(icon, mark), fg, bg, 0)
}

// IsLargeIcon reports whether icon is one Nerd Font glyph, which a touch
// viewer draws large (PaintIcon). Other icons, such as a status letter, an
// emoji or the logo of an agent, which has two cells already, stay text.
func IsLargeIcon(icon string) bool {
	icon = singleGlyph(icon)
	r, size := utf8.DecodeRuneInString(icon)
	return size > 0 && size == len(icon) && (r >= 0xE000 && r <= 0xF8FF || r >= 0xF0000 && r <= 0xFFFFD)
}

// PaintIcon writes the leading icon of a touch row at (x, y): large when
// large is set and the icon is a Nerd Font glyph, else as text. A low icon
// sits between its row and the next, beside two lines of text.
func PaintIcon(buf *surface.CellBuffer, x, y int, icon string, fg, bg cell.Color, large, low bool) {
	if !large || !IsLargeIcon(icon) {
		buf.WriteString(x, y, icon, fg, bg, 0)
		if large && low {
			paintLead(buf, leadIcon, x, y, x+rendering.VisibleWidth(icon))
		}
		return
	}
	mark := LargeIconMark
	if low {
		mark = LargeIconLowMark
	}
	buf.WriteString(x, y, LargeIcon(icon, mark), fg, bg, 0)
}

// PaintEndIcon writes the last icon of a row, whose ink ends at column end. A
// low icon sits between its row and the next, as in PaintIcon.
func PaintEndIcon(buf *surface.CellBuffer, end, y int, icon string, fg, bg cell.Color, low bool) {
	mark := LargeIconEndMark
	if low {
		mark = endLowIconMark
	}
	text := LargeIcon(icon, mark)
	buf.WriteString(end-rendering.VisibleWidth(text), y, text, fg, bg, 0)
}

// PhoneTabSlots places n tab bar destinations of iconW columns each across
// width. The icons are evenly spaced and the group is centred exactly: the
// space before the first icon equals the space after the last. Each slot is
// a touch target that reaches halfway to its neighbours; icon is the first
// column of the icon inside the slot.
func PhoneTabSlots(width, n, iconW int) (slots []Rect, icon []int) {
	if n <= 0 || width < n*iconW {
		return nil, nil
	}
	// Icons start at c0 + k*d with c0 = (width-iconW-(n-1)d)/2. An exact
	// middle needs width-iconW-(n-1)d even; take the spacing of the right
	// parity nearest an equal share.
	rest := func(d int) int { return width - iconW - (n-1)*d }
	d := width / n
	if rest(d)%2 != 0 {
		up, down := d+1, d-1
		switch {
		case rest(up)%2 == 0 && rest(up) >= 0 && (n*up-width) <= (width-n*down):
			d = up
		case down >= iconW && rest(down)%2 == 0:
			d = down
		}
	}
	c0 := max(0, rest(d)/2)
	slots, icon = make([]Rect, n), make([]int, n)
	start := 0
	for k := range n {
		at := c0 + k*d
		end := width
		if k < n-1 {
			end = at + (d+iconW)/2
		}
		slots[k] = Rect{X: start, W: max(1, end-start)}
		icon[k] = at - start
		start = end
	}
	return slots, icon
}

// PhoneRailSlots places n navigation rail destinations down a rail of width
// and height cells. The icons are evenly spaced, each on the middle row of
// its slot, and the group is centred: the space above the first icon equals
// the space below the last.
func PhoneRailSlots(width, height, n int) []Rect {
	if n <= 0 || width < LargeIconCols || height < n {
		return nil
	}
	pitch := min(height/n, PhoneTargetRows+2)
	first := (height - (n-1)*pitch - 1) / 2 // the first icon's row
	top := max(0, first-(pitch-1)/2)
	slots := make([]Rect, n)
	for i := range slots {
		slots[i] = Rect{Y: top + i*pitch, W: width, H: pitch}
	}
	return slots
}

// PaintRoundedRect fills r (relative to ox, oy) with fill and rounds its
// corners against behind, the color of the surface around it. A one-row
// rect becomes a pill with half-circle ends.
func PaintRoundedRect(buf *surface.CellBuffer, ox, oy int, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	if buf == nil || r.Empty() {
		return
	}
	FillRect(buf, ox, oy, r, cell.BlankCell(fill))
	x0, y0 := ox+r.X, oy+r.Y
	x1, y1 := x0+r.W-1, y0+r.H-1
	if r.W < 2 || !tokens.ShapeCells() {
		return
	}
	if r.H == 1 {
		buf.WriteString(x0, y0, PillLeft, fill, behind, 0)
		buf.WriteString(x1, y0, PillRight, fill, behind, 0)
		return
	}
	buf.WriteString(x0, y0, RoundTopLeft, fill, behind, 0)
	buf.WriteString(x1, y0, RoundTopRight, fill, behind, 0)
	buf.WriteString(x0, y1, RoundBottomLeft, fill, behind, 0)
	buf.WriteString(x1, y1, RoundBottomRight, fill, behind, 0)
}

// PaintRoundedRow paints row of a rounded rect of rows rows: a list paints
// its items one line at a time. The line is w columns at (x, y).
func PaintRoundedRow(buf *surface.CellBuffer, x, y, w, row, rows int, fill, behind cell.Color, tokens *TokenSet) {
	if buf == nil || w <= 0 {
		return
	}
	FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(fill))
	if w < 2 || !tokens.ShapeCells() {
		return
	}
	switch row {
	case 0:
		buf.WriteString(x, y, RoundTopLeft, fill, behind, 0)
		buf.WriteString(x+w-1, y, RoundTopRight, fill, behind, 0)
	case rows - 1:
		buf.WriteString(x, y, RoundBottomLeft, fill, behind, 0)
		buf.WriteString(x+w-1, y, RoundBottomRight, fill, behind, 0)
	}
}

// PhoneSearchGap is the blank row between a search bar and a list of two-line
// rows on a phone that has height rows for both. A short screen gives it to
// the list. A row with one line of text brings its own blank row.
func PhoneSearchGap(height int) int {
	if height < 5*PhoneTargetRows {
		return 0
	}
	return 1
}

// CardRow says which neighbours a row of a card touches: the rows of one card
// share their inner edges, where only a hairline from column Rule on parts them.
type CardRow struct {
	JoinAbove, JoinBelow bool
	Rule                 int
}

// Paint paints line row of a card row that is rows lines high, w columns wide
// at (x, y).
func (c CardRow) Paint(buf *surface.CellBuffer, x, y, w, row, rows int, tokens *TokenSet, fill, behind cell.Color) {
	if row == 0 && c.JoinAbove || row == rows-1 && c.JoinBelow {
		FillRect(buf, 0, 0, Rect{X: x, Y: y, W: w, H: 1}, cell.BlankCell(fill))
	} else {
		PaintRoundedRow(buf, x, y, w, row, rows, fill, behind, tokens)
	}
	if row == 0 && c.JoinAbove {
		rule := "▔"
		if tokens.ShapeCells() {
			rule = ruleTop
		}
		for col := c.Rule; col < w; col++ {
			buf.WriteString(x+col, y, rule, tokens.Color(ColorPopupDivider), fill, 0)
		}
	}
}

// PaintTopRounded fills r with fill and rounds only its top corners: the
// top of a bottom sheet.
func PaintTopRounded(buf *surface.CellBuffer, ox, oy int, r Rect, fill, behind cell.Color, tokens *TokenSet) {
	if buf == nil || r.Empty() {
		return
	}
	FillRect(buf, ox, oy, r, cell.BlankCell(fill))
	if r.W < 2 || !tokens.ShapeCells() {
		return
	}
	buf.WriteString(ox+r.X, oy+r.Y, RoundTopLeft, fill, behind, 0)
	buf.WriteString(ox+r.X+r.W-1, oy+r.Y, RoundTopRight, fill, behind, 0)
}

// FABWidth is the width of a floating action button with icon and label:
// the button's side padding, the large icon, a gap and the label.
func FABWidth(icon, label string) int {
	w := 2*snackbarPad + rendering.VisibleWidth(label)
	if icon != "" {
		w += LargeIconCols + 2
	}
	return w
}

// PaintFAB paints a floating action button in r (relative to ox, oy): the
// one command of a phone screen, at the bottom right corner above the
// content. The accent fills it when it is what people come for. A quiet one is
// raised but leaves the lead to the content. behind is the surface around it.
func PaintFAB(buf *surface.CellBuffer, ox, oy int, r Rect, icon, label string, quiet bool, tokens *TokenSet, behind cell.Color) {
	if buf == nil || r.Empty() || tokens == nil {
		return
	}
	fill := tokens.Color(ColorAccent)
	ink := cell.ContrastColor(fill)
	iconInk := ink
	if quiet {
		fill, ink, iconInk = FilterSurface(tokens), tokens.Color(ColorFg), tokens.Color(ColorFg)
	}
	PaintRoundedRect(buf, ox, oy, r, fill, behind, tokens)
	x, y := ox+r.X+snackbarPad, oy+r.Y+r.H/2
	if icon != "" {
		PaintIcon(buf, x, y, icon, iconInk, fill, true, false)
		x += LargeIconCols + 2
	}
	label = rendering.TruncateVisual(label, max(0, ox+r.X+r.W-snackbarPad-x), "…")
	buf.WriteString(x, y, label, ink, fill, cell.AttrBold)
}

// ChoiceMark is the radio button of a choice, or its check box when the
// person can choose more than one.
func ChoiceMark(tokens *TokenSet, multiple, chosen bool) string {
	icon := ActionIcon{Text: choiceText(multiple, chosen)}
	switch {
	case multiple && chosen:
		icon.Nerd = "\U000F0132"
	case multiple:
		icon.Nerd = "\U000F0131"
	case chosen:
		icon.Nerd = "\U000F043E"
	default:
		icon.Nerd = "\U000F043D"
	}
	return icon.ForFont(tokens.NerdFont())
}

// choiceText is the mark of a choice in plain characters.
func choiceText(multiple, chosen bool) string {
	switch {
	case multiple && chosen:
		return "[x]"
	case multiple:
		return "[ ]"
	case chosen:
		return "●"
	default:
		return "○"
	}
}
