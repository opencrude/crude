package problems

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/rendering"
	"crude/tui/ui"
)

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

func (s *Screen) statusControls() [2]*statusLinkControl {
	return [2]*statusLinkControl{s.refresh, s.link}
}

func (s *Screen) stepFocus(from ui.ComponentID, backward bool) ui.EventResult {
	ids := [4]ui.ComponentID{ListID, FilterID}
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
	case statusAction:
		next := s.model.Status.Action
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Action: next} }}
	case actionFirstResult:
		return s.focusID(ListID)
	case RefreshAction:
		return ui.EventResult{Handled: true, Cmd: func() tea.Msg { return ActionMsg{Action: RefreshAction} }}
	}
	return ui.EventResult{}
}

// wrapStatusAction puts the repair action on its own row when it cannot fit
// beside the filter, counts, dock controls and any Refresh action.
func (s *Screen) wrapStatusAction() bool {
	r := s.Bounds()
	status := s.model.Status
	if r.H < 4 || r.W <= 0 || status.Action == "" || status.ActionLabel == "" {
		return false
	}
	left, right := s.headerSpan(r.W)
	reserve := 0
	if s.model.Refresh {
		reserve = rendering.VisibleWidth(refreshLabel) + 2
	}
	return right-rendering.VisibleWidth(status.ActionLabel)-reserve < left+6
}

// layoutActions keeps controls on the header or a wrapped action row. The
// context menu has every action even when the panel is too short to wrap.
func (s *Screen) layoutActions(ctx ui.LayoutContext) {
	for _, link := range s.statusControls() {
		link.Layout(ctx, ui.Rect{})
	}
	r := s.Bounds()
	if r.H < 1 {
		return
	}
	left, right := s.headerSpan(r.W)
	minLeft := left + 6 // keep room for a severity count and a gap
	refreshWidth := 0
	if s.model.Refresh {
		refreshWidth = rendering.VisibleWidth(refreshLabel) + 2
	}
	put := func(label string, link *statusLinkControl, reserve int) {
		width := rendering.VisibleWidth(label)
		if width == 0 || right-width-reserve < minLeft {
			return
		}
		right -= width
		link.SetLabel(label)
		link.Layout(ctx, ui.Rect{X: right, W: width, H: 1})
		right -= 2
	}
	if status := s.model.Status; status.Action != "" {
		if s.wrapStatusAction() {
			label := rendering.TruncateVisual(status.ActionLabel, r.W, "…")
			s.link.SetLabel(label)
			s.link.Layout(ctx, ui.Rect{Y: 1, W: rendering.VisibleWidth(label), H: 1})
		} else {
			put(status.ActionLabel, s.link, refreshWidth)
		}
	}
	if s.model.Refresh {
		put(refreshLabel, s.refresh, 0)
	}
}
