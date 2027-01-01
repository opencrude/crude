package gitpanel

import (
	"fmt"

	tea "charm.land/bubbletea/v2"

	"crude/tui/cell"
	"crude/tui/surface"
	"crude/tui/ui"
)

type selectionPlacement struct {
	control ui.Component
	rect    ui.Rect
}

// selectionLayout places what acts on the list in the row above it: Select
// all, Stage, Unstage for the checked files, and Review all at the end. Stage
// takes the checked files, or every one while nothing is checked. Stage and
// Unstage show only while they can act. The row is there with or without them,
// so a check never moves the list.
func (panel *Panel) selectionLayout(ctx ui.LayoutContext, width int) ([]selectionPlacement, int) {
	if width <= 0 {
		return nil, 0
	}
	checked, total := panel.list.stageSelection()
	staged, checkedStaged := len(panel.list.groups[sectionStaged]), len(panel.list.checked[sectionStaged])
	if panel.allChanges {
		checked, total = panel.allList.stageSelection()
		staged, checkedStaged = panel.allList.stagedFiles, panel.allList.checkedIndex
	}
	if ctx.Phone() {
		return panel.phoneSelectionLayout(width, total, staged, checkedStaged)
	}
	if total+staged == 0 {
		return nil, 0
	}
	panel.stageSelected.SetVariant(ui.VariantSecondary)
	var controls []ui.Component
	if total > 0 {
		panel.selectAll.SetLabel("Select all")
		controls = append(controls, panel.selectAll)
	}
	review := 0
	if !panel.allChanges {
		review = panel.reviewAll.Measure(ctx, ui.Loose(width, 1)).W
	}
	if n, _ := panel.stageChoice(); n > 0 {
		panel.stageSelected.SetLabel(panel.stageLabel())
		// Without checks, Review all keeps its place in a narrow row.
		used := panel.selectAll.Measure(ctx, ui.Loose(width, 1)).W + 1 + panel.stageSelected.Measure(ctx, ui.Loose(width, 1)).W + 1
		if checked > 0 || used+review <= width {
			controls = append(controls, panel.stageSelected)
		}
	}
	if checkedStaged > 0 {
		panel.unstageSelected.SetLabel(fmt.Sprintf("Unstage %d", checkedStaged))
		controls = append(controls, panel.unstageSelected)
	}
	positions := make([]selectionPlacement, 0, len(controls)+1)
	// The gap of every row of buttons, while it pushes nothing out of the row.
	gap, needed := panel.tokens.ButtonGap(), review
	for _, control := range controls {
		needed += control.Measure(ctx, ui.Loose(width, 1)).W + gap
	}
	if needed > width {
		gap = 1
	}
	x := 0
	for _, control := range controls {
		w := control.Measure(ctx, ui.Loose(width, 1)).W
		if x+w > width {
			break
		}
		positions = append(positions, selectionPlacement{control, ui.Rect{X: x, W: w, H: 1}})
		x += w + gap
	}
	// Review reads the open repository only.
	if review > 0 && x+review <= width {
		positions = append(positions, selectionPlacement{panel.reviewAll, ui.Rect{X: width - review, W: review, H: 1}})
	}
	return positions, 1
}

// allStaged reports that every change of the open repository is staged and none
// is checked: the toolbar then has nothing to choose.
func (panel *Panel) allStaged() bool {
	groups := &panel.list.groups
	return !panel.allChanges && !panel.list.anyChecked() && len(groups[sectionStaged]) > 0 &&
		len(groups[sectionChanges])+len(groups[sectionUntracked])+len(groups[sectionConflicts]) == 0
}

// phoneSelectionLayout places the selection actions for a finger. They
// show only while files are checked, as the actions of a phone list in
// selection mode do: Select all, then Stage and Unstage for the checked
// files, as touch buttons with a blank row below them.
func (panel *Panel) phoneSelectionLayout(width, total, staged, checkedStaged int) ([]selectionPlacement, int) {
	if !panel.AnyChecked() {
		return nil, 0
	}
	panel.selectAll.SetLabel("Select all")
	panel.stageSelected.SetLabel(panel.stageLabel())
	panel.stageSelected.SetVariant(ui.VariantPrimary)
	unstage := "Unstage"
	if checkedStaged > 0 {
		unstage = fmt.Sprintf("Unstage %d", checkedStaged)
	}
	panel.unstageSelected.SetLabel(unstage)
	var controls []ui.Component
	var labels []string
	if total > 0 {
		controls = append(controls, panel.selectAll, panel.stageSelected)
		labels = append(labels, "Select all", panel.stageLabel())
	}
	if checkedStaged > 0 || !panel.allChanges && staged > 0 {
		controls = append(controls, panel.unstageSelected)
		labels = append(labels, unstage)
	}
	rects := ui.TouchButtonRects(width, labels)
	positions := make([]selectionPlacement, len(controls))
	for i, control := range controls {
		positions[i] = selectionPlacement{control, rects[i]}
	}
	if len(positions) == 0 {
		return nil, 0
	}
	return positions, ui.TouchButtonsHeight(width, labels) + 1
}

// messageBox hosts the commit draft so every edit re-evaluates the Commit
// button, and Esc returns to the change list instead of closing the dock.
type messageBox struct {
	ui.Base
	area  *ui.TextArea
	owner *Panel
	// field draws the box as a rounded phone text field around the text
	// (Layout sets it when the box is taller than its text).
	field bool
	// roomy is the tall box beside the files, with a quiet fill.
	roomy bool
	// pad is the blank column at each side of the text, for the round ends.
	pad int
}

// phoneFieldPad is the room around the text of a phone commit field: two
// columns on each side and a row above and below.
const phoneFieldPadX, phoneFieldPadY = 2, 1

func (box *messageBox) Layout(ctx ui.LayoutContext, bounds ui.Rect) {
	box.SetBounds(bounds)
	box.field = ctx.Touch && bounds.H >= 3 && bounds.W > 2*phoneFieldPadX
	if box.field {
		box.area.Layout(ctx, ui.Rect{X: phoneFieldPadX, Y: phoneFieldPadY, W: bounds.W - 2*phoneFieldPadX, H: bounds.H - 2*phoneFieldPadY})
		return
	}
	pad := 0
	if !ctx.Touch && bounds.W > 2 {
		pad = 1
	}
	box.pad = pad
	if tokens := box.owner.tokens; tokens != nil {
		box.area.SetBackgroundColor(box.fill(tokens))
	}
	box.area.Layout(ctx, ui.Rect{X: pad, W: bounds.W - 2*pad, H: bounds.H})
}

// fill is weaker for the tall box, which would weigh more than the files.
func (box *messageBox) fill(tokens *ui.TokenSet) cell.Color {
	fill := tokens.Color(ui.ColorPopupSubtleBg)
	if box.roomy {
		return tokens.Color(ui.ColorBg).Blend(fill, 0.5)
	}
	return fill
}

func (box *messageBox) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	if box.field && box.owner.tokens != nil {
		tokens := box.owner.tokens
		ui.PaintRoundedRect(buf, originX, originY, box.Bounds(), tokens.Color(ui.ColorPopupSubtleBg), tokens.Color(ui.ColorBg), tokens)
	}
	if tokens := box.owner.tokens; box.pad > 0 && tokens != nil {
		r := box.Bounds()
		r.X, r.Y = originX+r.X, originY+r.Y
		if r.H == 1 && tokens.Chips() {
			ui.PaintPlace(buf, r, box.fill(tokens), tokens.Color(ui.ColorBg), tokens)
		} else {
			ui.PaintTextBox(buf, r, box.fill(tokens), tokens)
		}
	}
	box.area.Paint(buf, originX+box.Bounds().X, originY+box.Bounds().Y, ctx)
}

// RoundBoxes implements ui.RoundBoxer: the tall box has round corners.
func (box *messageBox) RoundBoxes() []ui.Rect {
	if r := box.Bounds(); box.pad > 0 && r.H > 1 && box.owner.tokens.Chips() {
		return []ui.Rect{{W: r.W, H: r.H}}
	}
	return nil
}

func (box *messageBox) WheelTarget() ui.ComponentID {
	if box.owner.formScroll.MaxOffset() > 0 {
		return box.owner.ID()
	}
	return box.ID()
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
	box.owner.syncMessage()
	return result
}

func (box *messageBox) TextEditor() ui.TextClipboardTarget { return box.area }
func (box *messageBox) CancelPointerCapture()              { box.area.CancelPointerCapture() }
func (box *messageBox) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleTextInput, Label: "Commit message", Value: box.area.Value(), Description: ui.FormatShortcut(ui.CommitChord) + " commits"}
}

// selectList keeps paging and branch selection with the shared list.
type selectList struct {
	list        *ui.List
	onMove      func() *ui.Action
	onBrowse    func()
	onKey       func(tea.KeyPressMsg) bool // keys that the list itself does not have
	singleClick bool                       // activate on a single click even with a mouse
}

func (box *selectList) ID() ui.ComponentID  { return box.list.ID() }
func (box *selectList) Bounds() ui.Rect     { return box.list.Bounds() }
func (box *selectList) SetBounds(r ui.Rect) { box.list.SetBounds(r) }
func (box *selectList) Layout(ctx ui.LayoutContext, r ui.Rect) {
	box.list.SetActivateOnClick(box.singleClick || ctx.Phone())
	box.list.Layout(ctx, r)
}
func (box *selectList) Measure(ctx ui.LayoutContext, cs ui.Constraints) ui.Size {
	return box.list.Measure(ctx, cs)
}
func (box *selectList) Paint(buf *surface.CellBuffer, originX, originY int, ctx ui.PaintContext) {
	box.list.Paint(buf, originX, originY, ctx)
}
func (box *selectList) Semantics() ui.Semantics { return box.list.Semantics() }

func (box *selectList) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	if evt.IsKey() && box.onKey != nil && box.onKey(evt.Key) {
		return ui.EventResult{Handled: true, Invalidate: ui.InvalidatePaint}
	}
	before := box.list.SelectedIndex()
	result := box.list.Handle(ctx, evt)
	if box.onBrowse != nil && (evt.Kind == ui.EventMouseWheel && evt.MouseWheel.Button == tea.MouseWheelDown ||
		evt.IsKey() && (evt.Key.Code == tea.KeyDown || evt.Key.Code == tea.KeyPgDown || evt.Key.Code == tea.KeyEnd)) {
		box.onBrowse()
	}
	if box.onMove != nil && result.Action == nil && box.list.SelectedIndex() != before {
		result.Action = box.onMove()
	}
	return result
}

type historySearch struct {
	*ui.SearchField
	panel *Panel
}

func (*historySearch) WheelTarget() ui.ComponentID { return ScreenID }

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
