package panelchrome

import (
	"crude/tui/cell"
	"crude/tui/fileicons"
	"crude/tui/filetree"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
)

const (
	// PadLeft is the inset every panel body row shares so labels never
	// touch the activity rail.
	PadLeft = 1

	// SearchRows is the height of the filter/commit field.
	SearchRows = 1

	// HeaderRows is the chrome above a panel's scrollable body: icon+search
	// on one row, then the body immediately below.
	HeaderRows = SearchRows
)

// BadgePart is one trailing header chip, painted like the Agents count on
// the search row. Empty FG uses the muted token.
type BadgePart struct {
	Text string
	FG   cell.Color
}

// Title describes the shared panel header row: icon, then the interactive
// field, then an optional right-aligned badge. The panel name is not painted;
// the activity-rail icon already identifies the view.
type Title struct {
	// Icon is the panel glyph, painted in the accent color.
	Icon string
	// Badge is an optional right-aligned count or status word.
	Badge string
	// BadgeParts, when non-empty, replace Badge so a row can carry more than
	// one colored chip (explorer git + diagnostics).
	BadgeParts []BadgePart
	// Flush starts the row at the panel's edge, for a panel with no activity
	// rail beside it, such as a Workspace panel page.
	Flush bool
	// Phone lays the header out for a finger: the search field is a
	// rounded touch target that always spans the phone margins. The app
	// bar names the panel, so the header shows no icon, and the counts
	// have their phone places (section headers, the tab bar and the
	// drawer), so it shows no badge.
	Phone bool
}

// Rows is the height of the header: one row, or one touch target on a
// phone.
func (t Title) Rows() int {
	if t.Phone {
		return ui.PhoneTargetRows
	}
	return HeaderRows
}

// BodyWidth keeps headers and rows on the same edge. An idle scrollbar
// occupies no columns; the row painter owns its single cell of padding.
func BodyWidth(innerW int, scrolling bool) int {
	return filetree.SidebarContentWidth(innerW, scrolling)
}

// RowColors is the sidebar collection dialect shared by resource and command
// rows. It is deliberately distinct from popup-list focus colors.
func RowColors(tokens *ui.TokenSet, state ui.ControlState) (fg, bg cell.Color, attr cell.Attrs) {
	fg, bg = tokens.Color(ui.ColorFg), tokens.Color(ui.ColorBg)
	switch state {
	case ui.StateDisabled:
		fg = tokens.Color(ui.ColorMuted)
	case ui.StateFocused:
		fg, bg, attr = tokens.TreeCursorFg(), tokens.TreeCursorBg(), cell.AttrBold
	case ui.StateSelected:
		attr = cell.AttrBold
	case ui.StateHovered:
		bg = tokens.TreeHoverBg()
	}
	return
}

// FieldRect is the search/commit field on the header row, immediately after
// the icon and before any right-aligned badge. contentW is BodyWidth: the
// same right edge as the panel's scrollable rows.
func (t Title) FieldRect(contentW int) ui.Rect {
	contentW = max(0, contentW)
	if t.Phone && t.Flush {
		return ui.Rect{W: contentW, H: ui.PhoneTargetRows}
	}
	if t.Phone {
		return ui.Rect{X: ui.PhoneMargin, W: max(0, contentW-2*ui.PhoneMargin), H: ui.PhoneTargetRows}
	}
	start := min(contentW, t.pad()+t.iconCols())
	endReserve := 0
	if b := t.badgeCols(); b > 0 {
		endReserve = b
	}
	return ui.Rect{
		X: start,
		Y: 0,
		W: max(0, contentW-start-endReserve),
		H: SearchRows,
	}
}

// pad is the leading inset of the header and of every body row.
func (t Title) pad() int {
	if t.Flush {
		return 0
	}
	return PadLeft
}

func (t Title) iconCols() int {
	if t.Icon == "" {
		return 0
	}
	if ui.IsIcon(t.Icon) {
		return rendering.VisibleWidth(t.Icon) + 2 // the label column of the rows below
	}
	return rendering.VisibleWidth(t.Icon) + 1
}

func (t Title) badgeCols() int {
	w := t.badgeWidth()
	if w == 0 {
		return 0
	}
	return w + 2 // gap after search, plus the same end inset as list rows
}

func (t Title) badgeWidth() int {
	if len(t.BadgeParts) > 0 {
		n := 0
		for _, p := range t.BadgeParts {
			if p.Text == "" {
				continue
			}
			if n > 0 {
				n++
			}
			n += rendering.VisibleWidth(p.Text)
		}
		return n
	}
	if t.Badge == "" {
		return 0
	}
	return rendering.VisibleWidth(t.Badge)
}

// PaintTitle draws the header icon (and optional badge) on row 0 of r.
// The search/commit field is a child laid out with FieldRect and paints
// the span between them.
//
// The row is filled with the panel background first so a previous activity's
// longer title cannot bleed through when the panel swaps.
func PaintTitle(buf *surface.CellBuffer, ox, oy int, r ui.Rect, tokens *ui.TokenSet, t Title) {
	if buf == nil || tokens == nil || r.W <= 0 || r.H <= 0 {
		return
	}
	bg := tokens.Color(ui.ColorBg)
	ui.FillRect(buf, ox, oy, ui.Rect{X: r.X, Y: r.Y, W: r.W, H: min(r.H, t.Rows())}, cell.BlankCell(bg))
	if t.Phone {
		return // the search field is the whole header
	}

	x := ox + r.X
	y := oy + r.Y
	end := x + r.W

	x += t.pad()
	if t.Icon != "" && x < end {
		x = buf.WriteString(x, y, t.Icon, tokens.Color(ui.ColorMuted), bg, 0)
		x = buf.WriteString(x, y, " ", tokens.Color(ui.ColorFg), bg, 0)
	}

	badgeW := t.badgeCols()
	if badgeW >= end-x {
		badgeW = 0
	}
	if badgeW > 0 {
		t.paintBadge(buf, end-badgeW+1, y, tokens, bg)
	}
	_ = x
}

// paintBadge writes the badge from column x on row y.
func (t Title) paintBadge(buf *surface.CellBuffer, x, y int, tokens *ui.TokenSet, bg cell.Color) {
	muted := tokens.Color(ui.ColorMuted)
	if len(t.BadgeParts) == 0 {
		buf.WriteString(x, y, t.Badge, muted, bg, 0)
		return
	}
	written := false
	for _, p := range t.BadgeParts {
		if p.Text == "" {
			continue
		}
		if written {
			x = buf.WriteString(x, y, " ", muted, bg, 0)
		}
		fg := p.FG
		if fg.IsDefault() {
			fg = muted
		}
		x = buf.WriteString(x, y, p.Text, fg, bg, 0)
		written = true
	}
}

// NerdFont resolves the theme's nerd-font preference: an explicit setting
// wins, otherwise the terminal is probed. Every panel resolves it the same
// way so rail icons, panel title icons, and tree icons come from one font set.
func NerdFont(th *theme.Theme) bool {
	if th == nil {
		return fileicons.NerdFont(nil)
	}
	return fileicons.NerdFont(th.Tree.Config.UseNerdFont)
}
