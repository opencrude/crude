package launcher

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Card is a choice that people make often, so it is large: the last workspace
// of the start page, a new session and the last chat of workspace home. For a
// mouse and keys it looks like the field for a first message: it has the fill
// and the edge of a window, and the edge shows the focus. A finger gets a
// rounded card.
type Card struct {
	ui.Base
	tokens *ui.TokenSet
	action ui.Action
	text   CardText
	touch  bool
}

// CardText is what a card says.
type CardText struct {
	Icon, Title, Detail string
	// Note and More end the first and the second line.
	Note, More string
	// Go gives a finger an arrow button at the end of the card. It is for the
	// one choice that leads a page.
	Go bool
}

// The rows of a card: its edge and two lines, or three lines with an arrow.
const (
	CardRows      = 4
	cardShortRows = 3 // one line of text in its edge
	PhoneGoRows   = 5
)

// NewCard creates a card that sends action.
func NewCard(id ui.ComponentID, tokens *ui.TokenSet, action string) *Card {
	return &Card{Base: ui.NewBase(id), tokens: tokens, action: ui.Action{ID: action}}
}

// SetTokens updates the theme.
func (c *Card) SetTokens(tokens *ui.TokenSet) { c.tokens = tokens }

// Show sets what the card says and what its action carries. It reports a
// change of the text.
func (c *Card) Show(text CardText, payload any) bool {
	changed := c.text != text
	c.text, c.action.Payload = text, payload
	return changed
}

// Text is what the card says.
func (c *Card) Text() CardText { return c.text }

// Layout gives the card its place and learns whether a finger uses it.
func (c *Card) Layout(ctx ui.LayoutContext, r ui.Rect) {
	c.touch = ctx.Touch
	c.SetBounds(r)
}

// Paint draws a card with the edge of a window for a pointer and a rounded one
// for a finger.
func (c *Card) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	r := c.Bounds()
	if r.W < 8 || r.H < cardShortRows || c.tokens == nil {
		return
	}
	if c.touch {
		c.paintTouch(buf, ox, oy, r)
		return
	}
	bg, fg, muted, accent := c.tokens.Color(ui.ColorPopupBg), c.tokens.Color(ui.ColorFg), c.tokens.Color(ui.ColorMuted), c.tokens.Color(ui.ColorAccent)
	border := c.tokens.Color(ui.ColorPopupBorder)
	switch {
	case ctx.Focused:
		border = c.tokens.Color(ui.ColorPopupBorderFocused)
	case ctx.Hovered:
		border = border.Blend(fg, .3)
	}
	card := ui.Rect{X: ox + r.X, Y: oy + r.Y, W: r.W, H: r.H}
	ui.FillRect(buf, 0, 0, card, cell.BlankCell(bg))
	if c.tokens.Lines() {
		ui.PaintOutline(buf, card, c.tokens, border, c.tokens.Color(ui.ColorBg)) // the fill ends at the line
	} else {
		ui.PaintEdge(buf, card, border, bg, false)
	}
	x, y, w := card.X+2, card.Y+1, r.W-4
	if c.text.Icon != "" {
		buf.WriteString(x, y, c.text.Icon, accent, bg, 0)
		x, w = x+3, max(0, w-3)
	}
	// line puts text at the start of a row and more at its end, and returns
	// the columns between them.
	line := func(x, y, w int, text, more string, ink cell.Color, attr cell.Attrs, middle bool) (int, int) {
		room := w
		if moreW := rendering.VisibleWidth(more); moreW > 0 && moreW+8 < w {
			buf.WriteString(x+w-moreW, y, more, muted, bg, 0)
			room -= moreW + 2
		}
		fit := rendering.TruncateVisual(text, room, "…")
		if middle {
			fit = rendering.TruncateMiddleVisual(text, room, "…")
		}
		used := rendering.VisibleWidth(fit)
		buf.WriteString(x, y, fit, ink, bg, attr)
		return x + used, room - used
	}
	next, room := line(x, y, w, c.text.Title, c.text.Note, fg, cell.AttrBold, false)
	if r.H < CardRows {
		if room >= 12 {
			line(next+2, y, room-2, c.text.Detail, "", muted, 0, true)
		}
		return
	}
	line(x, y+1, w, c.text.Detail, c.text.More, muted, 0, true)
}

// paintTouch draws the card for a finger: the whole card is the button, and
// an arrow at the end of the leading one says so.
func (c *Card) paintTouch(buf *surface.CellBuffer, ox, oy int, r ui.Rect) {
	fill, accent, muted := ui.FilterSurface(c.tokens), c.tokens.Color(ui.ColorAccent), c.tokens.Color(ui.ColorMuted)
	ui.PaintRoundedRect(buf, ox, oy, r, fill, c.tokens.Color(ui.ColorBg), c.tokens)
	x, y, end := ox+r.X+ui.PhoneMargin, oy+r.Y+1, ox+r.X+r.W-ui.PhoneMargin
	if c.text.Go {
		const arrowW = 6
		arrow := ui.Rect{X: r.X + r.W - ui.PhoneMargin - arrowW, Y: r.Y + (r.H-ui.PhoneTargetRows)/2, W: arrowW, H: ui.PhoneTargetRows}
		ui.PaintRoundedRect(buf, ox, oy, arrow, accent, fill, c.tokens)
		ui.PaintIcon(buf, ox+arrow.X+(arrowW-ui.LargeIconCols)/2, oy+arrow.Y+1, ui.ActionIcon{Text: "→", Nerd: "\uf061"}.ForFont(c.tokens.NerdFont()), cell.ContrastColor(accent), accent, true, false)
		end = ox + arrow.X - 1
	}
	if c.text.Icon != "" {
		// Beside the middle of the text: of two lines, or of three and the arrow.
		row, low := y, true
		if r.H >= PhoneGoRows {
			row, low = y+1, false
		}
		ui.PaintIcon(buf, x, row, c.text.Icon, accent, fill, true, low)
		x += ui.PhoneLabelCol - ui.PhoneMargin
	}
	room := max(0, end-x)
	note := strings.Trim(c.text.Note+" · "+c.text.More, " ·")
	titleRoom := room
	if noteW := rendering.VisibleWidth(note); r.H < PhoneGoRows && noteW > 0 && noteW+8 < room {
		buf.WriteString(end-noteW, y, note, muted, fill, 0)
		titleRoom -= noteW + 2
	}
	buf.WriteString(x, y, rendering.TruncateVisual(c.text.Title, titleRoom, "…"), c.tokens.Color(ui.ColorFg), fill, cell.AttrBold)
	buf.WriteString(x, y+1, rendering.TruncateMiddleVisual(c.text.Detail, room, "…"), muted, fill, 0)
	if r.H >= PhoneGoRows {
		buf.WriteString(x, y+2, rendering.TruncateVisual(note, room, "…"), muted, fill, 0)
		c.tokens.OffsetLine(buf, x, y+2, x+room, ui.LeadNote)
	}
	c.tokens.OffsetLine(buf, x, y, x+room, ui.LeadTitle)
	c.tokens.OffsetLine(buf, x, y+1, x+room, ui.LeadNote)
}

// Handle sends the action for a click, Enter or Space.
func (c *Card) Handle(_ ui.EventContext, event ui.Event) ui.EventResult {
	key := event.IsKey() && (event.Key.Code == tea.KeyEnter || event.Key.Code == tea.KeySpace)
	if key || event.Kind == ui.EventMouseClick && event.MouseClick.Button == tea.MouseLeft {
		action := c.action
		return ui.EventResult{Handled: true, Action: &action, Invalidate: ui.InvalidatePaint | ui.InvalidateFocus}
	}
	return ui.EventResult{}
}

// Semantics names the card a button.
func (c *Card) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleButton, Label: c.text.Title, Value: c.text.Detail}
}
