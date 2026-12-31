package viewmodel

import (
	"encoding/json"
	"maps"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/editor"
	"crude/tui/rendering"
	"crude/tui/ui"
	"crude/types/setting"
	"crude/workspace"
)

// A file's language choice is an application preference keyed by the file
// (editor.file_languages). The shell shows a choice at once, saves it
// through the ordinary prepared settings save, and restores the saved
// settings if the save fails. Documents without a path keep the choice only
// while they are open.

type fileLanguageSavedMsg struct {
	save   *fileLanguageSave
	result workspace.PreferencesSaveResult
}

// Keep writes in selection order, including repeated choices for the same
// file. Only the settings owner persists them.
type fileLanguageSave struct {
	owner      shellport.Workspace
	generation uint64
	pending    map[string]string
	running    bool
}

// fileLanguageItem is the row that shows the language of an editor's
// document and opens the list of languages.
func (m *App) fileLanguageItem(ed *editor.Editor) ui.ContextMenuItem {
	return ui.ContextMenuItem{Label: "Language", Mark: m.menuMark(ui.CodeIcon), Detail: ed.LanguageName(), Submenu: m.fileLanguageMenu(ed)}
}

// treeFileLanguageItem uses the clicked path, not the active document. The
// tree has no editor to open or move focus to when the choice is saved.
func (m *App) treeFileLanguageItem(path string, current func() bool) ui.ContextMenuItem {
	choice := editor.FileLanguageChoice(path, m.editor.settings.FileLanguages)
	detected := editor.DetectLanguageName(path)
	list := languageMenu(choice, detected, func(id string) {
		if current() {
			m.setPathLanguage(path, id)
		}
	})
	detail := detected
	if choice != "" {
		detail = editor.SyntaxChoiceName(choice)
	}
	return ui.ContextMenuItem{Label: "Language", Mark: m.menuMark(ui.CodeIcon), Detail: detail, Submenu: list}
}

func (m *App) fileLanguageMenu(ed *editor.Editor) *ui.ContextMenuState {
	return languageMenu(ed.LanguageChoice(), ed.DetectedLanguageName(),
		func(id string) { m.setFileLanguage(ed, id) })
}

// languageMenu lists every bundled syntax choice, including file names and
// aliases for search. Do not materialize hundreds of rows on right-click.
func languageMenu(choice, detected string, set func(string)) *ui.ContextMenuState {
	return &ui.ContextMenuState{Title: "Language", SearchPlaceholder: "Find a language", Prepare: func(menu *ui.ContextMenuState) {
		fillLanguageMenu(menu, choice, detected, set)
	}}
}

func fillLanguageMenu(menu *ui.ContextMenuState, choice, detected string, set func(string)) {
	choose := func(id string) func() { return func() { set(id) } }
	items := []ui.ContextMenuItem{
		{ID: "automatic", Label: "Automatic", Detail: detected, Checked: choice == "", Action: choose("")},
		{ID: "plain", Label: editor.PlainTextName, Checked: choice == setting.PlainTextLanguage, Action: choose(setting.PlainTextLanguage)},
	}
	if choice == setting.PlainTextLanguage {
		menu.Cursor = 1
	}
	for _, language := range editor.SyntaxChoices() {
		if language.ID == choice {
			menu.Cursor = len(items)
		}
		items = append(items, ui.ContextMenuItem{ID: "language:" + language.ID, Label: language.Name, Detail: rendering.TruncateLine(language.FileHint, 18),
			SearchText: language.Search, Checked: language.ID == choice, Action: choose(language.ID)})
	}
	menu.Sections = []ui.ContextMenuSection{{Searchable: true, Items: items}}
}

// openFileLanguageMenu opens the language list of the focused editor.
func (m *App) openFileLanguageMenu(ed *editor.Editor) tea.Cmd {
	if ed == nil || !ed.IsOpen() {
		return nil
	}
	return m.openMenuFor(m.headerActionRect("editor-language"), m.fileLanguageMenu(ed))
}

// setFileLanguage chooses the highlighting of the editor's document: a
// syntax ID or setting.PlainTextLanguage. An empty choice returns the
// document to the language its name selects.
func (m *App) setFileLanguage(ed *editor.Editor, name string) {
	if ed == nil || !ed.IsOpen() {
		return
	}
	path := ed.FilePath()
	if path == "" {
		ed.SetPathlessLanguage(name)
		m.followDocumentPreview(ed)
		m.forceFrame()
		return
	}
	m.setPathLanguage(path, name)
}

func (m *App) setPathLanguage(path, name string) {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	save := m.editor.fileLanguages
	if save == nil || save.owner != owner || save.generation != generation {
		save = &fileLanguageSave{owner: owner, generation: generation, pending: make(map[string]string)}
		m.editor.fileLanguages = save
	}
	key := setting.FileLanguageKey(path)
	save.pending[key] = name
	choices := maps.Clone(m.editor.settings.FileLanguages)
	if choices == nil {
		choices = make(map[string]string)
	}
	applyLanguageChoices(choices, save.pending)
	m.showFileLanguages(choices)
	m.flushFileLanguages(save)
}

func applyLanguageChoices(choices, edits map[string]string) {
	for key, id := range edits {
		if id == "" {
			delete(choices, key)
		} else {
			choices[key] = id
		}
	}
}

func (m *App) flushFileLanguages(save *fileLanguageSave) {
	if save.running || len(save.pending) == 0 {
		return
	}
	edits := make([]setting.Edit, 0, len(save.pending))
	for key, id := range save.pending {
		edit := setting.Edit{Path: []string{"editor", "file_languages", key}}
		if id != "" {
			edit.After, _ = json.Marshal(id)
		}
		edits = append(edits, edit)
	}
	clear(save.pending)
	save.running = true
	run := save.owner.PreparePreferencesSave(setting.ScopeApplication, edits)
	m.runDetachedAsyncCmd(func() tea.Msg {
		return fileLanguageSavedMsg{save: save, result: run()}
	})
}

// showFileLanguages shows a set of choices in every open editor.
func (m *App) showFileLanguages(choices map[string]string) {
	m.editor.settings.FileLanguages = choices
	if m.EditorState != nil {
		for _, tab := range m.EditorState.Tabs {
			if tab != nil && tab.Editor != nil {
				before := tab.Editor.LanguageChoice()
				tab.Editor.SetLanguageChoices(choices)
				if before != tab.Editor.LanguageChoice() {
					m.followDocumentPreview(tab.Editor)
				}
			}
		}
	}
	m.forceFrame()
}

// applyFileLanguageSaved publishes the saved choice, or restores the saved
// settings and says what failed.
func (m *App) applyFileLanguageSaved(msg fileLanguageSavedMsg) {
	save := msg.save
	if save != m.editor.fileLanguages || save.owner != m.ws || save.generation != m.workspaces.switchGen.Load() {
		return
	}
	save.running = false
	if msg.result.Err != nil {
		m.Feedback.NotifyFailure("Could not save the language for this file", msg.result.Err)
	} else {
		save.owner.ApplyPreferencesSave(msg.result)
	}
	choices := maps.Clone(save.owner.LoadAppSettings().Editor.FileLanguages)
	if choices == nil && len(save.pending) > 0 {
		choices = make(map[string]string)
	}
	applyLanguageChoices(choices, save.pending)
	m.showFileLanguages(choices)
	m.flushFileLanguages(save)
}
