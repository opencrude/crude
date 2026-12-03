package problems

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/ui"
)

type statusInk struct {
	x, row int
	text   string
	role   ui.SemanticColor
}

// statusLinkControl adds panel-specific traversal, not another activation,
// hit-test, or paint path.
type statusLinkControl struct {
	*ui.ActionLink
	screen *Screen
}

func (s *Screen) newStatusLink(id ui.ComponentID, label, action string) *statusLinkControl {
	link := ui.NewActionLink(id, label, action)
	link.SetInline(true)
	link.SetVariant(ui.VariantSecondary)
	return &statusLinkControl{ActionLink: link, screen: s}
}

func (l *statusLinkControl) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		return l.screen.stepFocus(l.ID(), evt.Key.Mod.Contains(tea.ModShift))
	}
	return l.ActionLink.Handle(ctx, evt)
}

func (s *Screen) statusControls() [3]*statusLinkControl {
	return [3]*statusLinkControl{s.more, s.refresh, s.link}
}

func (s *Screen) stepFocus(from ui.ComponentID, backward bool) ui.EventResult {
	ids := [5]ui.ComponentID{ListID, FilterID}
	n := 2
	for _, link := range s.statusControls() {
		if !link.Bounds().Empty() {
			ids[n] = link.ID()
			n++
		}
	}
	for i, id := range ids[:n] {
		if id == from {
			step := 1
			if backward {
				step = n - 1
			}
			return s.focusID(ids[(i+step)%n])
		}
	}
	return s.focusID(ListID)
}

// HandleAction consumes the exact action emitted by a mounted status link.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case moreAction:
		s.progressOffset = s.progressNext
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
	case statusAction:
		next := s.model.Status.Action
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Action: next} }}
	case RefreshAction:
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Action: RefreshAction} }}
	}
	return ui.EventResult{}
}

// layoutStatus reserves space for status actions before fitting the text.
// The parent paints prose and separators; the Host owns the mounted links.
func (s *Screen) layoutStatus(ctx ui.LayoutContext) {
	s.statusText = s.statusText[:0]
	for _, link := range s.statusControls() {
		link.Layout(ctx, ui.Rect{})
	}
	r := s.Bounds()
	left, right := s.headerSpan(r.W)
	row := 0
	if s.band {
		list := s.list.Bounds()
		left, right, row = list.X, list.X+list.W, list.Y
	}
	if right <= left || row >= r.H {
		return
	}
	x := max(left, right-s.statusWidth())
	if s.band {
		x = left
	}
	putText := func(text string, role ui.SemanticColor) {
		if row < r.H && x < right && text != "" {
			text = rendering.TruncateVisual(text, right-x, "…")
			s.statusText = append(s.statusText, statusInk{x, row, text, role})
			x += rendering.VisibleWidth(text)
		}
	}
	putLink := func(label string, link *statusLinkControl, reserve int) {
		width := min(rendering.VisibleWidth(label), right-x-reserve)
		if width > 0 && row < r.H {
			link.SetLabel(label)
			link.Layout(ctx, ui.Rect{X: x, Y: row, W: width, H: 1})
			x += width
		}
	}
	links := s.statusLinks()
	role := ui.ColorMuted
	if s.model.Status.Attention {
		role = ui.ColorWarning
	}
	if text := s.model.Status.Text; text != "" {
		budget := max(0, right-x-linksWidth(links))
		if len(links) != 0 {
			budget = max(0, budget-3)
		}
		more := ""
		if len(s.model.Status.Progress) > 0 {
			if s.list.top == 2 {
				budget = right - left
			}
			text, more, s.progressNext = s.progressPage(budget)
		} else {
			text = rendering.TruncateVisual(text, budget, "…")
		}
		start := x
		putText(text, role)
		if more != "" {
			if x > start {
				x++
			}
			putLink(more, s.more, 0)
		}
		if s.list.top == 2 {
			x = left
			row++
		} else if x > start && len(links) != 0 {
			putText(" · ", ui.ColorMuted)
		}
	}
	for i, link := range links {
		if i > 0 {
			putText(" · ", ui.ColorMuted)
		}
		// If there is not room for both full labels, share the space instead
		// of making the second command unreachable.
		reserve := 0
		if i+1 < len(links) {
			remaining := right - x
			reserve = min(linksWidth(links[i+1:])+3, max(0, (remaining+3)/2))
		}
		putLink(link.label, link.control, reserve)
	}
}
