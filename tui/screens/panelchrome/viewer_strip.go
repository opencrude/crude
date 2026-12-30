package panelchrome

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

const stripWidth = 4

// MoreTools opens the hidden actions of the originating pane.
const MoreTools = "viewer.more"

// ViewerTool is a native strip button, optionally wrapped by its viewer to
// keep document shortcuts active while the button has focus.
type ViewerTool interface {
	ui.Component
	SetTokens(*ui.TokenSet)
	SetSelected(bool)
	viewerButtonBase() *ViewerButton
}

// ViewerStrip owns one pane's fixed, collapsible tools. All rectangles are
// siblings in the viewer, including inside a window or notebook figure.
type ViewerStrip struct {
	divider *ui.SplitDivider
	more    *overflowButton
	visible []ui.Component
	hidden  []*ViewerButton
	// inBar is true on a phone: the strip shows no rail, and every tool is
	// in the Tools sheet the app bar opens (InAppBar).
	inBar bool
}

type overflowButton struct {
	*ViewerButton
	strip *ViewerStrip
}

type toolChoice struct {
	button *ViewerButton
	name   string
}

func (b *overflowButton) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if choice, ok := evt.Custom.(toolChoice); ok {
		// A click in an old menu must not run a replacement tool or an
		// action whose meaning changed while the menu was open.
		for _, current := range b.strip.hidden {
			if current == choice.button && current.name == choice.name {
				result, err := current.HandleControl(ctx, ui.ControlOperation{Verb: "activate"})
				if err == nil {
					return result
				}
				break
			}
		}
		return ui.EventResult{Handled: true}
	}
	if evt.IsKey() && evt.Key.Code == tea.KeyTab {
		return b.strip.Tab(b.ID(), evt.Key.Mod.Contains(tea.ModShift))
	}
	return b.bind(b.ViewerButton.Handle(ctx, evt))
}

func (b *overflowButton) HandleControl(ctx ui.EventContext, op ui.ControlOperation) (ui.EventResult, error) {
	r, err := b.ViewerButton.HandleControl(ctx, op)
	return b.bind(r), err
}

func (b *overflowButton) bind(r ui.EventResult) ui.EventResult {
	if r.Action != nil {
		r.Action.Payload = b.strip
	}
	return r
}

// Menu uses the same button names, shortcuts, state and activation route as
// the rail. The shell supplies the menu host and handles any outgoing action.
func (s *ViewerStrip) Menu(host *ui.Host, finish func(ui.EventResult)) (ui.ComponentID, *ui.ContextMenuState) {
	b := s.more
	if b == nil || host == nil || host.Component(b.ID()) != b || len(s.hidden) == 0 {
		return ui.RootID, nil
	}
	var sections []ui.ContextMenuSection
	at := make(map[int]int, len(s.hidden)) // the section of each group
	for _, tool := range s.hidden {
		group := 0
		if s.inBar {
			group = tool.group
		}
		if group == MouseOnly {
			continue
		}
		if _, ok := at[group]; !ok {
			at[group] = len(sections)
			sections = append(sections, ui.ContextMenuSection{})
		}
		sem := tool.Semantics()
		choice := toolChoice{tool, tool.name}
		mark := ""
		if tool.inkCell {
			mark = tool.glyph
		}
		section := &sections[at[group]]
		section.Items = append(section.Items, ui.ContextMenuItem{ID: string(tool.ID()), Label: tool.name, Detail: tool.shortcut, Mark: mark, Disabled: sem.Disabled, Checked: sem.Selected, Action: func() {
			host.Layout()
			if host.Component(b.ID()) == b && (s.inBar || !b.Bounds().Empty()) {
				host.Focus(b.owner)
				finish(host.Deliver(b.ID(), choice))
			}
		}})
	}
	title := "More tools"
	if s.inBar {
		title = "Tools"
	}
	return b.ID(), &ui.ContextMenuState{Title: title, CheckRight: true, Sections: sections}
}

// InAppBar reports whether the strip's tools are in the phone app bar's
// Tools sheet (Menu) instead of a rail beside the document.
func (s *ViewerStrip) InAppBar() bool { return s.inBar && len(s.hidden) > 0 }

// Children returns only mounted controls, including the disclosure handle.
func (s *ViewerStrip) Children() []ui.Component { return s.visible }

// NextFocus walks only actual mounted targets. At either end, go back to the reader.
func (s *ViewerStrip) NextFocus(current, reader ui.ComponentID, backward bool) ui.ComponentID {
	i, step := 0, 1
	if backward {
		i, step = len(s.visible), -1
	}
	for j, b := range s.visible {
		if b.ID() == current {
			i = j
			break
		}
	}
	if i += step; i > 0 && i < len(s.visible) {
		return s.visible[i].ID()
	}
	return reader
}

// Tab preserves the owning viewer's key bindings through a short rail.
func (s *ViewerStrip) Tab(current ui.ComponentID, backward bool) ui.EventResult {
	if len(s.visible) < 2 {
		return ui.EventResult{}
	}
	next := s.NextFocus(current, s.more.owner, backward)
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: next}, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
}

// Layout keeps the document width stable. The tools have the distance of the
// navigation rail in every viewer, and More stays at the foot of the strip,
// even in a one-row viewport. A phone gives the document the whole width: its
// app bar opens every tool as a sheet, with the same names, states and route
// (InAppBar).
func (s *ViewerStrip) Layout(ctx ui.LayoutContext, owner ui.ComponentID, tokens *ui.TokenSet, area ui.Rect, actions []ViewerTool) ui.Rect {
	s.visible = s.visible[:0]
	s.hidden = s.hidden[:0]
	if len(actions) == 0 {
		return area
	}
	if s.divider == nil {
		model := ui.NewSplitModel(ui.Horizontal)
		model.SetMinSizes(0, 1)
		model.SetFirstSize(stripWidth)
		s.divider = ui.NewSplitDivider(ui.NewID(owner, "tools-toggle"), model)
		s.divider.SetFirstOnly()
		s.more = &overflowButton{NewViewerButton(ui.NewID(owner, "tools-more"), owner, MoreTools, "More tools", "", "\uf141", "..."), s}
	}
	s.divider.SetTokens(tokens)
	s.more.SetTokens(tokens)
	if s.inBar = ctx.Phone(); s.inBar {
		s.divider.Layout(ctx, ui.Rect{})
		for _, b := range actions {
			b.Layout(ctx, ui.Rect{})
			s.hidden = append(s.hidden, b.viewerButtonBase())
		}
		// More stays mounted without a cell: the sheet delivers the chosen
		// tool through it.
		s.more.Layout(ctx, ui.Rect{})
		s.visible = append(s.visible, s.more)
		return area
	}
	rail, body := s.divider.LayoutSplit(ctx, area)
	s.visible = append(s.visible, s.divider)
	const step = ui.RailStride
	slots := rail.H / step
	if slots < len(actions) {
		slots = max(0, slots-1)
	}
	for i, b := range actions {
		if rail.Empty() || i >= slots {
			b.Layout(ctx, ui.Rect{})
			if !rail.Empty() {
				s.hidden = append(s.hidden, b.viewerButtonBase())
			}
			continue
		}
		b.Layout(ctx, ui.Rect{X: rail.X, Y: rail.Y + i*step, W: rail.W, H: step})
		s.visible = append(s.visible, b)
	}
	more := ui.Rect{}
	if len(s.hidden) > 0 {
		h := min(step, rail.H)
		more = ui.Rect{X: rail.X, Y: rail.Y + rail.H - h, W: rail.W, H: h}
		s.visible = append(s.visible, s.more)
	}
	s.more.Layout(ctx, more)
	return body
}
