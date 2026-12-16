package panelchrome

import (
	"crude/tui/ui"
)

const stripWidth = 4

// ViewerStrip owns one pane's fixed, collapsible tools. All rectangles are
// siblings in the viewer, so the same projection works inside a window,
// beside another group, and inside a notebook figure.
type ViewerStrip struct {
	divider                 *ui.SplitDivider
	more                    *pageButton
	offset, pageSize, count int
	visible                 []ui.Component
}

type pageButton struct {
	*ViewerButton
	strip *ViewerStrip
}

func (b *pageButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	result := b.ViewerButton.Handle(ctx, evt)
	if result.Handled {
		s := b.strip
		s.offset += s.pageSize
		if s.offset >= s.count {
			s.offset = 0
		}
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint | ui.InvalidateFocus}
	}
	return result
}

// Children returns only mounted controls, including the disclosure handle.
func (s *ViewerStrip) Children() []ui.Component { return s.visible }

// Layout places a single column of tools and returns the remaining content
// area. Short panes page whole actions instead of clipping the last ones.
func (s *ViewerStrip) Layout(ctx ui.LayoutContext, owner ui.ComponentID, tokens *ui.TokenSet, area ui.Rect, actions []ui.Component) ui.Rect {
	s.visible = s.visible[:0]
	if len(actions) == 0 {
		return area
	}
	if s.divider == nil {
		model := ui.NewSplitModel(ui.Horizontal)
		model.SetMinSizes(0, 1)
		model.SetFirstSize(stripWidth)
		s.divider = ui.NewSplitDivider(ui.NewID(owner, "tools-toggle"), model)
		s.divider.SetFirstOnly()
		s.more = &pageButton{NewViewerButton(ui.NewID(owner, "tools-more"), owner, "viewer.more", "More tools", "", "\uf141", "..."), s}
	}
	s.divider.SetTokens(tokens)
	s.more.SetTokens(tokens)
	rail, body := s.divider.LayoutSplit(ctx, area)
	s.visible = append(s.visible, s.divider)
	page := min(len(actions), max(1, rail.H-1))
	if len(actions) <= rail.H {
		page = len(actions)
	}
	if s.count != len(actions) || page != s.pageSize {
		s.offset = 0
	}
	s.count, s.pageSize = len(actions), page
	step := min(3, max(1, rail.H/len(actions)))
	for i, b := range actions {
		if rail.Empty() || i < s.offset || i >= s.offset+page {
			b.Layout(ctx, ui.Rect{})
			continue
		}
		b.Layout(ctx, ui.Rect{X: rail.X, Y: rail.Y + (i-s.offset)*step, W: rail.W, H: step})
		s.visible = append(s.visible, b)
	}
	if !rail.Empty() && page < len(actions) && rail.H >= 2 {
		s.more.Layout(ctx, ui.Rect{X: rail.X, Y: rail.Y + rail.H - 1, W: rail.W, H: 1})
		s.visible = append(s.visible, s.more)
	}
	return body
}
