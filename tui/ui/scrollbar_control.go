package ui

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/theme"
)

const scrollbarMinPointerTarget = 3

// minThumbAcross is the least width of a horizontal thumb. One cell is half as
// wide as it is high, too little to see and to grab beside a very long line.
const minThumbAcross = 4

// ScrollbarControl paints a padded vertical or horizontal scrollbar from a ScrollModel.
// This is the single scrollbar paint path for ui collections.
type ScrollbarControl struct {
	Base
	scroll *ScrollModel
	tokens *TokenSet
	// surfaceRole resolves the gutter fill color so the reserved scrollbar
	// column matches the surface it sits on (shell ColorBg, popup
	// ColorPopupBg). NewScrollbarControl defaults it to ColorBg.
	surfaceRole       SemanticColor
	dragging          bool
	dragOffset        int
	direction         Direction
	onScroll          func(oldOffset, newOffset int)
	pointerTargetSize int
	overview          *ScrollbarOverview
	// phone shows the position as a thumb without a track. In a docked
	// panel, which starts on the phone margins, it stands at the edge of
	// the screen, bleed columns right of the bar's own column.
	phone bool
	bleed int
	// viewer is a touch viewer, which shows the position itself: it alone knows
	// where the content is between two rows (Host.ScrollAreas).
	viewer bool
}

// ScrollbarOverview is an immutable, row-major miniature of the same content
// indexed by ScrollModel. Its caller owns sampling; this control owns viewport
// shading, the track, hit testing and captured navigation. Nil keeps normal bars.
type ScrollbarOverview struct {
	Width, Height int
	Cells         []rune
}

func (s *ScrollbarControl) SetOverview(value *ScrollbarOverview) { s.overview = value }

// NewScrollbarControl creates a scrollbar bound to scroll.
func NewScrollbarControl(id ComponentID, scroll *ScrollModel, tokens *TokenSet) *ScrollbarControl {
	return &ScrollbarControl{
		Base:              NewBase(id),
		scroll:            scroll,
		tokens:            tokens,
		surfaceRole:       ColorBg, // shell default; popups opt into ColorPopupBg
		direction:         Vertical,
		pointerTargetSize: scrollbarMinPointerTarget,
	}
}

// SetTokens updates theme tokens.
func (s *ScrollbarControl) SetTokens(ts *TokenSet) { s.tokens = ts }

// SetSurfaceBackground selects the token role that fills the reserved gutter
// column around the track, mirroring ActionBar. Docked/shell surfaces keep
// the zero-value ColorBg default; popup-hosted surfaces call this with
// ColorPopupBg so the gutter matches the window body fill instead of showing
// as a darker strip.
func (s *ScrollbarControl) SetSurfaceBackground(role SemanticColor) { s.surfaceRole = role }

// SetScroll binds a scroll model.
func (s *ScrollbarControl) SetScroll(m *ScrollModel)         { s.scroll = m }
func (s *ScrollbarControl) SetDirection(direction Direction) { s.direction = direction }

// SetPointerTargetSize caps perpendicular hit expansion for compositions with
// adjacent interactive gutters. Values below the painted width are clamped by
// PointerHitBounds; the default target is three terminal cells.
func (s *ScrollbarControl) SetPointerTargetSize(size int) { s.pointerTargetSize = max(1, size) }

// OnScroll registers a lightweight synchronization hook for consumers that
// mirror ScrollModel.Offset into another authoritative model (file tree,
// terminal scrollback, chat auto-scroll policy). It runs only when the offset
// actually changes.
func (s *ScrollbarControl) OnScroll(fn func(oldOffset, newOffset int)) { s.onScroll = fn }

// PointerHitBounds gives the one-cell stroke a practical target toward its
// content without changing paint or layout geometry. Expansion is left/up
// (toward content); a host that reserves fewer blank columns before the track
// lowers the target with SetPointerTargetSize so a neighbouring control's
// click cannot land on the bar. Remains parent-clipped.
func (s *ScrollbarControl) PointerHitBounds(r Rect) Rect {
	if s.phone {
		return Rect{} // a finger scrolls the content; the thumb only shows where
	}
	// Do not extend over a collection's action column. Check the bound
	// model here because a bar can be rebound when the page changes.
	if s.direction == Vertical && s.scroll != nil && s.scroll.trailingControl {
		return r
	}
	target := max(1, s.pointerTargetSize)
	if s.direction == Horizontal {
		if extra := target - r.H; extra > 0 {
			r.Y -= extra
			r.H += extra
		}
		return r
	}
	if extra := target - r.W; extra > 0 {
		r.X -= extra
		r.W += extra
	}
	return r
}

// Measure: ScrollbarWidth metric columns wide (1 by default), full height.
func (s *ScrollbarControl) Measure(_ LayoutContext, cs Constraints) Size {
	w := 1
	if s.tokens != nil && s.tokens.Metrics().ScrollbarWidth > 0 {
		w = s.tokens.Metrics().ScrollbarWidth
	}
	if s.direction == Horizontal {
		return cs.ClampSize(Size{W: cs.MaxW, H: w})
	}
	return cs.ClampSize(Size{W: w, H: cs.MaxH})
}

// Layout stores bounds and syncs viewport height to track height.
func (s *ScrollbarControl) Layout(ctx LayoutContext, r Rect) {
	s.SetBounds(r)
	s.phone, s.bleed = ctx.Phone() && s.direction == Vertical, ctx.DockInset
	s.viewer = s.phone && ctx.Viewer
	if s.direction == Horizontal && s.scroll != nil {
		s.scroll.minThumb = minThumbAcross
	}
}

// LayoutRight fits a vertical scrollbar against the right edge of a panel
// and returns the space for its content. Fixed headings stay above the track.
// A flush layout has no gutter to borrow for a wider pointer target.
func (s *ScrollbarControl) LayoutRight(ctx LayoutContext, area Rect, headerRows int) Rect {
	header := min(max(0, headerRows), max(0, area.H))
	return s.LayoutRightIf(ctx, area, header, s.NeededForViewport(area.H-header))
}

// LayoutRightIf uses overflow measured by the content owner, for example
// a list with multi-line items or a form that wraps at the available width.
func (s *ScrollbarControl) LayoutRightIf(ctx LayoutContext, area Rect, headerRows int, overflow bool) Rect {
	header := min(max(0, headerRows), max(0, area.H))
	track := Rect{}
	if ctx.Phone() && ctx.DockInset > 0 && area.W > 0 && area.H > header && overflow {
		// A phone shows it in the margin (Paint), so the content keeps its
		// width and its edge whether it scrolls or not.
		track = Rect{X: area.X + area.W - 1, Y: area.Y + header, W: 1, H: area.H - header}
	} else if area.W > ScrollbarWidth && area.H > header && overflow {
		area.W -= ScrollbarWidth
		track = Rect{X: area.X + area.W, Y: area.Y + header, W: ScrollbarWidth, H: area.H - header}
	}
	s.SetPointerTargetSize(ScrollbarWidth)
	s.Layout(ctx, track)
	return area
}

// Paint draws track and thumb.
func (s *ScrollbarControl) Paint(buf *surface.CellBuffer, originX, originY int, ctx PaintContext) {
	r := s.Bounds()
	if r.Empty() || s.scroll == nil {
		return
	}
	var bg, trackFG, thumbFG, activeFG, hoverBG cell.Color
	if s.tokens != nil {
		bg = s.tokens.Color(s.surfaceRole)
		trackFG = s.tokens.Color(ColorBorder)
		// Quiet until the pointer or a drag needs it.
		thumbFG = bg.Blend(s.tokens.Color(ColorMuted), .55)
		if s.tokens.Lines() {
			thumbFG = s.tokens.Color(ColorMuted)
		}
		activeFG = s.tokens.Color(ColorFg)
		hoverBG = s.tokens.Color(ColorHover)
	} else {
		fallback := NewTokenSet(theme.DefaultDark())
		bg = fallback.Color(s.surfaceRole)
		trackFG = fallback.Color(ColorBorder)
		thumbFG = fallback.Color(ColorMuted)
		activeFG = fallback.Color(ColorFg)
		hoverBG = fallback.Color(ColorHover)
	}
	ox, oy := originX+r.X, originY+r.Y
	if s.phone && s.tokens != nil {
		s.paintPhone(buf, ox+r.W-1, oy, r.H, bg)
		return
	}
	if !bg.IsDefault() {
		FillRect(buf, 0, 0, Rect{X: ox, Y: oy, W: r.W, H: r.H}, cell.BlankCell(bg))
	}
	if image := s.overview; image != nil && s.direction == Vertical && image.Width > 0 && image.Height > 0 && len(image.Cells) == image.Width*image.Height {
		top, thumb := s.scroll.ThumbBounds(r.H)
		for y := 0; y < r.H; y++ {
			fill, fg := bg, thumbFG
			if y >= top && y < top+thumb {
				fill = hoverBG
				fg = activeFG
			}
			for x := 0; x < r.W-1; x++ {
				glyph := ' '
				if y < image.Height && x < image.Width && image.Cells[y*image.Width+x] != 0 {
					glyph = image.Cells[y*image.Width+x]
				}
				buf.Set(ox+x, oy+y, cell.NewCell(glyph, fg, fill, 0))
			}
			if s.scroll.MaxOffset() > 0 {
				glyph, ink := '│', trackFG
				if y >= top && y < top+thumb {
					glyph, ink = '┃', activeFG
					if ctx.Hovered || s.dragging {
						glyph = '█'
					}
				}
				buf.Set(ox+r.W-1, oy+y, cell.NewCell(glyph, ink, bg, 0))
			}
		}
		return
	}
	if s.scroll.MaxOffset() <= 0 {
		// Fill the reserved gutter so it doesn't show through as a light strip.
		// Settings panels omit this control entirely via Needed().
		return
	}
	trackLen := r.H
	if s.direction == Horizontal {
		trackLen = r.W
	}
	top, th := s.scroll.ThumbBounds(trackLen)
	emphasized := ctx.Hovered || s.dragging
	for pos := 0; pos < trackLen; pos++ {
		if s.direction == Horizontal {
			ch := '▁'
			fg := trackFG
			if pos >= top && pos < top+th {
				ch = '▂'
				fg = thumbFG
				if emphasized {
					ch = '▄'
					fg = activeFG
				}
			}
			buf.Set(ox+pos, oy+r.H/2, cell.NewCell(ch, fg, bg, 0))
			continue
		}
		ch := '│'
		fg := trackFG
		cellBG := bg
		if pos >= top && pos < top+th {
			ch = '┃'
			fg = thumbFG
			if emphasized {
				ch, fg = '█', activeFG
				cellBG = hoverBG
			}
		}
		buf.Set(ox+r.W/2, oy+pos, cell.NewCell(ch, fg, cellBG, 0))
	}
}

// paintPhone lays the thumb over the content, as phones do: a content row
// keeps its own color under it and gives it no column. On the margin of a
// docked panel no content paints under it, so its whole column is set.
func (s *ScrollbarControl) paintPhone(buf *surface.CellBuffer, x, y, h int, bg cell.Color) {
	for row := range h {
		if s.bleed > 0 {
			thumb := cell.BlankCell(bg)
			if !s.viewer {
				thumb = PhoneScrollbarCell(s.scroll, h, row, s.tokens, bg)
			}
			buf.Set(x+s.bleed, y+row, thumb)
			continue
		}
		if s.viewer {
			return
		}
		if thumb := PhoneScrollbarCell(s.scroll, h, row, s.tokens, buf.Get(x, y+row).BG); thumb.Char != ' ' {
			buf.Set(x, y+row, thumb)
		}
	}
}

// Needed reports whether the scrollbar should occupy a column. On-demand
// scrollbars stay hidden when content fits the viewport.
func (s *ScrollbarControl) Needed() bool {
	return s != nil && s.scroll != nil && s.scroll.MaxOffset() > 0
}

// NeededForViewport reports overflow against the viewport being laid out now,
// rather than the ScrollModel's previous-frame viewport. Collection layouts
// use this to avoid fit/overflow flicker and zero-width first-frame bars.
func (s *ScrollbarControl) NeededForViewport(viewport int) bool {
	return s != nil && s.scroll != nil && s.scroll.Content() > max(0, viewport)
}
func (s *ScrollbarControl) IsDragging() bool { return s.dragging }

// CancelPointerCapture ends an in-progress thumb drag without applying scroll.
func (s *ScrollbarControl) CancelPointerCapture() {
	s.dragging = false
	s.dragOffset = 0
}

// Handle maps click/drag on the track to scroll position.
func (s *ScrollbarControl) Handle(ctx EventContext, evt Event) EventResult {
	switch evt.Kind {
	case EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft || s.scroll == nil || s.scroll.MaxOffset() <= 0 {
			return EventResult{}
		}
		coordinate := ctx.LocalY
		if s.direction == Horizontal {
			coordinate = ctx.LocalX
		}
		old := s.scroll.Offset()
		captured := s.beginDrag(coordinate)
		result := EventResult{Handled: true, Invalidate: s.scrollInvalidation(old)}
		if captured {
			result.Action = &Action{ID: "ui.capture"}
		}
		return result
	case EventMouseMotion:
		if !s.dragging || s.scroll == nil {
			return EventResult{}
		}
		coordinate := ctx.LocalY
		if s.direction == Horizontal {
			coordinate = ctx.LocalX
		}
		old := s.scroll.Offset()
		s.dragTo(coordinate)
		return EventResult{Handled: true, Invalidate: s.scrollInvalidation(old)}
	case EventMouseRelease:
		if !s.dragging || evt.MouseRelease.Button != tea.MouseLeft {
			return EventResult{}
		}
		coordinate := ctx.LocalY
		if s.direction == Horizontal {
			coordinate = ctx.LocalX
		}
		old := s.scroll.Offset()
		s.dragTo(coordinate)
		s.dragging = false
		s.dragOffset = 0
		return EventResult{Handled: true, Invalidate: s.scrollInvalidation(old)}
	case EventMouseWheel:
		if s.scroll == nil {
			return EventResult{}
		}
		old := s.scroll.Offset()
		delta := evt.WheelDelta()
		if across := evt.WheelAcross(); s.direction == Horizontal && across != 0 {
			delta = across
		}
		if delta == 0 {
			return EventResult{}
		}
		s.scroll.ScrollBy(delta)
		return EventResult{Handled: true, Invalidate: s.scrollInvalidation(old)}
	}
	return EventResult{}
}

func (s *ScrollbarControl) beginDrag(coordinate int) bool {
	r := s.Bounds()
	trackLen := r.H
	if s.direction == Horizontal {
		trackLen = r.W
	}
	if s.scroll == nil || trackLen <= 0 || s.scroll.MaxOffset() <= 0 {
		return false
	}
	top, th := s.scroll.ThumbBounds(trackLen)
	if coordinate >= top && coordinate < top+th {
		s.dragging = true
		s.dragOffset = coordinate - top
		return true
	}
	if s.overview != nil && s.direction == Vertical {
		s.dragging = true
		s.dragOffset = th / 2
		s.dragTo(coordinate)
		return true
	}
	page := max(1, s.scroll.Viewport()-1)
	if coordinate < top {
		page = -page
	}
	s.scroll.ScrollBy(page)
	return false
}

func (s *ScrollbarControl) dragTo(coordinate int) {
	if s.scroll == nil {
		return
	}
	r := s.Bounds()
	maxOff := s.scroll.MaxOffset()
	trackLen := r.H
	if s.direction == Horizontal {
		trackLen = r.W
	}
	if maxOff <= 0 || trackLen <= 0 {
		return
	}
	_, th := s.scroll.ThumbBounds(trackLen)
	adjusted := max(coordinate-s.dragOffset, 0)
	available := trackLen - th
	if available <= 0 {
		s.scroll.ScrollTo(0)
		return
	}
	if adjusted > available {
		adjusted = available
	}
	s.scroll.dragThumb(adjusted, trackLen, available)
}

// ScrollToLocalY maps a local Y on the track to a content scroll offset.
func (s *ScrollbarControl) ScrollToLocalY(localY int) {
	s.scrollToCoordinate(localY, s.Bounds().H)
}

func (s *ScrollbarControl) ScrollToLocalX(localX int) {
	s.scrollToCoordinate(localX, s.Bounds().W)
}

func (s *ScrollbarControl) scrollToCoordinate(coordinate, trackLen int) {
	if s.scroll == nil {
		return
	}
	if trackLen <= 1 {
		s.scroll.ScrollTo(0)
		return
	}
	maxOff := s.scroll.MaxOffset()
	if maxOff <= 0 {
		return
	}
	if coordinate < 0 {
		coordinate = 0
	}
	if coordinate >= trackLen {
		coordinate = trackLen - 1
	}
	// Linear map
	off := coordinate * maxOff / (trackLen - 1)
	s.scroll.ScrollTo(off)
}

func (s *ScrollbarControl) scrollInvalidation(oldOffset int) Invalidation {
	if s.scroll == nil || s.scroll.Offset() == oldOffset {
		return InvalidatePaint
	}
	if s.onScroll != nil {
		s.onScroll(oldOffset, s.scroll.Offset())
	}
	// Some collections read Offset in Paint, while retained forms apply it to
	// child bounds in Layout. Scrolling must satisfy both contracts.
	return InvalidateLayout | InvalidatePaint
}

// Semantics for the scrollbar.
func (s *ScrollbarControl) Semantics() Semantics {
	return Semantics{Role: RoleScrollBar, Label: "scrollbar"}
}
