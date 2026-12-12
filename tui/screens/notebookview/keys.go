package notebookview

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
	"crude/tui/screens/sceneview"
	"crude/tui/ui"
	"crude/workspace/kernelruntime"
)

// doubleClick is the longest time between the two clicks of a double click.
const doubleClick = 400 * time.Millisecond

// wheelStep is the rows of one wheel notch.
const wheelStep = 3

// Apply takes a worker result of this screen: kernel answers and events,
// pictures, 3D figures and their frames. Results of an older attachment, an
// older kernel generation or a closed screen are dropped. It reports false
// only for messages of other screens.
func (s *Screen) Apply(msg tea.Msg) bool {
	if frame, ok := msg.(sceneview.FrameMsg); ok {
		if !strings.HasPrefix(string(frame.ID), string(s.ID())+"/") {
			return false
		}
		if !s.closed {
			s.applyFrame(frame)
		}
		return true
	}
	id, epoch, ok := messageOwner(msg)
	if !ok || id != s.ID() {
		return false
	}
	if s.closed {
		return true
	}
	switch m := msg.(type) {
	case flushMsg:
		s.applyFlush(m)
		return true
	case pictureMsg:
		s.applyPicture(m)
		return true
	case plotlyMsg:
		s.applyPlotly(m)
		return true
	case htmlMsg:
		s.applyHTML(m)
		return true
	}
	if epoch != s.k.epoch {
		return true
	}
	switch m := msg.(type) {
	case discoverMsg:
		s.applyDiscover(m)
	case startMsg:
		s.applyStart(m)
	case eventsMsg:
		s.applyEvents(m)
	case executeMsg:
		s.applyExecute(m)
	case rebuildMsg:
		s.applyRebuild(m)
	case controlMsg:
		s.applyControl(m)
		s.afterControl(m)
	case answerMsg:
		s.applyAnswer(m)
	case completeMsg:
		s.applyComplete(m)
	}
	s.dirty = true
	return true
}

// messageOwner returns the screen and attachment epoch of a worker result.
func messageOwner(msg tea.Msg) (ui.ComponentID, uint64, bool) {
	switch m := msg.(type) {
	case discoverMsg:
		return m.id, m.epoch, true
	case startMsg:
		return m.id, m.epoch, true
	case eventsMsg:
		return m.id, m.epoch, true
	case executeMsg:
		return m.id, m.epoch, true
	case rebuildMsg:
		return m.id, m.epoch, true
	case controlMsg:
		return m.id, m.epoch, true
	case answerMsg:
		return m.id, m.epoch, true
	case completeMsg:
		return m.id, m.epoch, true
	case flushMsg:
		return m.id, 0, true
	case pictureMsg:
		return m.id, 0, true
	case plotlyMsg:
		return m.id, 0, true
	case htmlMsg:
		return m.id, 0, true
	}
	return "", 0, false
}

// NeedsFrame reports that a running cell shows its activity mark.
func (s *Screen) NeedsFrame() bool {
	for _, run := range s.runs {
		if run.state == kernelruntime.RunRunning {
			return true
		}
	}
	return false
}

// CancelPointerCapture forgets a pending double click.
func (s *Screen) CancelPointerCapture() { s.lastClickCell = "" }

// Semantics describes the notebook and its keys.
func (s *Screen) Semantics() ui.Semantics {
	return ui.Semantics{Role: ui.RoleGroup, Label: "Notebook", Value: s.status,
		Description: "Up and Down select a cell. Enter edits it and Esc stops editing. " +
			ui.FormatShortcut(ui.RunCellChord) + " runs the cell. " +
			"A and B add a cell above or below. D D deletes the cell and Z puts it back. " +
			"M, Y and R make a Markdown, code or raw cell. I I interrupts and 0 0 restarts the kernel. " +
			"L shows line numbers, Shift+H hides the cell input and P opens the list of commands."}
}

// wheel scrolls the cells.
func (s *Screen) wheel(m tea.MouseWheelMsg) ui.EventResult {
	switch m.Button {
	case tea.MouseWheelUp:
		s.scrollBy(-wheelStep)
	case tea.MouseWheelDown:
		s.scrollBy(wheelStep)
	default:
		return ui.EventResult{}
	}
	return layoutResult()
}

// Handle runs the keys of command mode and the pointer on the cells.
func (s *Screen) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	switch evt.Kind {
	case ui.EventKey:
		return s.handleKey(ctx, evt.Key)
	case ui.EventMouseWheel:
		if !s.body.Contains(ctx.LocalX, ctx.LocalY) {
			return ui.EventResult{}
		}
		return s.wheel(evt.MouseWheel)
	case ui.EventMouseClick:
		if evt.MouseClick.Button != tea.MouseLeft || !s.body.Contains(ctx.LocalX, ctx.LocalY) {
			return ui.EventResult{}
		}
		return s.click(ctx.LocalX, ctx.LocalY)
	}
	return ui.EventResult{}
}

// click selects the cell under the pointer. A second click, or a click on
// the source of the selected cell, edits it.
func (s *Screen) click(x, y int) ui.EventResult {
	s.closeChooser()
	s.closeCommands()
	for _, vc := range s.visible {
		row := y - s.body.Y - vc.y
		if row < 0 || row >= len(vc.render.rows) {
			continue
		}
		c := s.nb.Cells[vc.index]
		key := c.Key()
		if action := s.linkAt(vc, row, x); action != nil && (s.mode != editMode || key != s.editKey) {
			s.selected = key
			s.dirty = true
			return ui.EventResult{Handled: true, Action: action}
		}
		now := s.now()
		double := key == s.lastClickCell && now.Sub(s.lastClickAt) <= doubleClick
		wasSelected := key == s.selected
		s.lastClickCell, s.lastClickAt = key, now
		if s.mode == editMode && key != s.editKey {
			s.leaveEdit()
		}
		s.selected = key
		s.pending = ""
		s.dirty = true
		inSource := row < vc.render.srcRows && x >= s.contentX
		if c.Type == nbformat.CellMarkdown && vc.render.srcRows == 0 {
			inSource = false
		}
		if double || (wasSelected && inSource && c.Type == nbformat.CellCode) {
			return s.enterEdit(&clickPoint{x: x, y: y})
		}
		return focusResult(s.ID())
	}
	if s.mode == editMode {
		s.leaveEdit()
	}
	return focusResult(s.ID())
}

// handleKey runs a key of command mode. Keys of a two-key command (D D,
// I I, 0 0) wait for the second key.
func (s *Screen) handleKey(ctx ui.EventContext, key tea.KeyPressMsg) ui.EventResult {
	k := key.String()
	if s.chooserOpen || s.commandsOpen {
		if k == "esc" {
			s.closeChooser()
			s.closeCommands()
			return focusResult(s.ID())
		}
		return ui.EventResult{Handled: true}
	}
	if s.mode == editMode {
		// A key that the editor did not take.
		return ui.EventResult{}
	}
	if s.confirm {
		s.confirm = false
		s.dirty = true
		if k == "enter" || k == "y" {
			s.confirmed()
		}
		s.confirmRunAll = false
		return layoutResult()
	}
	if s.input != nil && s.childMounted(s.field) && k != "esc" && !strings.HasPrefix(k, "ctrl+") &&
		!strings.HasPrefix(k, "alt+") {
		// A stdin prompt waits: typing goes to it.
		result := s.field.Handle(ctx, ui.KeyEvent(key))
		if result.Action != nil && result.Action.ID == inputSubmitAction {
			return s.HandleAction(ctx, *result.Action)
		}
		if result.Handled {
			return focusResult(s.field.ID())
		}
	}
	if s.nb == nil {
		return ui.EventResult{}
	}
	pending := s.pending
	s.pending = ""
	if pending != "" {
		s.dirty = true
		if k == pending {
			switch k {
			case "d":
				s.deleteSelected()
			case "i":
				if s.kernel.id == "" {
					s.setMessage("No kernel is running.", false)
				} else {
					s.control(controlInterrupt)
				}
			case "0":
				return s.askRestart()
			}
			return layoutResult()
		}
	}
	if ui.IsRunCellChord(key) {
		return s.runSelected(true, false)
	}
	switch k {
	case "up", "k":
		return s.moveSelection(-1)
	case "down", "j":
		return s.moveSelection(1)
	case "home", "g":
		return s.selectIndex(0)
	case "end", "G":
		return s.selectIndex(len(s.nb.Cells) - 1)
	case "pgup":
		s.scrollBy(-max(1, s.body.H-2))
		return layoutResult()
	case "pgdown":
		s.scrollBy(max(1, s.body.H-2))
		return layoutResult()
	case "enter":
		return s.enterEdit(nil)
	case "a":
		_, i := s.selectedCell()
		s.insertCell(max(0, i), nbformat.CellCode)
		return layoutResult()
	case "b":
		_, i := s.selectedCell()
		s.insertCell(i+1, nbformat.CellCode)
		return layoutResult()
	case "d", "i", "0":
		s.pending = k
		return ui.EventResult{Handled: true}
	case "z":
		if !s.undoDelete() {
			s.setMessage("No deleted cell to put back.", false)
		}
		return layoutResult()
	case "x":
		src, ok := s.copySelected()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		s.deleteSelected()
		result := layoutResult()
		result.Cmd = ctx.CopyText(src)
		return result
	case "c", "ctrl+c":
		src, ok := s.copySelected()
		if !ok {
			return ui.EventResult{Handled: true}
		}
		return ui.EventResult{Handled: true, Cmd: ctx.CopyText(src)}
	case "v":
		s.paste(false)
		return layoutResult()
	case "V":
		s.paste(true)
		return layoutResult()
	case "m":
		s.setType(nbformat.CellMarkdown)
		return layoutResult()
	case "y":
		s.setType(nbformat.CellCode)
		return layoutResult()
	case "r":
		s.setType(nbformat.CellRaw)
		return layoutResult()
	case "shift+up", "K":
		s.moveSelected(-1)
		return layoutResult()
	case "shift+down", "J":
		s.moveSelected(1)
		return layoutResult()
	case "M":
		s.mergeBelow()
		return layoutResult()
	case "ctrl+enter":
		return s.runSelected(false, false)
	case "alt+enter":
		return s.runSelected(false, true)
	case "o":
		c, _ := s.selectedCell()
		s.toggleOutputs(c)
		return layoutResult()
	case "H":
		c, _ := s.selectedCell()
		s.toggleInput(c)
		return layoutResult()
	case "l":
		s.toggleLineNumbers()
		return layoutResult()
	case "p":
		return s.openCommands()
	case "O":
		c, _ := s.selectedCell()
		s.clearOutputs(c)
		return layoutResult()
	case "f":
		for _, slot := range s.scenes {
			if slot.mounted && s.sceneOfSelected(slot) {
				return focusResult(slot.ID())
			}
		}
		return ui.EventResult{Handled: true}
	}
	return ui.EventResult{}
}

// sceneOfSelected reports that slot shows an output of the selected cell.
func (s *Screen) sceneOfSelected(slot *sceneSlotView) bool {
	c, _ := s.selectedCell()
	if c == nil {
		return false
	}
	for key, sl := range s.scenes {
		if sl != slot {
			continue
		}
		for _, o := range c.Outputs {
			if o == key.out {
				return true
			}
		}
	}
	return false
}

func (s *Screen) moveSelection(delta int) ui.EventResult {
	_, i := s.selectedCell()
	return s.selectIndex(i + delta)
}

func (s *Screen) selectIndex(i int) ui.EventResult {
	if s.nb == nil || len(s.nb.Cells) == 0 {
		return ui.EventResult{Handled: true}
	}
	i = max(0, min(i, len(s.nb.Cells)-1))
	s.selected = s.nb.Cells[i].Key()
	s.revealSelected()
	return layoutResult()
}

// runSelected runs the selected cell. advance selects the cell below, and
// adds a code cell when there is none; insert adds a code cell below and
// edits it.
func (s *Screen) runSelected(advance, insert bool) ui.EventResult {
	c, i := s.selectedCell()
	if c == nil {
		return ui.EventResult{Handled: true}
	}
	wasEditing := s.mode == editMode
	s.leaveEdit()
	if c.Type == nbformat.CellCode {
		s.queueRun(c)
		s.pump()
	}
	switch {
	case insert:
		s.insertCell(i+1, nbformat.CellCode)
		return s.enterEdit(nil)
	case advance:
		if i+1 >= len(s.nb.Cells) {
			s.insertCell(i+1, nbformat.CellCode)
		} else {
			s.selected = s.nb.Cells[i+1].Key()
		}
		s.revealSelected()
	}
	if wasEditing {
		return focusResult(s.ID())
	}
	return layoutResult()
}

// runAll queues every code cell in order.
func (s *Screen) runAll() {
	if s.nb == nil {
		return
	}
	s.leaveEdit()
	for _, c := range s.nb.Cells {
		if c.Type == nbformat.CellCode {
			s.queueRun(c)
		}
		if s.kernels == nil {
			break
		}
	}
	s.pump()
}

// askRestart shows the restart confirmation.
func (s *Screen) askRestart() ui.EventResult {
	if s.kernel.id == "" {
		s.setMessage("No kernel is running.", false)
		return layoutResult()
	}
	s.confirm = true
	s.dirty = true
	return layoutResult()
}

// HandleAction runs the toolbar, the kernel list, the completion list, the
// stdin field and the 3D figure's Esc.
func (s *Screen) HandleAction(_ ui.EventContext, action ui.Action) ui.EventResult {
	switch action.ID {
	case runAction:
		return s.runSelected(true, false)
	case runAllAction:
		s.runAll()
		return focusResult(s.ID())
	case interruptAction:
		if s.kernel.id == "" {
			s.setMessage("No kernel is running.", false)
		} else {
			s.control(controlInterrupt)
		}
		return layoutResult()
	case restartAction:
		return s.askRestart()
	case clearAction:
		s.clearAllOutputs()
		return layoutResult()
	case kernelAction:
		return s.openChooser()
	case commandsAction:
		return s.openCommands()
	case chooseCommandAction:
		item, _ := action.Payload.(ui.ListItem)
		return s.runCommand(item.ID)
	case chooseKernelAction:
		item, _ := action.Payload.(ui.ListItem)
		s.closeChooser()
		s.chooseKernel(item.ID)
		return focusResult(s.ID())
	case completionAction:
		item, _ := action.Payload.(ui.ListItem)
		s.acceptCompletion(item.Label)
		return focusResult(s.editor.ID())
	case inputSubmitAction:
		value, _ := action.Payload.(string)
		s.answerInput(value)
		return focusResult(s.ID())
	case sceneview.CloseAction:
		return focusResult(s.ID())
	}
	return ui.EventResult{}
}

// Kernel list item IDs.
const (
	specItemPrefix = "spec:"
	shutdownItem   = "shutdown"
)

// openChooser shows the installed kernels and Shut down kernel.
func (s *Screen) openChooser() ui.EventResult {
	if s.kernels == nil {
		return ui.EventResult{Handled: true}
	}
	s.closeCommands()
	var items []ui.ListItem
	current := s.kernel.spec
	if current == "" {
		if spec, ok := s.chooseSpec(); ok {
			current = spec.Name
		}
	}
	for _, spec := range s.specs {
		label := spec.DisplayName
		if label == "" {
			label = spec.Name
		}
		detail := ""
		if spec.Name == current {
			detail = "current"
		}
		items = append(items, ui.ListItem{ID: specItemPrefix + spec.Name, Label: label, Detail: detail})
	}
	if len(items) == 0 {
		text := "No Jupyter kernel is installed"
		if s.specsErr != nil {
			text = "Cannot read the installed kernels"
		}
		items = append(items, ui.ListItem{ID: "none", Label: text, Disabled: true})
	}
	items = append(items, ui.ListItem{Separator: true},
		ui.ListItem{ID: shutdownItem, Label: "Shut down kernel", Disabled: s.kernel.id == ""})
	s.chooser.SetItems(items)
	s.chooserOpen = true
	s.dirty = true
	return focusResult(s.chooser.ID())
}

func (s *Screen) closeChooser() {
	if s.chooserOpen {
		s.chooserOpen = false
		s.dirty = true
	}
}

// chooseKernel uses the chosen kernel spec, or shuts the kernel down.
func (s *Screen) chooseKernel(id string) {
	if id == shutdownItem {
		s.control(controlShutdown)
		return
	}
	name, ok := strings.CutPrefix(id, specItemPrefix)
	if !ok || s.nb == nil {
		return
	}
	var spec kernelruntime.Spec
	for _, sp := range s.specs {
		if sp.Name == name {
			spec = sp
		}
	}
	if spec.Name == "" {
		return
	}
	if ks, ok := s.nb.Kernelspec(); !ok || ks.Name != spec.Name || ks.DisplayName != spec.DisplayName {
		s.nb.SetKernelspec(spec.Name, spec.DisplayName, spec.Language)
		s.edited()
	}
	if s.kernel.id != "" && s.kernel.spec != spec.Name {
		// The running kernel is another language: stop it. The new kernel
		// starts at the next run.
		s.control(controlShutdown)
		s.setMessage("The notebook uses "+name+" now. The new kernel starts when you run a cell.", false)
	}
	s.refreshStatus()
}

// IsMessage reports a worker result of some notebook screen. The shell uses
// it to give such a result to its notebook screens and to nothing else.
func IsMessage(msg tea.Msg) bool {
	_, _, ok := messageOwner(msg)
	return ok
}
