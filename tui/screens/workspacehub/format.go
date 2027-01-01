package workspacehub

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// USD formats a cost for people: two decimals, and a small nonzero cost is
// never shown as zero.
func USD(value float64) string {
	switch {
	case value <= 0:
		return "$0.00"
	case value < 0.01:
		return "<$0.01"
	case value >= 10000:
		return "$" + Count(int64(value+0.5))
	}
	return fmt.Sprintf("$%.2f", value)
}

// Count formats an integer with thousands separators.
func Count(value int64) string {
	text := strconv.FormatInt(value, 10)
	if len(text) <= 3 {
		return text
	}
	var out strings.Builder
	lead := len(text) % 3
	if lead > 0 {
		out.WriteString(text[:lead])
	}
	for i := lead; i < len(text); i += 3 {
		if out.Len() > 0 {
			out.WriteByte(',')
		}
		out.WriteString(text[i : i+3])
	}
	return out.String()
}

// Tokens formats a token count compactly: 940, 12.4k, 3.1M.
func Tokens(value int64) string {
	switch {
	case value >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(value)/1e9)
	case value >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(value)/1e6)
	case value >= 10_000:
		return fmt.Sprintf("%.0fk", float64(value)/1e3)
	case value >= 1_000:
		return fmt.Sprintf("%.1fk", float64(value)/1e3)
	}
	return strconv.FormatInt(value, 10)
}

// Day formats a date without the year when it is this year.
func Day(at time.Time, now time.Time) string {
	if at.Year() == now.Year() {
		return at.Format("Jan 2")
	}
	return at.Format("Jan 2, 2006")
}

// DateRange formats the span between two unix-nanosecond times.
func DateRange(first, last int64, now time.Time) string {
	if first == 0 || last == 0 {
		return ""
	}
	from, to := Day(time.Unix(0, first), now), Day(time.Unix(0, last), now)
	if from == to {
		return from
	}
	return from + " – " + to
}

// pen paints text into a page that scrolls. Rows outside the viewport are
// skipped, so a page paints its whole content in one pass.
type pen struct {
	buf      *surface.CellBuffer
	tokens   *ui.TokenSet
	bg       cell.Color
	x, y     int // page origin in the buffer
	offset   int // first content row shown
	viewport int
	width    int
	phone    bool
}

func (p pen) visible(row int) bool { return row >= p.offset && row < p.offset+p.viewport }

func (p pen) text(col, row, width int, text string, role ui.SemanticColor, attr cell.Attrs) int {
	width = min(width, max(0, p.width-col))
	if width <= 0 || !p.visible(row) {
		return col + min(width, rendering.VisibleWidth(text))
	}
	if rendering.VisibleWidth(text) > width {
		text = rendering.TruncateVisual(text, width, "…")
	}
	end := p.buf.WriteString(p.x+col, p.y+row-p.offset, text, p.tokens.Color(role), p.bg, attr)
	return end - p.x
}

// right paints text so it ends at col+width.
func (p pen) right(col, row, width int, text string, role ui.SemanticColor, attr cell.Attrs) {
	w := rendering.VisibleWidth(text)
	if w > width {
		p.text(col, row, width, text, role, attr)
		return
	}
	p.text(col+width-w, row, w, text, role, attr)
}

// icon paints the picture of a row at col: one glyph, or a large icon on a
// phone, beside both lines of a row when two is set.
func (p pen) icon(col, row int, icon ui.ActionIcon, role ui.SemanticColor, two bool) {
	if p.visible(row) {
		ui.PaintIcon(p.buf, p.x+col, p.y+row-p.offset, icon.ForFont(p.tokens.NerdFont()), p.tokens.Color(role), p.bg, p.phone, two)
	}
}

// lead puts half a row between the title on row and the notes lines below it.
func (p pen) lead(col, row, notes int) {
	if p.visible(row) {
		p.tokens.OffsetLine(p.buf, p.x+col, p.y+row-p.offset, p.x+p.width, ui.LeadTitle)
	}
	for i := range notes {
		if p.visible(row + 1 + i) {
			p.tokens.OffsetLine(p.buf, p.x+col, p.y+row+1+i-p.offset, p.x+p.width, ui.LeadNote)
		}
	}
}

func (p pen) glyph(col, row int, glyph rune, role ui.SemanticColor) {
	if col >= 0 && col < p.width && p.visible(row) {
		p.buf.Set(p.x+col, p.y+row-p.offset, cell.NewCell(glyph, p.tokens.Color(role), p.bg, 0))
	}
}

// bar paints a share bar with an empty track.
func (p pen) bar(col, row, width int, share float64, role ui.SemanticColor) {
	for i, glyph := range ui.ShareBar(width, share) {
		if glyph == 0 {
			p.glyph(col+i, row, ui.ShareTrack, ui.ColorBorder)
			continue
		}
		p.glyph(col+i, row, glyph, role)
	}
}

// pageScroll keeps a scrolling page's offset and scrollbar.
type pageScroll struct {
	model *ui.ScrollModel
	bar   *ui.ScrollbarControl
	width int
	phone bool
}

func newPageScroll(id ui.ComponentID, tokens *ui.TokenSet) pageScroll {
	model := ui.NewScrollModel()
	return pageScroll{model: model, bar: ui.NewScrollbarControl(ui.NewID(id, "scrollbar"), model, tokens)}
}

// layout measures at full width first. Only overflowing pages give a column
// to the scrollbar. Painting and button placement share the final width.
func (s *pageScroll) layout(ctx ui.LayoutContext, bounds ui.Rect, height func(int) int) {
	s.phone = ctx.Phone()
	offset := s.model.Offset()
	ui.SyncScrollModel(s.model, height(bounds.W), bounds.H, offset)
	body := s.bar.LayoutRight(ctx, ui.Rect{W: bounds.W, H: bounds.H}, 0)
	s.width = body.W
	if body.W != bounds.W {
		// The narrower page can wrap to more rows. Do not lose the old
		// offset to the temporary clamp at the wider measurement.
		ui.SyncScrollModel(s.model, height(body.W), bounds.H, offset)
	}
}

func (s pageScroll) pen(buf *surface.CellBuffer, tokens *ui.TokenSet, x, y int) pen {
	return pen{buf: buf, tokens: tokens, bg: tokens.Color(ui.ColorBg), x: x, y: y, offset: s.model.Offset(), viewport: s.model.Viewport(), width: s.width, phone: s.phone}
}

// placeAction aligns an action with the page edge. A heading can give its
// following gap to the button instead of losing the title on a small grid.
func (s pageScroll) placeAction(ctx ui.LayoutContext, button *ui.Button, row, keep int) {
	w := button.Measure(ctx, ui.Loose(s.width, 1)).W
	if w+keep > s.width {
		row++
	}
	if y := row - s.model.Offset(); y >= 0 && y < s.model.Viewport() {
		button.Layout(ctx, ui.Rect{X: s.width - w, Y: y, W: w, H: 1})
	}
}

// handle scrolls with the wheel and the paging keys.
func (s pageScroll) handle(evt ui.Event) bool {
	before := s.model.Offset()
	switch {
	case evt.Kind == ui.EventMouseWheel:
		delta := evt.WheelDelta()
		if delta == 0 {
			return false
		}
		s.model.ScrollBy(delta)
	case evt.IsKey():
		switch evt.Key.String() {
		case "up":
			s.model.ScrollBy(-1)
		case "down":
			s.model.ScrollBy(1)
		case "pgup":
			s.model.ScrollBy(-max(1, s.model.Viewport()-1))
		case "pgdown":
			s.model.ScrollBy(max(1, s.model.Viewport()-1))
		case "home":
			s.model.ScrollTo(0)
		case "end":
			s.model.ScrollTo(s.model.MaxOffset())
		default:
			return false
		}
	default:
		return false
	}
	return s.model.Offset() != before || evt.IsKey()
}
