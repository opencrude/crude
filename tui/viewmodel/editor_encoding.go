package viewmodel

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/workspace/docsave"

	"crude/text/textencoding"
	"crude/tui/editor"
	"crude/tui/ui"
)

// The standard menu owns keyboard/pointer navigation and terminal bounds. A
// selection requests the ordinary serialized Save pipeline, never a UI writer.
func (m *App) openEncodingMenu(ed *editor.Editor) tea.Cmd {
	return m.openEncodingMenuAt(ed, m.headerActionRect("editor-encoding"))
}

func (m *App) openEncodingMenuAt(ed *editor.Editor, anchor ui.Rect) tea.Cmd {
	if ed == nil || !ed.IsOpen() || ed.ReadOnly() {
		return nil
	}
	if ed.FilePath() == "" {
		m.openUntitledSave(ed, false)
		return nil
	}
	state := m.editor.live[ed.Primary()]
	if state == nil {
		return nil
	}
	generation, key := m.workspaces.switchGen.Load(), editorDocumentKey(ed)
	menu := &ui.ContextMenuState{Title: "File encoding"}
	section := ui.ContextMenuSection{SectionLabel: "Save the file as"}
	for _, encoding := range textencoding.Choices() {
		section.Items = append(section.Items, ui.ContextMenuItem{
			Label: encoding.Label(), Checked: encoding == ed.DocumentState().Encoding,
			Action: func() {
				if generation != m.workspaces.switchGen.Load() || !ed.IsOpen() || editorDocumentKey(ed) != key || m.editor.live[ed.Primary()] != state {
					return
				}
				if state.busy || state.save || state.reload || state.uncertain != nil || state.err != nil {
					m.Feedback.NotifyInfo("Wait for the current file operation to finish.")
					return
				}
				state.convertEncoding = &encoding
				state.save, state.reason, state.format = true, docsave.Manual, false
			},
		})
	}
	menu.Sections = []ui.ContextMenuSection{section}
	menu.Sections = append(menu.Sections, ui.ContextMenuSection{Items: []ui.ContextMenuItem{{
		Label: "Reload from disk", Action: func() {
			if generation == m.workspaces.switchGen.Load() && ed.IsOpen() && editorDocumentKey(ed) == key && m.editor.live[ed.Primary()] == state {
				m.confirmEditorReload(ed)
			}
		},
	}}})
	return m.openMenuFor(anchor, menu)
}

const editorReloadOverlay ui.OverlayID = "editor-reload"

type editorReloadPrompt struct {
	editor   *editor.Editor
	activate func(int) tea.Cmd
}

func (m *App) confirmEditorReload(ed *editor.Editor) {
	state := m.editor.live[ed.Primary()]
	ds := ed.DocumentState()
	if state == nil || state.busy || state.save || state.reload || state.uncertain != nil || ds.Conflict != nil {
		m.Feedback.NotifyInfo("Resolve the current file operation before reloading.")
		return
	}
	revision, generation := ed.Revision(), m.workspaces.switchGen.Load()
	p := &editorReloadPrompt{editor: ed}
	p.activate = func(index int) tea.Cmd {
		if index < 0 {
			return nil
		}
		if m.editor.reload != p {
			return nil
		}
		m.overlayHost.Close(editorReloadOverlay)
		if index == 0 && ed.IsOpen() && ed.Revision() == revision && generation == m.workspaces.switchGen.Load() && m.editor.live[ed.Primary()] == state {
			state.reload, state.err, state.due = true, nil, time.Time{}
			state.closeAfter = false
		}
		return nil
	}
	m.editor.reload = p
	frame := ui.BuildConfirmFrame(m.Theme, ui.ConfirmFrameSpec{
		Title: "Reload File", Question: "Read the saved file again?",
		Detail:       "The file's byte order mark selects its encoding.\nUnsaved text is replaced. Undo can restore it.",
		Buttons:      []ui.ConfirmButtonSpec{{Label: "Reload", ActionID: ui.ConfirmActionDiscard}, {Label: "Cancel", ActionID: ui.ConfirmActionCancel}},
		FocusedIndex: 1, Width: 60, Severity: ui.ConfirmPromptWarning,
	})
	m.openConfirmModal(editorReloadOverlay, frame, p.activate, func() {
		if m.editor.reload == p {
			m.editor.reload = nil
		}
	})
}
