package notebookview

import (
	"strings"

	"crude/text/nbformat"
	"crude/tui/ui"
)

// Notebook commands beyond the toolbar: the run variants of Jupyter's Run
// menu, Restart and run all, line numbers and hidden cell input. The
// Commands list under the toolbar's Commands button holds every command,
// so a touch screen or a narrow pane reaches them without keys.

// Commands list actions and items.
const (
	commandsAction       = "notebookview.commands"
	chooseCommandAction  = "notebookview.choose-command"
	cmdRunCell           = "run-cell"
	cmdAddCode           = "add-code"
	cmdAddMarkdown       = "add-markdown"
	cmdAsk               = "ask"
	cmdRunAll            = "run-all"
	cmdRunAbove          = "run-above"
	cmdRunBelow          = "run-below"
	cmdRestartRunAll     = "restart-run-all"
	cmdInterrupt         = "interrupt"
	cmdRestart           = "restart"
	cmdKernel            = "kernel"
	cmdClearCell         = "clear-cell"
	cmdClearAll          = "clear-all"
	cmdToggleOutputs     = "toggle-outputs"
	cmdToggleInput       = "toggle-input"
	cmdToggleLineNumbers = "toggle-line-numbers"
)

// commandItems are the rows of the Commands list. Detail is the key in
// command mode.
func (s *Screen) commandItems() []ui.ListItem {
	c, i := s.selectedCell()
	noCell := c == nil
	noKernelService := s.kernels == nil
	noKernel := s.kernel.id == ""
	isCode := c != nil && c.Type == nbformat.CellCode
	lineLabel := "Show line numbers"
	if s.lineNumbers {
		lineLabel = "Hide line numbers"
	}
	inputLabel := "Hide cell input"
	if c != nil && s.inputHidden[c.Key()] {
		inputLabel = "Show cell input"
	}
	outputLabel := "Hide cell outputs"
	if c != nil && s.collapsed[c.Key()] {
		outputLabel = "Show cell outputs"
	}
	return []ui.ListItem{
		{ID: cmdRunCell, Label: "Run cell and stay", Disabled: !isCode || noKernelService},
		{ID: cmdAsk, Label: "Ask Crude", Detail: ui.FormatShortcut(ui.AskCrudeKey), Disabled: noCell || s.ask == nil || s.input != nil},
		{Separator: true},
		{ID: cmdRunAll, Label: "Run all cells", Disabled: s.nb == nil || noKernelService},
		{ID: cmdRunAbove, Label: "Run all cells above", Disabled: noCell || i == 0 || noKernelService},
		{ID: cmdRunBelow, Label: "Run selected and all below", Disabled: noCell || noKernelService},
		{ID: cmdRestartRunAll, Label: "Restart kernel and run all", Disabled: s.nb == nil || noKernelService},
		{Separator: true},
		{ID: cmdInterrupt, Label: "Interrupt kernel", Detail: interruptHint, Disabled: noKernel},
		{ID: cmdRestart, Label: "Restart kernel", Detail: restartHint, Disabled: noKernel},
		{ID: cmdKernel, Label: "Choose kernel…", Disabled: noKernelService},
		{Separator: true},
		{ID: cmdClearCell, Label: "Clear cell outputs", Detail: "Shift+O", Disabled: !isCode},
		{ID: cmdClearAll, Label: "Clear all outputs", Disabled: s.nb == nil},
		{ID: cmdToggleOutputs, Label: outputLabel, Detail: "O", Disabled: !isCode},
		{ID: cmdToggleInput, Label: inputLabel, Detail: "Shift+H", Disabled: noCell},
		{ID: cmdToggleLineNumbers, Label: lineLabel, Detail: "L", Disabled: s.nb == nil},
		{Separator: true},
		{ID: cmdAddCode, Label: "Add code cell below", Detail: "B"},
		{ID: cmdAddMarkdown, Label: "Add Markdown cell below"},
	}
}

// openCommands shows the Commands list under its toolbar button.
func (s *Screen) openCommands() ui.EventResult {
	if s.nb == nil {
		return ui.EventResult{Handled: true}
	}
	s.closeChooser()
	s.leaveEdit()
	s.commands.SetItems(s.commandItems())
	s.commandsOpen = true
	s.dirty = true
	return focusResult(s.commands.ID())
}

// closeCommands hides the Commands list.
func (s *Screen) closeCommands() {
	if s.commandsOpen {
		s.commandsOpen = false
		s.dirty = true
	}
}

// runCommand runs one row of the Commands list.
func (s *Screen) runCommand(id string) ui.EventResult {
	s.closeCommands()
	c, _ := s.selectedCell()
	switch id {
	case cmdRunCell:
		return s.runSelected(false, false)
	case cmdAddCode, cmdAddMarkdown:
		_, index := s.selectedCell()
		kind := nbformat.CellCode
		if id == cmdAddMarkdown {
			kind = nbformat.CellMarkdown
		}
		if s.insertCell(index+1, kind) != nil {
			return s.enterEdit(nil)
		}
	case cmdAsk:
		if s.ask != nil {
			s.ask()
		}
	case cmdRunAll:
		s.runAll()
	case cmdRunAbove:
		s.runAbove()
	case cmdRunBelow:
		s.runBelow()
	case cmdRestartRunAll:
		return s.askRestartRunAll()
	case cmdInterrupt:
		if s.kernel.id == "" {
			s.setMessage("No kernel is running.", false)
		} else {
			s.control(controlInterrupt)
		}
	case cmdRestart:
		return s.askRestart()
	case cmdKernel:
		return s.openChooser()
	case cmdClearCell:
		s.clearOutputs(c)
	case cmdClearAll:
		s.clearAllOutputs()
	case cmdToggleOutputs:
		s.toggleOutputs(c)
	case cmdToggleInput:
		s.toggleInput(c)
	case cmdToggleLineNumbers:
		s.toggleLineNumbers()
	}
	return focusResult(s.ID())
}

// runAbove queues the code cells above the selected cell, as Jupyter's
// Run All Above does. The selected cell does not run.
func (s *Screen) runAbove() {
	_, i := s.selectedCell()
	if i <= 0 {
		s.setMessage("No cell is above the selected cell.", false)
		return
	}
	s.runRange(0, i)
}

// runBelow queues the selected cell and every code cell below it.
func (s *Screen) runBelow() {
	_, i := s.selectedCell()
	if i < 0 {
		return
	}
	s.runRange(i, len(s.nb.Cells))
}

// runRange queues the code cells from index from up to to, in order,
// through the same queue as Run all.
func (s *Screen) runRange(from, to int) {
	if s.nb == nil {
		return
	}
	s.leaveEdit()
	to = min(to, len(s.nb.Cells))
	queued := false
	for _, c := range s.nb.Cells[max(0, from):to] {
		if c.Type == nbformat.CellCode {
			s.queueRun(c)
			queued = true
		}
		if s.kernels == nil {
			break
		}
	}
	if !queued && s.kernels != nil {
		s.setMessage("No code cell is in that part of the notebook.", false)
	}
	s.pump()
}

// askRestartRunAll asks to restart the kernel and then run every cell.
// With no kernel running, the cells run at once: the first run starts a
// new kernel.
func (s *Screen) askRestartRunAll() ui.EventResult {
	if s.kernel.id == "" {
		s.runAll()
		return focusResult(s.ID())
	}
	s.confirm, s.confirmRunAll = true, true
	s.dirty = true
	return layoutResult()
}

// confirmed runs the confirmed restart. Restart and run all queues the
// cells when the kernel answers that it restarted.
func (s *Screen) confirmed() {
	s.runAfterRestart = s.confirmRunAll
	s.confirmRunAll = false
	s.control(controlRestart)
}

// afterControl runs every cell after a restart that Restart and run all
// asked for.
func (s *Screen) afterControl(msg controlMsg) {
	if msg.kind != controlRestart || !s.runAfterRestart {
		return
	}
	s.runAfterRestart = false
	if msg.err != nil || msg.kernel != s.kernel.id {
		return
	}
	s.runAll()
}

// toggleOutputs shows or hides the outputs of a code cell.
func (s *Screen) toggleOutputs(c *nbformat.Cell) {
	if c == nil || c.Type != nbformat.CellCode {
		return
	}
	s.collapsed[c.Key()] = !s.collapsed[c.Key()]
	if !s.collapsed[c.Key()] {
		delete(s.collapsed, c.Key())
	}
	s.dirty = true
}

// toggleInput shows or hides the source of a cell. A hidden source shows as
// one line; editing the cell shows it again.
func (s *Screen) toggleInput(c *nbformat.Cell) {
	if c == nil {
		return
	}
	key := c.Key()
	if s.inputHidden[key] {
		delete(s.inputHidden, key)
	} else {
		s.inputHidden[key] = true
	}
	s.revealSelected()
}

// inputHiddenFor reports that the cell's source shows as one line. A cell
// that is edited always shows its source.
func (s *Screen) inputHiddenFor(c *nbformat.Cell) bool {
	key := c.Key()
	return s.inputHidden[key] && (s.mode != editMode || key != s.editKey)
}

// hiddenInputRows is the one row of a hidden cell source.
func (s *Screen) hiddenInputRows(src string, width int) []paintRow {
	n := strings.Count(src, "\n") + 1
	text := "The input is hidden (" + count(n, "line") + "). Press Shift+H to show it."
	return []paintRow{{line: textLine(truncate(text, width), ui.ColorMuted), x: 1, bg: ui.ColorSubPaneBg, bgSet: true}}
}

// toggleLineNumbers shows or hides the line numbers of every code cell.
func (s *Screen) toggleLineNumbers() {
	s.lineNumbers = !s.lineNumbers
	if s.mode == editMode {
		s.reveal = true
	}
	s.dirty = true
}
