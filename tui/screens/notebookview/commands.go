package notebookview

import (
	"encoding/json"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/text/nbformat"
	"crude/tui/scene3d"
	"crude/tui/ui"
)

// Commands on the cells and the kernel. The menu holds every one of them, so a
// finger, a mouse and a narrow pane need no keys: a right click, a long press,
// P and the toolbar's Commands button open the same menu.

// MenuAction asks the shell to open the menu of the notebook (Menu).
const MenuAction = "notebookview.menu"

// OpenOutputAction asks the shell to open an OutputRequest in its own editor.
const OpenOutputAction = "notebookview.open-output"

const (
	commandsAction       = "notebookview.commands"
	cmdCopyText          = "copy-text"
	cmdCutText           = "cut-text"
	cmdPasteText         = "paste-text"
	cmdRunCell           = "run-cell"
	cmdEditCell          = "edit-cell"
	cmdAsk               = "ask"
	cmdCutCell           = "cut-cell"
	cmdCopyCell          = "copy-cell"
	cmdPasteCell         = "paste-cell"
	cmdCopyOutput        = "copy-output"
	cmdOpenOutput        = "open-output"
	cmdRestoreCell       = "restore-cell"
	cmdDeleteCell        = "delete-cell"
	cmdAddCodeAbove      = "add-code-above"
	cmdAddCode           = "add-code"
	cmdAddMarkdownAbove  = "add-markdown-above"
	cmdAddMarkdown       = "add-markdown"
	cmdToCode            = "to-code"
	cmdToMarkdown        = "to-markdown"
	cmdToRaw             = "to-raw"
	cmdMoveUp            = "move-up"
	cmdMoveDown          = "move-down"
	cmdMerge             = "merge-below"
	cmdSplit             = "split"
	cmdRunAll            = "run-all"
	cmdRunAbove          = "run-above"
	cmdRunBelow          = "run-below"
	cmdRestartRunAll     = "restart-run-all"
	cmdInterrupt         = "interrupt"
	cmdRestart           = "restart"
	cmdKernel            = "kernel"
	cmdPickKernel        = "pick-kernel"
	cmdClearCell         = "clear-cell"
	cmdClearAll          = "clear-all"
	cmdToggleOutputs     = "toggle-outputs"
	cmdToggleInput       = "toggle-input"
	cmdToggleLineNumbers = "toggle-line-numbers"
)

// command is one command of the menu, for the cell that the menu was opened
// on. The shell delivers it to the screen as a message.
type command struct {
	id, cell string
	kernel   string // the choice of cmdPickKernel
}

// PageMenu lists what a person can do with the whole notebook, for the Tools
// of a phone. The commands of one cell are in its own menu (MenuAt).
func (s *Screen) PageMenu(deliver func(tea.Msg)) []ui.ContextMenuSection {
	if s.nb == nil {
		return nil
	}
	nerd := s.tokens.NerdFont()
	item := func(id, label, icon string, off bool) ui.ContextMenuItem {
		return ui.ContextMenuItem{ID: "notebook/" + id, Label: label, Disabled: off, Mark: ui.ActionIcon{Nerd: icon}.ForFont(nerd), Action: func() {
			deliver(command{id: id, cell: s.selected})
		}}
	}
	noService, noKernel := s.kernels == nil, s.kernel.id == ""
	lines := item(cmdToggleLineNumbers, "Line numbers", "\uf0cb", false)
	lines.Checked = s.lineNumbers
	return []ui.ContextMenuSection{
		{Items: []ui.ContextMenuItem{
			item(cmdRunAll, "Run all cells", "\ueb9e", noService),
			item(cmdInterrupt, "Interrupt kernel", stopMark.Nerd, noKernel),
			item(cmdRestart, "Restart kernel", "\U000f0709", noKernel),
			s.kernelGroup(deliver),
		}},
		{Items: []ui.ContextMenuItem{item(cmdClearAll, "Clear all outputs", "\uf12d", false), lines}},
	}
}

// kernelGroup is the kernel list as rows of a menu: a phone picks from a sheet,
// as it does everywhere.
func (s *Screen) kernelGroup(deliver func(tea.Msg)) ui.ContextMenuItem {
	group := ui.MenuGroup("Choose kernel")
	group.ID, group.Disabled = "notebook/"+cmdKernel, s.kernels == nil
	group.Mark = ui.ActionIcon{Nerd: "\uf1e6"}.ForFont(s.tokens.NerdFont())
	group.Submenu.CheckRight = true
	group.Submenu.Prepare = func(menu *ui.ContextMenuState) {
		s.updateChooser()
		menu.Sections = []ui.ContextMenuSection{{}}
		for _, row := range s.chooser.Items() {
			last := &menu.Sections[len(menu.Sections)-1]
			if row.Header || row.Separator {
				if len(last.Items) > 0 {
					menu.Sections = append(menu.Sections, ui.ContextMenuSection{})
					last = &menu.Sections[len(menu.Sections)-1]
				}
				last.SectionLabel = strings.TrimSpace(row.Label)
				continue
			}
			last.Items = append(last.Items, ui.ContextMenuItem{ID: "notebook/kernel/" + row.ID, Label: row.Label, Disabled: row.Disabled,
				Checked: row.Detail != "", Danger: row.ID == shutdownItem, Action: func() { deliver(command{id: cmdPickKernel, kernel: row.ID}) }})
		}
	}
	return group
}

// Menu lists what a person can do with the selected cell, then with the whole
// notebook. deliver gives the chosen command to the screen (Host.Deliver). A
// Detail is the key of the command in command mode.
func (s *Screen) Menu(deliver func(tea.Msg)) *ui.ContextMenuState {
	if s.nb == nil {
		return nil
	}
	c, i := s.selectedCell()
	cell, code := "", false
	if c != nil {
		cell, code = c.Key(), c.Type == nbformat.CellCode
	}
	item := func(id, label, key string, off bool) ui.ContextMenuItem {
		return ui.ContextMenuItem{ID: "notebook/" + id, Label: label, Detail: key, Disabled: off, Action: func() {
			deliver(command{id: id, cell: cell})
		}}
	}
	typed := func(id, label, key string, t nbformat.CellType) ui.ContextMenuItem {
		row := item(id, label, key, c == nil)
		row.Checked = c != nil && c.Type == t
		return row
	}
	noCell, noService, noKernel := c == nil, s.kernels == nil, s.kernel.id == ""
	noOutput := !code || len(c.Outputs) == 0
	noText := noOutput || !slices.ContainsFunc(c.Outputs, hasOutputText)
	kernels := item(cmdKernel, "Choose kernel…", "", noService)
	if s.phone {
		kernels = s.kernelGroup(deliver)
	}
	menu := &ui.ContextMenuState{Title: "Notebook"}
	section := func(items ...ui.ContextMenuItem) {
		menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: items})
	}
	if c != nil {
		menu.Title = "Cell " + itoa(i+1)
	}
	if s.mode == editMode {
		selected := s.editor.HasActiveSelection()
		section(
			item(cmdCopyText, "Copy selection", "Ctrl+C", !selected),
			item(cmdCutText, "Cut selection", "Ctrl+X", !selected),
			item(cmdPasteText, "Paste", "Ctrl+V", false),
		)
	}
	first := []ui.ContextMenuItem{item(cmdRunCell, "Run cell", "", !code || noService)}
	if s.mode == editMode {
		first = append(first, item(cmdSplit, "Split cell here", "", false))
	} else {
		first = append(first, item(cmdEditCell, "Edit cell", "Enter", noCell))
	}
	section(append(first, item(cmdAsk, "Ask Crude", ui.FormatShortcut(ui.AskCrudeKey), noCell || s.ask == nil || s.input != nil))...)
	section(
		ui.MenuGroup("Add cell",
			item(cmdAddCode, "Code below", "B", false), item(cmdAddMarkdown, "Markdown below", "", false),
			item(cmdAddCodeAbove, "Code above", "A", noCell), item(cmdAddMarkdownAbove, "Markdown above", "", noCell)),
		ui.MenuGroup("Change to",
			typed(cmdToCode, "Code", "Y", nbformat.CellCode), typed(cmdToMarkdown, "Markdown", "M", nbformat.CellMarkdown),
			typed(cmdToRaw, "Raw text", "R", nbformat.CellRaw)),
		item(cmdMoveUp, "Move up", "Shift+K", noCell || i == 0),
		item(cmdMoveDown, "Move down", "Shift+J", noCell || i+1 >= len(s.nb.Cells)),
		item(cmdMerge, "Merge with next cell", "Shift+M", noCell || i+1 >= len(s.nb.Cells)),
	)
	clip := []ui.ContextMenuItem{
		item(cmdCutCell, "Cut cell", "X", noCell), item(cmdCopyCell, "Copy cell", "C", noCell),
		item(cmdPasteCell, "Paste cell below", "V", len(s.clipboard) == 0),
		item(cmdCopyOutput, "Copy output", "", noText),
		item(cmdOpenOutput, "Open output as text", "", noText),
	}
	if len(s.deleted) > 0 {
		clip = append(clip, item(cmdRestoreCell, "Put back deleted cell", "Z", false))
	}
	section(clip...)
	show := func(hidden bool) string {
		if hidden {
			return "Show "
		}
		return "Hide "
	}
	section(
		item(cmdToggleInput, show(c != nil && s.inputHidden[cell])+"input", "Shift+H", noCell),
		item(cmdToggleOutputs, show(c != nil && s.collapsed[cell])+"output", "O", noOutput),
		item(cmdClearCell, "Clear output", "Shift+O", noOutput),
	)
	section(
		ui.MenuGroup("Run more",
			item(cmdRunAll, "All cells", "", noService), item(cmdRunAbove, "All cells above", "", noCell || i == 0 || noService),
			item(cmdRunBelow, "This cell and all below", "", noCell || noService),
			item(cmdRestartRunAll, "Restart kernel, then all cells", "", noService)),
		ui.MenuGroup("Kernel",
			item(cmdInterrupt, "Interrupt", interruptHint, noKernel), item(cmdRestart, "Restart", restartHint, noKernel),
			kernels),
		ui.MenuGroup("All cells",
			item(cmdToggleLineNumbers, show(!s.lineNumbers)+"line numbers", "L", false),
			item(cmdClearAll, "Clear all outputs", "", false)),
	)
	remove := item(cmdDeleteCell, "Delete cell", "Press D twice", noCell)
	remove.Danger = true
	section(remove)
	return menu
}

// MenuAt is the menu of a press at (x, y), which selects the cell there first.
// It reports false beside the cells.
func (s *Screen) MenuAt(x, y int, deliver func(tea.Msg)) (*ui.ContextMenuState, bool) {
	if s.nb == nil || !s.body.Contains(x, y) || s.chooserOpen {
		return nil, false
	}
	for _, vc := range s.visible {
		// The gap above a cell has its count on a phone.
		if row := y - s.body.Y - vc.y; row < -1 || row >= len(vc.render.rows) {
			continue
		}
		if key := s.nb.Cells[vc.index].Key(); key != s.selected {
			s.leaveEdit()
			s.selected, s.dirty = key, true
		}
		break
	}
	return s.Menu(deliver), true
}

// MenuAnchor is where the menu opens without a pointer: at the Commands button
// or, when the shell shows the tools elsewhere, at the top of the cells.
func (s *Screen) MenuAnchor() ui.Rect {
	if button := s.buttons[commandsButton].Bounds(); !button.Empty() {
		return button
	}
	return ui.Rect{X: s.contentX, Y: s.body.Y, W: 1, H: 1}
}

// openMenu asks the shell for the menu.
func (s *Screen) openMenu() ui.EventResult {
	if s.nb == nil {
		return ui.EventResult{Handled: true}
	}
	s.closeChooser()
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: MenuAction, Payload: s}}
}

// runCommand runs a command of the menu on the cell that the menu was opened
// on. The cell can be gone: another editor of the file may have deleted it.
func (s *Screen) runCommand(ctx ui.EventContext, cmd command) ui.EventResult {
	if cmd.cell != "" && cmd.cell != s.selected {
		if s.cellIndex(cmd.cell) < 0 {
			s.setMessage("That cell is no longer in the notebook.", false)
			return layoutResult()
		}
		s.leaveEdit()
		s.selected, s.dirty = cmd.cell, true
	}
	switch cmd.id {
	case cmdCopyText, cmdCutText, cmdPasteText, cmdSplit, cmdAsk:
	default:
		s.leaveEdit()
	}
	c, i := s.selectedCell()
	add := func(at int, kind nbformat.CellType) ui.EventResult {
		if s.insertCell(at, kind) == nil {
			return layoutResult()
		}
		return s.enterEdit(nil)
	}
	switch cmd.id {
	case cmdCopyText, cmdCutText, cmdPasteText:
		if s.mode == editMode {
			key := map[string]rune{cmdCopyText: 'c', cmdCutText: 'x', cmdPasteText: 'v'}[cmd.id]
			result := s.editor.Handle(ctx, ui.KeyEvent(tea.KeyPressMsg{Code: key, Mod: tea.ModCtrl}))
			if result.Action == nil {
				result.Action = focusResult(s.editor.ID()).Action
			}
			return result
		}
	case cmdSplit:
		if s.mode == editMode {
			return s.splitEditor()
		}
	case cmdRunCell:
		return s.runSelected(false, false)
	case cmdEditCell:
		return s.enterEdit(nil)
	case cmdAddCode:
		return add(i+1, nbformat.CellCode)
	case cmdAddMarkdown:
		return add(i+1, nbformat.CellMarkdown)
	case cmdAddCodeAbove:
		return add(max(0, i), nbformat.CellCode)
	case cmdAddMarkdownAbove:
		return add(max(0, i), nbformat.CellMarkdown)
	case cmdToCode:
		s.setType(nbformat.CellCode)
	case cmdToMarkdown:
		s.setType(nbformat.CellMarkdown)
	case cmdToRaw:
		s.setType(nbformat.CellRaw)
	case cmdMoveUp:
		s.moveSelected(-1)
	case cmdMoveDown:
		s.moveSelected(1)
	case cmdMerge:
		s.mergeBelow()
	case cmdCutCell, cmdCopyCell:
		if src, ok := s.copySelected(); ok {
			if cmd.id == cmdCutCell {
				s.deleteSelected()
			}
			result := focusResult(s.ID())
			result.Cmd = ctx.CopyText(src)
			return result
		}
	case cmdPasteCell:
		s.paste(false)
	case cmdCopyOutput, cmdOpenOutput:
		if c == nil || c.Type != nbformat.CellCode {
			break
		}
		request := OutputRequest{Owner: s, Name: "Cell " + itoa(i+1) + " output.txt"}
		for _, o := range c.Outputs {
			part := outputPart{kind: o.Type}
			switch o.Type {
			case nbformat.OutputStream:
				part.text = o.Text
			case nbformat.OutputError:
				part.name, part.text, part.trace = o.EName, o.EValue, slices.Clone(o.Traceback)
			default:
				for _, mime := range outputTextFormats {
					if part.text, _ = o.DataText(mime); part.text != "" {
						break
					}
					if part.json = o.Data.JSONSource(mime); part.json != nil {
						break
					}
				}
			}
			request.parts = append(request.parts, part)
		}
		if cmd.id == cmdOpenOutput {
			return ui.EventResult{Handled: true, Action: &ui.Action{ID: OpenOutputAction, Payload: request}}
		}
		if text := request.Text(); text != "" {
			result := focusResult(s.ID())
			result.Cmd = ctx.CopyText(text)
			return result
		}
	case cmdRestoreCell:
		s.undoDelete()
	case cmdDeleteCell:
		s.deleteSelected()
	case cmdAsk:
		if s.ask != nil {
			s.ask()
		}
		return ui.EventResult{Handled: true}
	case cmdRunAll:
		s.runAll()
	case cmdRunAbove:
		s.runAbove()
	case cmdRunBelow:
		s.runBelow()
	case cmdRestartRunAll:
		return s.askRestart(true)
	case cmdInterrupt:
		s.interrupt()
	case cmdRestart:
		return s.askRestart(false)
	case cmdKernel:
		return s.openChooser()
	case cmdPickKernel:
		return s.chooseKernel(cmd.kernel)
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

// interrupt stops the running cell.
func (s *Screen) interrupt() {
	if s.kernel.id == "" {
		s.setMessage("No kernel is running.", false)
		return
	}
	s.control(controlInterrupt)
}

// OutputRequest captures the selected cell's text at the time of the command.
// The worker must not read mutable kernel outputs or lazy MIME entries.
type OutputRequest struct {
	Owner *Screen
	Name  string
	parts []outputPart
}

type outputPart struct {
	kind       nbformat.OutputType
	name, text string
	trace      []string
	json       func() json.RawMessage
}

// Prefer the kernel's plain alternative. When it supplies only rich text,
// offer the complete source, not a truncated or executable presentation.
var outputTextFormats = []string{mimePlain, mimeMarkdown, mimeLaTeX, mimeTypst, mimeHTML, mimeJSON, scene3d.PlotlyMIME, mimeSVG}

func hasOutputText(o *nbformat.Output) bool {
	switch o.Type {
	case nbformat.OutputStream:
		return o.Text != ""
	case nbformat.OutputError:
		return o.EName != "" || o.EValue != "" || len(o.Traceback) > 0
	}
	_, ok := o.PreferredMIME(outputTextFormats)
	return ok
}

// Text returns the full plain output, not just the visible rows.
func (request OutputRequest) Text() string {
	var parts []string
	add := func(text string) {
		if text == "" {
			return
		}
		if len(parts) != 0 && !strings.HasSuffix(parts[len(parts)-1], "\n") {
			parts = append(parts, "\n")
		}
		parts = append(parts, text)
	}
	for _, part := range request.parts {
		text := part.text
		if part.json != nil {
			text = string(part.json())
		}
		switch part.kind {
		case nbformat.OutputStream:
			text = nbformat.ResolveCarriageReturns(text)
		case nbformat.OutputError:
			// A traceback often repeats the exception, but need not. Copy
			// the full message even when only its first rows fit the view.
			title := errorTitle(part.name, text)
			text = nbformat.StripANSI(strings.Join(part.trace, "\n"))
			if title != "" && !traceHasTitle(text, strings.TrimSuffix(title, "\n")) {
				add(title)
			}
			add(text)
			continue
		}
		add(nbformat.StripANSI(text))
	}
	return strings.Join(parts, "")
}

// An exception can span several lines. A prefix of a longer diagnostic
// or a quoted exception inside a traceback is not the exception itself.
func traceHasTitle(trace, title string) bool {
	if len(trace) <= len(title) {
		return trace == title
	}
	return strings.HasPrefix(trace, title+"\n") || strings.HasSuffix(trace, "\n"+title) ||
		strings.Contains(trace, "\n"+title+"\n")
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
	text := count(n, "line") + " of input " + isAre(n) + " hidden. " + s.showHint("Shift+H")
	return []paintRow{{line: textLine(truncate(text, width), ui.ColorMuted), x: 1, bg: ui.ColorSubPaneBg, bgSet: true}}
}

// showHint says how hidden rows come back: a click on them, or a key.
func (s *Screen) showHint(key string) string {
	if s.phone {
		return "Tap to show."
	}
	return "Click or press " + key + "."
}

// toggleLineNumbers shows or hides the line numbers of every code cell.
func (s *Screen) toggleLineNumbers() {
	s.lineNumbers = !s.lineNumbers
	if s.mode == editMode {
		s.reveal = true
	}
	s.dirty = true
}
