package gitpanel

import (
	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/ui"
)

type selectionPlacement struct {
	control ui.Component
	rect    ui.Rect
}

// Place the stage pair first. Unstage gets its own line when the list is
// narrow, without moving any control when the checked state changes.
func (panel *Panel) selectionLayout(ctx ui.LayoutContext, width int) ([]selectionPlacement, int) {
	if width <= 0 {
		return nil, 0
	}
	var controls []ui.Component
	_, total := panel.list.stageSelection()
	staged := len(panel.list.groups[sectionStaged])
	if panel.allChanges {
		_, total = panel.allList.stageSelection()
		staged = panel.allList.stagedFiles
	}
	if panel.allChanges && width < 50 {
		panel.selectAll.SetLabel("All")
		panel.stageSelected.SetLabel("Stage")
		panel.unstageSelected.SetLabel("Unstage")
	} else {
		panel.selectAll.SetLabel("Select all")
		panel.stageSelected.SetLabel("Stage selected")
		panel.unstageSelected.SetLabel("Unstage selected")
	}
	if total > 0 {
		controls = append(controls, panel.selectAll, panel.stageSelected)
	}
	if staged > 0 {
		controls = append(controls, panel.unstageSelected)
	}
	positions := make([]selectionPlacement, 0, len(controls))
	x, y := 0, 0
	for _, control := range controls {
		w := control.Measure(ctx, ui.Loose(width, 1)).W
		if x+w > width {
			x, y = 0, y+1
		}
		positions = append(positions, selectionPlacement{control, ui.Rect{X: x, Y: y, W: w, H: 1}})
		x += w + 1
	}
	if len(positions) == 0 {
		return nil, 0
	}
	return positions, y + 1
}

// messageBox hosts the commit draft so every edit re-evaluates the Commit
// button, and Esc returns to the change list instead of closing the dock.
type messageBox struct {
	ui.Base
	area  *ui.TextArea
	owner *Panel
}

func (box *messageBox) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	box.SetBounds(bounds)
	box.area.Layout(ctx, ui.Rect{W: bounds.W, H: bounds.H})
}

func (box *messageBox) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	box.area.Paint(buf, originX+box.Bounds().X, originY+box.Bounds().Y, ctx)
}

func (box *messageBox) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() {
		switch evt.Key.String() {
		case "tab", "shift+tab":
			return ui.EventResult{}
		case "esc":
			if box.owner.writing {
				return ui.EventResult{Handled: true, Action: &ui.Action{ID: ActionStopGenerate}}
			}
			if box.area.Value() == "" {
				box.owner.focusID(box.owner.PreferredFocus())
				return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
			}
		}
	}
	rows := box.area.TotalVisualLines()
	result := box.area.Handle(ctx, evt)
	if box.area.TotalVisualLines() != rows {
		result.Invalidate |= ui.InvalidateLayout
	}
	box.owner.syncCommit()
	return result
}

func (box *messageBox) TextEditor() ui.TextClipboardTarget { return box.area }
func (box *messageBox) CancelPointerCapture()              { box.area.CancelPointerCapture() }
func (box *messageBox) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Commit message", Value: box.area.Value(), Description: ui.FormatShortcut(ui.CommitChord) + " commits"}
}

// selectList wraps a ui.List so keyboard movement can request a preview.
type selectList struct {
	list     *ui.List
	onMove   func() *ui.Action
	onBrowse func()
}

func (box *selectList) ID() ui.ComponentID                     { return box.list.ID() }
func (box *selectList) Bounds() ui.Rect                        { return box.list.Bounds() }
func (box *selectList) SetBounds(r ui.Rect)                    { box.list.SetBounds(r) }
func (box *selectList) Layout(ctx ui.LayoutContext, r ui.Rect) { box.list.Layout(ctx, r) }
func (box *selectList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return box.list.Measure(ctx, cs)
}
func (box *selectList) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	box.list.Paint(buf, originX, originY, ctx)
}
func (box *selectList) Semantics() ui.Semantics { return box.list.Semantics() }

func (box *selectList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := box.list.SelectedIndex()
	result := box.list.Handle(ctx, evt)
	if box.onBrowse != nil && (evt.Kind == ui.EventMouseWheel && evt.MouseWheel.Button == tea.MouseWheelDown ||
		evt.IsKey() && (evt.Key.Code == tea.KeyDown || evt.Key.Code == tea.KeyPgDown || evt.Key.Code == tea.KeyEnd)) {
		box.onBrowse()
	}
	if box.onMove != nil && box.list.SelectedIndex() != before {
		if action := box.onMove(); action != nil {
			if evt.IsKey() && evt.Key.Code == tea.KeyEnter {
				return result
			}
			if evt.Kind == ui.EventMouseClick {
				// A click both selects (preview) and activates on a second click.
				result.Action = action
				return result
			}
			result.Action = action
		}
	}
	return result
}

type historySearch struct {
	*ui.SearchField
	panel *Panel
}

func (s *historySearch) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	before := s.Value()
	if evt.IsKey() {
		switch evt.Key.String() {
		case "esc":
			if before != "" {
				s.Edit().SelectAll()
				evt = ui.KeyEvent(tea.KeyPressMsg{Code: tea.KeyBackspace})
			}
		case "down", "enter":
			s.panel.focusID(HistoryID)
			return ui.EventResult{Handled: true, Invalidate: ui.InvalidateFocus | ui.InvalidatePaint}
		}
	}
	result := s.SearchField.Handle(ctx, evt)
	if value := s.Value(); value != before {
		result.Action = &ui.Action{ID: ActionLogSearch, Payload: value}
	}
	return result
}
