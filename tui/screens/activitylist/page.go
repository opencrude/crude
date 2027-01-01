package activitylist

import (
	"strings"

	"crude/tui/cell"
	"crude/tui/rendering"
	"crude/tui/screens/panelchrome"
	"crude/tui/surface"
	"crude/tui/ui"
)

// Page takes the place of the list for one task, such as adding a computer: a
// title with a Back button, and controls below. Back returns to the list.
type Page struct {
	Title string
	Body  PageBody
}

// PageBody is the content of a page. Its component ID must be PageID of the
// page, so the shell knows that the sidebar owns its focus. When the keyboard
// leaves it, it sends ActionBack.
type PageBody interface {
	ui.Component
	SetTokens(*ui.TokenSet)
	// EnterFocus is the control that takes the keyboard first, or from below
	// when last is true.
	EnterFocus(last bool) ui.ComponentID
}

// PageDetail is a body with a short fact for the end of its title, such as the time
// that is left. It is empty while the body shows the fact itself.
type PageDetail interface{ HeaderDetail() string }

const pageRoot ui.ComponentID = ScreenID + "/page"

// PageID is the component ID of the body of the page with name. Controls inside
// the body use IDs below it.
func PageID(name string) ui.ComponentID { return ui.NewID(pageRoot, name) }

// InPage reports whether id is the body of a page or a control inside one.
func InPage(id ui.ComponentID) bool { return strings.HasPrefix(string(id), string(pageRoot)+"/") }

// SetPage shows page in place of the list, or the list again for nil. It
// reports whether that changes the panel.
func (s *Screen) SetPage(page *Page) bool {
	if s.page == nil && page == nil || s.page != nil && page != nil && *s.page == *page {
		return false
	}
	if page != nil && s.page == nil {
		s.back = newBackButton(s.ID(), s.tokens)
	}
	if page == nil {
		s.back = nil
	}
	// The body can have been constructed before graphics negotiation or a
	// theme switch. A hidden page was not part of the last host traversal.
	if page != nil {
		page.Body.SetTokens(s.tokens)
	}
	s.page = page
	return true
}

func newBackButton(root ui.ComponentID, tokens *ui.TokenSet) *ui.IconButton {
	back := ui.NewIconButton(ui.NewID(root, "back"), "←", "Back", ActionBack, tokens)
	back.SetInline(true)
	return back
}

// pageTop is the first row of a page's body: below its title and one line.
func (s *Screen) pageTop() int {
	if s.phone {
		return ui.PhoneTargetRows
	}
	return listTop
}

func (s *Screen) layoutPage(ctx ui.LayoutContext, r ui.Rect) {
	w, top := s.contentWidth(r), s.pageTop()
	button := s.back.Measure(ctx, ui.Loose(w, 1)).W
	at := ui.Rect{X: panelchrome.PadLeft, W: button, H: 1}
	rule := ui.Rect{Y: panelchrome.HeaderRows, W: w, H: 1}
	if s.phone {
		at.X, at.Y, rule = ui.PhoneMargin, (top-1)/2, ui.Rect{}
	}
	s.back.Layout(ctx, at)
	s.progress.Layout(ctx, rule)
	s.page.Body.Layout(ctx, ui.Rect{Y: top, W: w, H: max(0, r.H-top)})
}

func (s *Screen) paintPageTitle(buf *surface.CellBuffer, x, y int, r ui.Rect) {
	at := s.back.Bounds()
	left := at.X + at.W + 1
	end := s.contentWidth(r) - 1
	if body, ok := s.page.Body.(PageDetail); ok {
		if detail := body.HeaderDetail(); detail != "" && end-left > rendering.VisibleWidth(detail)+8 {
			end -= rendering.VisibleWidth(detail)
			buf.WriteString(x+end, y+at.Y, detail, s.tokens.Color(ui.ColorMuted), s.tokens.Color(ui.ColorBg), 0)
			end -= 2
		}
	}
	title := rendering.TruncateVisual(s.page.Title, max(0, end-left), "…")
	buf.WriteString(x+left, y+at.Y, title, s.tokens.Color(ui.ColorFg), s.tokens.Color(ui.ColorBg), cell.AttrBold)
}
