package settingspages

import (
	"slices"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// scopeStrip is the choice beside a collection's search of what the
// collection lists, such as Installed or Browse. Its segments are one
// keyboard stop: Tab enters the chosen segment, Left and Right choose a
// neighbour (the ends hold), Up returns to the search and Down or Tab
// continues to the rows.
type scopeStrip struct {
	page    *WorkspaceSettingsSurface
	filters []*scopeFilter
	// choose applies the segment that the arrow keys reached.
	choose func(*scopeFilter) ui.EventResult
	// search and rows are the neighbouring keyboard stops.
	search, rows func() ui.ComponentID
}

// scopeFilter is one segment of a scopeStrip.
type scopeFilter struct {
	*ui.ToggleButton
	strip *scopeStrip
}

// add appends a segment that sends action when the person clicks it.
func (s *scopeStrip) add(id ui.ComponentID, label, action string) *scopeFilter {
	filter := &scopeFilter{ToggleButton: ui.NewToggleButton(s.page.controlID(id), label, action, s.page.tokens), strip: s}
	filter.SetSegment()
	onPage(filter)
	s.filters = append(s.filters, filter)
	for i, part := range s.filters {
		part.SetTrackPart(i == 0, i == len(s.filters)-1)
	}
	return filter
}

func (f *scopeFilter) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	s := f.strip
	if !evt.IsKey() {
		return f.ToggleButton.Handle(ctx, evt)
	}
	focus := func(id ui.ComponentID) ui.EventResult {
		s.page.focusID(id)
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
	}
	switch evt.Key.Code {
	case tea.KeyTab:
		if evt.Key.Mod.Contains(tea.ModShift) {
			return focus(s.search())
		}
		return focus(s.rows())
	case tea.KeyUp:
		return focus(s.search())
	case tea.KeyDown:
		return focus(s.rows())
	case tea.KeyLeft, tea.KeyRight:
		next := slices.Index(s.filters, f) - 1
		if evt.Key.Code == tea.KeyRight {
			next += 2
		}
		if next < 0 || next >= len(s.filters) {
			return ui.EventResult{Handled: true}
		}
		result := s.choose(s.filters[next])
		s.page.focusID(s.filters[next].ID())
		return result
	}
	return f.ToggleButton.Handle(ctx, evt)
}

// check marks one segment as the chosen one.
func (s *scopeStrip) check(chosen *scopeFilter) {
	for _, filter := range s.filters {
		filter.SetChecked(filter == chosen)
	}
}

// focus enters the strip at its chosen segment.
func (s *scopeStrip) focus() {
	for _, filter := range s.filters {
		if filter.Checked() {
			s.page.focusID(filter.ID())
			return
		}
	}
	s.page.focusID(s.filters[len(s.filters)-1].ID())
}

func (s *scopeStrip) setTokens(tokens *ui.TokenSet) {
	for _, filter := range s.filters {
		filter.SetTokens(tokens)
	}
}

// toolbarSearchMin is the narrowest search field that still shares a row with
// the segments.
const toolbarSearchMin = 28

// toolbar places the search first and the segments beside it, or below it on
// a narrow page. It returns the rows it used.
func (s *scopeStrip) toolbar(ctx ui.LayoutContext, search ui.Component, w int) int {
	total := 0
	for _, filter := range s.filters {
		filter.SetChip(true)
		total += filter.Measure(ctx, ui.Loose(w, 1)).W
	}
	row, x, searchW := 0, 0, w
	if w-total-2 >= toolbarSearchMin {
		searchW = w - total - 2
		x = searchW + 2
	} else {
		row = 1
	}
	search.Layout(ctx, ui.Rect{W: searchW, H: 1})
	for _, filter := range s.filters {
		filterW := min(max(0, w-x), filter.Measure(ctx, ui.Loose(w, 1)).W)
		filter.Layout(ctx, ui.Rect{X: x, Y: row, W: filterW, H: 1})
		x += filterW
	}
	return row + 1
}

// chips places the segments as touch controls below a phone's search. They
// share the width, as the Application and Workspace switch does.
func (s *scopeStrip) chips(ctx ui.LayoutContext, y, w int) {
	labels := make([]string, len(s.filters))
	for i, filter := range s.filters {
		labels[i] = filter.Label()
	}
	for i, at := range ui.TouchButtonRects(w, labels) {
		at.Y += y
		s.filters[i].SetChip(false)
		s.filters[i].Layout(ctx, at)
	}
}

func (s *scopeStrip) hide(ctx ui.LayoutContext) {
	for _, filter := range s.filters {
		filter.Layout(ctx, ui.Rect{})
	}
}
