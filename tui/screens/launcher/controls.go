package launcher

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

// searchWrapper is the search of the workspaces on both pages, each in its own
// style.
type searchWrapper struct {
	ui.Base
	owner *Screen
	field *ui.FilterField
}

func (s *searchWrapper) SetTokens(tokens *ui.TokenSet) {
	s.field.SetTokens(tokens)
	s.style()
}

// style gives the field the look of the page that shows it: a row of the
// desktop page, and the inset of the touch rows below it on a phone.
func (s *searchWrapper) style() {
	if s.owner.phone {
		s.field.SetBackgroundColor(ui.FilterSurface(s.owner.tokens))
		s.field.SetInset(RowInset)
		return
	}
	s.field.SetInset(0)
}

func (s *searchWrapper) TextEditor() ui.TextClipboardTarget { return s.field.TextEditor() }
func (s *searchWrapper) Layout(ctx ui.LayoutContext, r ui.Rect) {
	s.SetBounds(r)
	s.field.Layout(ctx, ui.Rect{W: r.W, H: r.H})
}
func (s *searchWrapper) Paint(buf *surface.CellBuffer, ox, oy int, ctx ui.PaintContext) {
	s.field.Paint(buf, ox+s.Bounds().X, oy+s.Bounds().Y, ctx)
}
func (s *searchWrapper) Semantics() ui.Semantics { return s.field.Semantics() }

// Handle keeps the words in the field while the arrows move in the rows below
// it.
func (s *searchWrapper) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	page := s.owner
	if evt.Kind == ui.EventMouseWheel {
		return page.list.rows.Handle(ui.EventContext{}, evt)
	}
	if evt.Kind == ui.EventMouseClick && evt.MouseClick.Button == tea.MouseLeft {
		page.activateFilter()
	}
	if evt.IsKey() {
		if evt.Key.Code == tea.KeyEsc {
			if _, selected := s.field.TextEditor().TextSelection(); selected {
				s.field.TextEditor().ClearTextSelection()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
			}
		}
		switch evt.Key.Code {
		case tea.KeyEsc, tea.KeyTab:
			return ui.EventResult{} // the page's own keys
		case tea.KeyUp, tea.KeyDown, tea.KeyPgUp, tea.KeyPgDown:
			return page.list.rows.Handle(ctx, evt)
		case tea.KeyEnter:
			return page.activateWorkspace()
		case tea.KeyBackspace:
			if s.field.Value() == "" {
				page.deactivateFilter()
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidateFocus}
			}
		}
	}
	before := s.field.Value()
	res := s.field.Handle(ctx, evt)
	if before != s.field.Value() {
		page.filterOn = true
		page.applyFilter()
		res.Invalidate |= ui.InvalidateLayout | ui.InvalidatePaint
	}
	return res
}
