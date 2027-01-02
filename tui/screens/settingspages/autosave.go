package settingspages

import (
	"slices"
	"time"

	"crude/tui/ui"
	"crude/types/setting"
	"crude/types/usertext"
)

// TypingPause is how long a typed value rests before Settings saves it.
// Choices save at once.
const TypingPause = 600 * time.Millisecond

// sentSave is what one running save carries. A success makes exactly these
// values the page's baseline; edits made while it ran stay pending.
type sentSave struct {
	change    uint64 // ChangeSequence of the values
	collected setting.App
	bytes     []byte
	languages map[string]setting.LSPLanguage
	resets    [][]string
	values    map[*ui.FieldState]ui.FieldValue
}

// changed reports one edit to the page owner, which schedules a save.
func (m *Model) changed(typed bool) {
	m.changeSequence++
	m.saveAgain = false // this edit owns the next deadline
	if m.onChange != nil {
		m.onChange(typed)
	}
}

// ChangeSequence identifies the latest edit. A delayed save runs only when no
// later edit replaced it.
func (m *Model) ChangeSequence() uint64 {
	if m == nil {
		return 0
	}
	return m.changeSequence
}

// typedField reports a field whose value people type. Those values save after
// TypingPause, so a save does not run for every key.
func typedField(field *ui.FieldState) bool {
	if field == nil {
		return false
	}
	switch field.Type {
	case ui.FieldText, ui.FieldPassword, ui.FieldTextArea, ui.FieldKeyValues:
		return true
	}
	return false
}

// PrepareSave starts the next automatic save of this page, if one is due.
// Only one save runs at a time; an edit during a save runs one more save when
// it finishes. Invalid values are never saved.
func (m *Model) PrepareSave() (SaveMsg, bool) {
	if m == nil || m.accountBusy || m.resetting {
		return SaveMsg{}, false
	}
	if m.saving {
		m.saveAgain = true
		return SaveMsg{}, false
	}
	if problem := m.unsavableReason(); problem != "" {
		m.saveError = problem
		return SaveMsg{}, false
	}
	if m.saveError != "" && m.saveFailed == "" {
		// A correction note goes away once the values can be saved.
		m.saveError = ""
	}
	edits := m.Edits()
	if len(edits) == 0 {
		m.saveFailed, m.saveError = "", ""
		m.commitSavedFields()
		return SaveMsg{}, false
	}
	// A forced flush and its pending typing timer represent the same edit.
	// Once the flush claims it, the old timer must not start a second write.
	m.changeSequence++
	sent := &sentSave{
		change:    m.changeSequence,
		collected: m.AppSettings(),
		bytes:     m.preferenceBytes(),
		languages: cloneLSPLanguages(m.lspLanguages),
		resets:    slices.Clone(m.resetPaths),
		values:    make(map[*ui.FieldState]ui.FieldValue),
	}
	for _, category := range m.categories {
		if category.Form == nil {
			continue
		}
		for _, field := range category.Form.Fields() {
			sent.values[field] = field.Value
		}
	}
	m.sent, m.saving, m.saveAgain, m.saveProgress = sent, true, false, ""
	return SaveMsg{Target: m, Scope: m.Scope(), Edits: edits}, true
}

// unsavableReason names the first value that cannot be saved yet.
func (m *Model) unsavableReason() string {
	if m.invalidWrapColumn() {
		return "Not saved. Correct Word wrap column."
	}
	if m.proxyNeedsAddress() {
		return "Not saved yet. Enter the address of the proxy."
	}
	// Combined network constraints can be corrected in a sibling field.
	// Refresh their errors before reading the form's cached validation.
	if category, fieldID, valid := m.validateNetworkSettings(); !valid {
		if field := m.fieldAt(category, fieldID); field != nil {
			return "Not saved. Correct " + field.Label + "."
		}
		return "Not saved. Correct the network settings."
	}
	if field := m.firstInvalidPreference(); field != nil {
		return "Not saved. Correct " + field.Label + "."
	}
	for _, category := range []int{catLSP, catErrandPage} {
		form := m.categories[category].Form
		if form == nil || !form.AnyDirty() {
			continue
		}
		form.ValidateAll()
		for _, field := range form.Fields() {
			if field.HasErrors() {
				return "Not saved. Correct " + field.Label + "."
			}
		}
	}
	if err := (setting.LSP{Languages: m.lspLanguages}).Validate(); m.lspLanguagesDirty() && err != nil {
		return "Not saved. " + usertext.Reason(err)
	}
	return ""
}

func (m *Model) firstInvalidPreference() *ui.FieldState {
	for index, category := range m.categories {
		if index == catAccounts || category.Form == nil {
			continue
		}
		for _, field := range category.Form.Fields() {
			if field.Dirty && field.HasErrors() && !field.ReadOnly && !field.Disabled {
				return field
			}
		}
	}
	return nil
}

// FinishSave settles the running save. Success makes the sent values the
// baseline without rebuilding the page, so focus, caret and scroll stay.
// It reports whether another save is due.
func (m *Model) FinishSave(err error) bool {
	if m == nil || !m.saving {
		return false
	}
	sent := m.sent
	again := m.saveAgain
	m.saving, m.saveAgain, m.saveProgress, m.sent = false, false, "", nil
	if err != nil {
		m.saveFailed = usertext.Failure("Could not save the settings", err)
		m.saveError, m.refusedChange = m.saveFailed, sent.change
		// The same values would fail again. Only a later edit is worth a save.
		return again && m.changeSequence != sent.change
	}
	m.saveFailed, m.saveError = "", ""
	if sent != nil {
		m.collectedBase = sent.collected
		m.preferencesBase = sent.bytes
		m.lspLanguagesBase = sent.languages
		m.resetPaths = slices.DeleteFunc(m.resetPaths, func(path []string) bool {
			return slices.ContainsFunc(sent.resets, func(done []string) bool { return slices.Equal(done, path) })
		})
		for field, value := range sent.values {
			field.Initial, field.Dirty = value, !field.Value.Equal(value)
		}
	}
	return again
}

// commitSavedFields clears edit marks when the values equal the baseline.
func (m *Model) commitSavedFields() {
	for _, category := range m.categories {
		if category.Form == nil {
			continue
		}
		for _, field := range category.Form.Fields() {
			if field.Dirty && !field.HasErrors() {
				field.Initial, field.Dirty = field.Value, false
			}
		}
	}
}

// AcceptLayers adopts the confirmed layers after a save, so workspace markers
// and resets compare against what is now stored.
func (m *Model) AcceptLayers(application setting.App, overrides setting.WorkspaceOverrides) {
	if m == nil {
		return
	}
	m.storedOverrides = overrides
	if !m.SaveDue() {
		m.adoptListenPort(application.Network.RemoteListenAddress)
	}
	defaults := setting.CloneApp(application)
	defaults.Prediction = setting.DefaultWorkspacePrediction()
	if m.Scope() == setting.ScopeWorkspace {
		defaults.Entry = m.appDefaults.Entry
		defaults = setting.MergeAppWorkspace(defaults, setting.WorkspaceOverrides{})
	}
	m.appDefaults = defaults
}

// SaveRefused reports that the last save failed and nothing changed since. The
// same save would fail again, so the page does not wait for it: it can close,
// and the values that were not saved go with it.
func (m *Model) SaveRefused() bool {
	return m != nil && !m.saving && m.saveFailed != "" && m.changeSequence == m.refusedChange
}

// Unsaved reports values that no running save carries: Crude refused them, or
// they still need a correction.
func (m *Model) Unsaved() bool {
	return m.SaveDue() || m != nil && !m.saving && m.firstInvalidPreference() != nil
}

// SaveDue reports edits that no save has carried yet.
func (m *Model) SaveDue() bool {
	return m != nil && !m.saving && len(m.Edits()) != 0
}
