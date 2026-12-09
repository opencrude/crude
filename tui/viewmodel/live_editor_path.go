package viewmodel

import (
	"crude/tui/editor"
	"crude/workspace/document"
	"errors"
	"path/filepath"
)

// retargetLiveEditor projects the core's stable document identity and latest
// path into private tab indexes; no shell watcher or LSP writer is created.
func (m *App) retargetLiveEditor(ed *editor.Editor) error {
	next := ed.DocumentPath()
	old := editorDocumentKey(ed)
	if next == "" || next == old {
		return nil
	}
	if tab := m.EditorState.Tabs[next]; tab != nil && tab.Editor != ed {
		return errors.New("destination editor already open; shared path retained for review")
	}
	tab := m.EditorState.Tabs[old]
	if tab == nil || tab.Editor != ed {
		return errors.New("shared editor path owner changed")
	}
	if m.editor.buffers != nil {
		if err := m.editor.buffers.Retarget(old, next); err != nil {
			return err
		}
	}
	// A choice made before the first save belongs to the new file.
	pathless := ""
	if ed.FilePath() == "" {
		pathless = ed.LanguageChoice()
	}
	if err := ed.RetargetDocumentPath(next); err != nil {
		return err
	}
	if pathless != "" && ed.LanguageChoice() == "" {
		m.setFileLanguage(ed, pathless)
	}
	delete(m.EditorState.Tabs, old)
	tab.Path = next
	m.EditorState.Tabs[next] = tab
	if m.EditorState.ActiveView == old {
		m.EditorState.ActiveView = next
	}
	m.retitleEditorWindowTab(old, next, ed)
	m.editor.markGitStaleNow()
	return nil
}

// Preflight the same Update-owned indexes retargetLiveEditor will mutate.
func (m *App) preflightLiveEditorPath(ed *editor.Editor, next string) error {
	if next == "" && document.IsUntitledID(ed.DocumentState().DocumentID) {
		next = ed.DocumentState().DocumentID
	} else if !filepath.IsAbs(next) || filepath.Clean(next) != next {
		return errors.New("canonical document path must be absolute and clean")
	}
	old := editorDocumentKey(ed)
	tab := m.EditorState.Tabs[old]
	if tab == nil || tab.Editor != ed {
		return errors.New("shared editor path owner changed")
	}
	if next == old {
		return nil
	}
	if tab := m.EditorState.Tabs[next]; tab != nil && tab.Editor != ed {
		return errors.New("destination editor already open; shared path retained for review")
	}
	if m.editor.buffers != nil {
		if m.editor.buffers.Get(old) != ed.DocumentBuffer() {
			return errors.New("shared buffer path owner changed")
		}
		if buffer := m.editor.buffers.Get(next); buffer != nil && buffer != ed.DocumentBuffer() {
			return errors.New("destination buffer already open")
		}
	}
	return nil
}
