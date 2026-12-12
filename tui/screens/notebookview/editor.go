package notebookview

import (
	"unicode"

	tea "charm.land/bubbletea/v2"

	"crude/tui/ui"
)

// cellEditor is the text area of edit mode. It runs the cell keys of edit
// mode before the text area gets a key.
type cellEditor struct {
	*ui.TextArea
	owner *Screen
}

// completionState is an open completion list: the source it was asked for
// and the range of code points that a match replaces.
type completionState struct {
	code       string
	start, end int
}

func newCellEditor(s *Screen) *cellEditor {
	ta := ui.NewTextArea(ui.NewID(s.ID(), "editor"), s.tokens, true)
	return &cellEditor{TextArea: ta, owner: s}
}

// Handle runs the keys of edit mode and gives the rest to the text area.
func (e *cellEditor) Handle(ctx ui.EventContext, evt ui.Event) ui.EventResult {
	s := e.owner
	switch evt.Kind {
	case ui.EventKey:
		if result, ok := s.editorKey(ctx, evt.Key); ok {
			return result
		}
	case ui.EventMouseWheel:
		if e.ScrollOffset() == 0 && e.Scroll().MaxOffset() == 0 {
			return s.wheel(evt.MouseWheel)
		}
	}
	before := e.Value()
	result := e.TextArea.Handle(ctx, evt)
	if evt.Kind == ui.EventKey && !result.Handled && evt.Key.String() == "ctrl+c" {
		// Ctrl+C copies the selection; with no selection it does nothing.
		return ui.EventResult{Handled: true}
	}
	if e.Value() != before {
		s.editorChanged()
		result.Invalidate |= ui.InvalidateLayout
	}
	return result
}

// editorKey runs a key of edit mode. It reports false for keys of the text
// area.
func (s *Screen) editorKey(ctx ui.EventContext, key tea.KeyPressMsg) (ui.EventResult, bool) {
	k := key.String()
	if s.completion != nil {
		switch k {
		case "up", "down", "pgup", "pgdown":
			return s.completions.Handle(ctx, ui.KeyEvent(key)), true
		case "enter", "tab":
			if item, ok := s.completions.Selected(); ok {
				s.acceptCompletion(item.Label)
			}
			return layoutResult(), true
		case "esc":
			s.closeCompletion()
			return layoutResult(), true
		}
		s.closeCompletion()
	}
	if ui.IsRunCellChord(key) {
		return s.runSelected(true, false), true
	}
	switch k {
	case "esc":
		s.leaveEdit()
		return focusResult(s.ID()), true
	case "ctrl+enter":
		return s.runSelected(false, false), true
	case "alt+enter":
		return s.runSelected(false, true), true
	case "ctrl+shift+-", "ctrl+_", "ctrl+shift+_", "ctrl+shift+minus":
		return s.splitEditor(), true
	case "tab":
		if s.wordBeforeCaret() {
			if !s.complete(s.editor.Value(), s.editor.CursorFlat()) {
				s.setMessage("Completions need a running kernel. Run a cell to start the kernel.", false)
			}
			return layoutResult(), true
		}
		s.editor.InsertString("    ")
		s.editorChanged()
		return layoutResult(), true
	}
	return ui.EventResult{}, false
}

// wordBeforeCaret reports that the caret follows a letter, digit, "_" or
// ".", so Tab asks for completions.
func (s *Screen) wordBeforeCaret() bool {
	pos := s.editor.CursorFlat()
	if pos <= 0 {
		return false
	}
	runes := []rune(s.editor.Value())
	if pos > len(runes) {
		return false
	}
	r := runes[pos-1]
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '.'
}

// editorChanged writes the editor text to the cell.
func (s *Screen) editorChanged() {
	c, _ := s.cellByKey(s.editKey)
	if c == nil {
		return
	}
	v := s.editor.Value()
	if v == c.Source() {
		return
	}
	c.SetSource(v)
	s.metaFor(c).srcVer++
	s.reveal = true
	s.edited()
}

// enterEdit edits the selected cell.
func (s *Screen) enterEdit(click *clickPoint) ui.EventResult {
	c, _ := s.selectedCell()
	if c == nil {
		return ui.EventResult{Handled: true}
	}
	s.pending, s.confirm = "", false
	s.mode, s.editKey = editMode, c.Key()
	s.editor.SetValue(c.Source())
	s.editor.ClearSelection()
	if click == nil {
		s.editor.SetCursorFlat(0)
	}
	s.clickAt = click
	s.reveal = true
	s.dirty = true
	return focusResult(s.editor.ID())
}

// leaveEdit returns to command mode.
func (s *Screen) leaveEdit() {
	if s.mode != editMode {
		return
	}
	s.closeCompletion()
	s.mode, s.editKey = commandMode, ""
	s.clickAt = nil
	s.dirty = true
}

// splitEditor splits the edited cell at the caret and edits the second
// half.
func (s *Screen) splitEditor() ui.EventResult {
	key := s.editKey
	cursor := s.editor.CursorFlat()
	second := s.splitAt(key, cursor)
	if second == nil {
		return ui.EventResult{Handled: true}
	}
	s.editKey = second.Key()
	s.editor.SetValue(second.Source())
	s.editor.SetCursorFlat(0)
	s.reveal = true
	return layoutResult()
}

// applyComplete shows the kernel's matches.
func (s *Screen) applyComplete(msg completeMsg) {
	if msg.seq != s.completeSeq || s.mode != editMode {
		return
	}
	if msg.err != nil {
		s.setFailure("The kernel did not give completions", msg.err)
		return
	}
	code := s.editor.Value()
	reply := msg.reply
	if len(reply.Matches) == 0 {
		s.setMessage("The kernel has no completions here.", false)
		return
	}
	runes := len([]rune(code))
	start, end := max(0, min(reply.CursorStart, runes)), max(0, min(reply.CursorEnd, runes))
	if end < start {
		start, end = end, start
	}
	s.completion = &completionState{code: code, start: start, end: end}
	if len(reply.Matches) == 1 {
		s.acceptCompletion(reply.Matches[0])
		return
	}
	items := make([]ui.ListItem, 0, len(reply.Matches))
	for i, m := range reply.Matches {
		if i >= 500 {
			break
		}
		items = append(items, ui.ListItem{ID: m, Label: m})
	}
	s.completions.SetItems(items)
	s.completions.SelectIndex(0)
	s.dirty = true
}

// acceptCompletion replaces the completed range with match.
func (s *Screen) acceptCompletion(match string) {
	st := s.completion
	s.closeCompletion()
	if st == nil || s.editor.Value() != st.code {
		return
	}
	runes := []rune(st.code)
	out := make([]rune, 0, len(runes)+len(match))
	out = append(out, runes[:st.start]...)
	out = append(out, []rune(match)...)
	out = append(out, runes[st.end:]...)
	s.editor.SetValue(string(out))
	s.editor.SetCursorFlat(st.start + len([]rune(match)))
	s.editorChanged()
}

func (s *Screen) closeCompletion() {
	if s.completion != nil {
		s.completion = nil
		s.dirty = true
	}
}

func layoutResult() ui.EventResult {
	return ui.EventResult{Handled: true, Invalidate: ui.InvalidateLayout | ui.InvalidatePaint}
}

func focusResult(id ui.ComponentID) ui.EventResult {
	return ui.EventResult{Handled: true, Action: &ui.Action{ID: "ui.focus", Payload: id},
		Invalidate: ui.InvalidateFocus | ui.InvalidateLayout | ui.InvalidatePaint}
}
