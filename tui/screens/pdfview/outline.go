package pdfview

import (
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/surface"
	"crude/tui/ui"
)

// The contents panel lists the document's outline over the left side of
// the pages. On a narrow screen, or where pictures cannot be covered by
// cells (Sixel), it takes the whole width.

func (s *Screen) toggleOutline() {
	defer s.layoutControls()
	if len(s.info.Outline) == 0 {
		s.notice = "This PDF has no contents"
		return
	}
	s.outlineOpen = !s.outlineOpen
	if s.outlineOpen {
		s.finding, s.jumping = false, false
		if s.info.MoreOutline {
			s.request()
		}
		// Start at the entry of the page being read.
		page := s.layout.currentPage(s.scrollY)
		s.outlineSel = 0
		for i, e := range s.info.Outline {
			if e.Page >= 0 && e.Page <= page {
				s.outlineSel = i
			}
		}
		s.layoutOutline()
		s.keepOutlineSel()
	}
}

// newOutlineEdge makes the line between the panel and the pages. Dragging
// it sets the panel's width; it shows only while the panel is open beside
// the pages.
func newOutlineEdge(s *Screen, id ui.ComponentID) *ui.SplitDivider {
	split := ui.NewSplitModel(ui.Horizontal)
	split.SetDefaultSize(func(total int) int { return max(32, total*2/5) })
	split.SetMinSizes(20, 20)
	split.SetDividerSize(1)
	edge := ui.NewSplitDivider(id, split)
	edge.SetSurfaceBackground(ui.ColorPopupBg)
	edge.SetVisibleAt(func(int) bool { return s.outlineOpen && s.outlineBeside() })
	return edge
}

// outlineBeside reports whether the panel opens beside the pages rather
// than over all of them.
func (s *Screen) outlineBeside() bool {
	return s.graphics != tea.ImageSixel && s.viewport.W >= 60
}

func (s *Screen) layoutOutline() {
	v := s.viewport
	if !s.outlineBeside() {
		s.outlineEdge.Layout(s.layoutCtx, ui.Rect{})
		s.outlineRect = v
		return
	}
	s.outlineRect, _ = s.outlineEdge.LayoutSplit(s.layoutCtx, v)
}

// outlineCovers reports whether the panel hides the pages entirely.
func (s *Screen) outlineCovers() bool {
	return s.outlineOpen && s.outlineRect.W >= s.viewport.W
}

func (s *Screen) keepOutlineSel() {
	h := max(1, s.outlineRect.H-1)
	if s.outlineSel < s.outlineTop {
		s.outlineTop = s.outlineSel
	}
	if s.outlineSel >= s.outlineTop+h {
		s.outlineTop = s.outlineSel - h + 1
	}
	s.outlineTop = max(0, min(s.outlineTop, len(s.info.Outline)-h))
}

func (s *Screen) openOutlineEntry(i int) ui.EventResult {
	if i < 0 || i >= len(s.info.Outline) {
		return painted
	}
	e := s.info.Outline[i]
	s.outlineOpen = false
	if e.Page >= 0 {
		s.goToPlace(e.Page, e.Y, true)
	}
	return s.moved()
}

func (s *Screen) outlineKey(k tea.KeyPressMsg) ui.EventResult {
	n := len(s.info.Outline)
	h := max(1, s.outlineRect.H-1)
	switch k.String() {
	case "esc", "o":
		s.outlineOpen = false
	case "enter", "space", " ":
		return s.openOutlineEntry(s.outlineSel)
	case "down", "j":
		s.outlineSel = min(n-1, s.outlineSel+1)
	case "up", "k":
		s.outlineSel = max(0, s.outlineSel-1)
	case "pgdown":
		s.outlineSel = min(n-1, s.outlineSel+h)
	case "pgup":
		s.outlineSel = max(0, s.outlineSel-h)
	case "home", "g":
		s.outlineSel = 0
	case "end", "G", "shift+g":
		s.outlineSel = n - 1
	default:
		return ui.EventResult{}
	}
	s.keepOutlineSel()
	return painted
}

func (s *Screen) outlineClick(x, y int) ui.EventResult {
	r := s.outlineRect
	if !r.Contains(x, y) {
		// A tap beside the panel closes it.
		s.outlineOpen = false
		return painted
	}
	if y == r.Y {
		return painted
	}
	return s.openOutlineEntry(s.outlineTop + y - r.Y - 1)
}

func (s *Screen) outlineWheel(wheel tea.MouseWheelMsg) ui.EventResult {
	switch wheel.Button {
	case tea.MouseWheelUp:
		s.outlineTop = max(0, s.outlineTop-1)
	case tea.MouseWheelDown:
		s.outlineTop = max(0, min(s.outlineTop+1, len(s.info.Outline)-max(1, s.outlineRect.H-1)))
	default:
		return ui.EventResult{}
	}
	return painted
}

// paintOutline paints the panel: a heading row, then one row per entry,
// indented by depth, with the page label on the right.
func (s *Screen) paintOutline(buf *surface.CellBuffer, ox, oy int) {
	r := s.outlineRect
	if r.Empty() {
		return
	}
	bg := s.tokens.Color(ui.ColorPopupBg)
	fg, muted := s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorMuted)
	selBg, accent := s.tokens.Color(ui.ColorSelection), s.tokens.Color(ui.ColorAccent)
	ui.FillRect(buf, ox, oy, r, cell.BlankCell(bg))
	inner := r.W - 2
	if inner <= 0 {
		return
	}
	title := "Contents"
	if s.info.MoreOutline {
		title = "Contents · Reading more…"
	}
	buf.WriteString(ox+r.X+1, oy+r.Y, rendering.TruncateVisual(title, inner, "…"), accent, bg, cell.AttrBold)
	page := s.layout.currentPage(s.scrollY)
	reading := -1
	for i, e := range s.info.Outline {
		if e.Page >= 0 && e.Page <= page {
			reading = i
		}
	}
	for row := 1; row < r.H; row++ {
		i := s.outlineTop + row - 1
		if i >= len(s.info.Outline) {
			break
		}
		e := s.info.Outline[i]
		rowBg, rowFg := bg, fg
		if i == s.outlineSel {
			rowBg = selBg
			ui.FillRect(buf, ox, oy, ui.Rect{X: r.X, Y: r.Y + row, W: inner + 2, H: 1}, cell.BlankCell(rowBg))
		}
		if i == reading {
			rowFg = accent
		}
		label := ""
		if e.Page >= 0 && e.Page < len(s.info.Pages) {
			label = s.info.Pages[e.Page].Label
			if label == "" {
				label = strconv.Itoa(e.Page + 1)
			}
		}
		lw := rendering.VisibleWidth(label)
		indent := strings.Repeat("  ", min(e.Depth, 6))
		room := inner - lw - 1
		title := rendering.TruncateVisual(indent+e.Title, max(0, room), "…")
		buf.WriteString(ox+r.X+1, oy+r.Y+row, title, rowFg, rowBg, 0)
		if lw > 0 && lw < inner {
			buf.WriteString(ox+r.X+1+inner-lw, oy+r.Y+row, label, muted, rowBg, 0)
		}
	}
}
