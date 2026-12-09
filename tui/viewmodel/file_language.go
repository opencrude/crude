package viewmodel

import (
	"cmp"
	"encoding/json"
	"maps"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/insight/catalog"
	"crude/insight/syntax"
	"crude/tui/editor"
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
	return ui.ContextMenuItem{Label: "Language", Detail: ed.LanguageName(), Submenu: m.fileLanguageMenu(ed)}
}

// fileLanguageMenu lists Automatic, Plain text and catalog languages with
// linked Tree-sitter grammars. A row shows the language's file
// extensions; search also matches them. The current choice is checked and
// selected.
func (m *App) fileLanguageMenu(ed *editor.Editor) *ui.ContextMenuState {
	choice := ed.LanguageChoice()
	choose := func(id string) func() { return func() { m.setFileLanguage(ed, id) } }
	items := []ui.ContextMenuItem{
		{ID: "automatic", Label: "Automatic", Detail: ed.DetectedLanguageName(), Checked: choice == "", Action: choose("")},
		{ID: "plain", Label: editor.PlainTextName, Checked: choice == setting.PlainTextLanguage, Action: choose(setting.PlainTextLanguage)},
	}
	cursor := 0
	if choice == setting.PlainTextLanguage {
		cursor = 1
	}
	languages := catalog.Current().Languages()
	slices.SortStableFunc(languages, func(a, b catalog.Language) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	for _, language := range languages {
		if _, ok := syntax.LanguageFor(language); !ok {
			continue
		}
		if language.ID == choice {
			cursor = len(items)
		}
		files := append(slices.Clone(language.Extensions), language.Filenames...)
		detail := strings.Join(files[:min(2, len(files))], " ")
		items = append(items, ui.ContextMenuItem{ID: "language:" + language.ID, Label: language.Name, Detail: detail,
			SearchText: language.ID + " " + strings.Join(files, " "), Checked: language.ID == choice, Action: choose(language.ID)})
	}
	return &ui.ContextMenuState{Title: "Language", SearchPlaceholder: "Find a language", Cursor: cursor,
		Sections: []ui.ContextMenuSection{{Searchable: true, Items: items}}}
}

// openFileLanguageMenu opens the language list of the focused editor.
func (m *App) openFileLanguageMenu(ed *editor.Editor) tea.Cmd {
	if ed == nil || !ed.IsOpen() {
		return nil
	}
	return m.openHeaderPopup(m.fileLanguageMenu(ed))
}

// setFileLanguage chooses the language of the editor's document: a catalog
// language ID or setting.PlainTextLanguage. An empty choice returns the
// document to the language its name selects.
func (m *App) setFileLanguage(ed *editor.Editor, name string) {
	if ed == nil || !ed.IsOpen() {
		return
	}
	path := ed.FilePath()
	if path == "" {
		ed.SetPathlessLanguage(name)
		m.forceFrame()
		return
	}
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
				tab.Editor.SetLanguageChoices(choices)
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
