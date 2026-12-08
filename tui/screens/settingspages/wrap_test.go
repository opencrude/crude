package settingspages

import (
	"encoding/json"
	"errors"
	"slices"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestWrapColumnNativeSettingsRoundTripAndInheritance(t *testing.T) {
	th := theme.DefaultDark()
	parent := setting.App{Editor: setting.DefaultEditor()}
	stored := setting.WorkspaceOverrides{Editor: json.RawMessage(`{"tab_size":8}`)}
	path := []string{"editor", "word_wrap_column"}
	editColumn := func(m *Model, before, input string) []setting.Edit {
		t.Helper()
		m.SelectCategory(catEditor)
		root := NewSurface(th, m)
		host := ui.NewHost(th, root)
		root.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
		host.Resize(70, 18)
		host.Layout()
		root.FocusForm()
		if !root.form.FocusField("word-wrap") {
			t.Fatal("Word wrap cannot receive input")
		}
		host.Handle(tea.KeyPressMsg{Code: tea.KeyTab})
		field := root.form.Field("word-wrap-column")
		if field == nil || field.FieldState().Label != "Word wrap column" || field.FieldState().Value.String() != before || len(m.Edits()) != 0 {
			t.Fatalf("incorrect initial wrap column: field=%v edits=%+v", field, m.Edits())
		}
		if !root.ControlValueAllowed(field.ID()) {
			t.Fatal("the wrap column field is not discoverable as an ordinary preference")
		}
		host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
		for _, digit := range input {
			host.Handle(tea.KeyPressMsg{Code: digit, Text: string(digit)})
		}
		result := root.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.save"})
		if result.Cmd == nil {
			t.Fatal("valid wrap column blocked Save", m.SaveError())
		}
		edits := result.Cmd().(SaveMsg).Edits
		if len(edits) != 1 || !slices.Equal(edits[0].Path, path) || string(edits[0].After) != input {
			t.Fatalf("expected one explicit wrap column edit, got %+v", edits)
		}
		return edits
	}

	appEdits := editColumn(New(th, parent, nil), "0", "84")
	data, err := setting.PatchStored([]byte(`{"editor":{"word_wrap":true}}`), appEdits)
	if err != nil {
		t.Fatal(err)
	}
	if err := setting.DecodeStored(data, &parent); err != nil || !parent.Editor.WordWrap {
		t.Fatalf("application save changed an untouched neighbor: %+v, %v", parent.Editor, err)
	}

	effective := setting.MergeAppWorkspace(parent, stored)
	workspaceEdits := editColumn(NewScoped(th, effective, nil, setting.ScopeWorkspace, parent, stored), "84", "0")
	if err := setting.ApplyEdits(&stored, workspaceEdits); err != nil {
		t.Fatal(err)
	}
	if string(stored.Editor) != `{"tab_size":8,"word_wrap_column":0}` {
		t.Fatal("workspace did not retain an explicit zero and its neighbor", string(stored.Editor))
	}

	if err := setting.DecodeStored([]byte(`{"editor":{"word_wrap_column":96}}`), &parent); err != nil {
		t.Fatal(err)
	}
	newWorkspaceModel := func() *Model {
		return NewScoped(th, setting.MergeAppWorkspace(parent, stored), nil, setting.ScopeWorkspace, parent, stored)
	}
	reset := newWorkspaceModel()
	if got := reset.value(catEditor, "word-wrap-column"); got != "0" {
		t.Fatal("the workspace pin followed the application value", got)
	}
	reset.SelectCategory(catEditor)
	edits, ok := reset.PageResetEdits()
	if !ok {
		t.Fatal("Editor reset is unavailable")
	}
	if err := setting.ApplyEdits(&stored, edits); err != nil {
		t.Fatal(err)
	}
	if got := newWorkspaceModel().value(catEditor, "word-wrap-column"); got != "96" {
		t.Fatal("Reset did not restore the live application value", got)
	}
}

func TestWrapColumnInvalidInputBlocksSaveWithoutLosingDraft(t *testing.T) {
	th := theme.DefaultDark()
	m := New(th, setting.App{}, nil)
	m.SelectCategory(catEditor)
	root := NewSurface(th, m)
	host := ui.NewHost(th, root)
	root.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
	host.Resize(70, 18)
	host.Layout()
	root.FocusForm()
	if !root.form.FocusField("word-wrap-column") {
		t.Fatal("Word wrap column cannot receive input")
	}
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	for _, invalid := range "-1" {
		host.Handle(tea.KeyPressMsg{Code: invalid, Text: string(invalid)})
	}
	if !root.actions.ActionEnabled("settings.save") {
		t.Fatal("invalid draft disappeared from unsaved state")
	}
	if result := root.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.save"}); result.Cmd != nil || m.Saving() {
		t.Fatal("a negative wrap column emitted a save")
	}
	field := root.form.Field("word-wrap-column")
	if !field.FieldState().HasErrors() || field.FieldState().Value.String() != "-1" {
		t.Fatal("save rejection did not keep and highlight the invalid input")
	}
	reset := root.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.reset"})
	if reset.Cmd == nil {
		t.Fatal("the Editor page did not offer to discard the invalid value")
	}
	request := reset.Cmd().(ResetSectionMsg)
	if !m.BeginPageReset(request.Category) {
		t.Fatal("reset was incorrectly blocked by an invalid draft")
	}
	m.FinishSave(errors.New("reset failed"))
	for _, category := range []int{catAppearance, catEditor} {
		next := m.SectionResetModel(setting.App{}, setting.App{}, setting.WorkspaceOverrides{}, category)
		if got, want := next.invalidWrapColumn(), category != catEditor; got != want {
			t.Fatalf("reset of page %d left invalid wrap draft=%t, want %t", category, got, want)
		}
	}
	host.Handle(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})
	host.Handle(tea.KeyPressMsg{Code: '1', Text: "1"})
	result := root.HandleAction(ui.EventContext{}, ui.Action{ID: "settings.save"})
	if result.Cmd == nil || !m.Saving() {
		t.Fatal("correcting the input did not allow Save")
	}
	edits := result.Cmd().(SaveMsg).Edits
	if len(edits) != 1 || string(edits[0].After) != "1" {
		t.Fatalf("corrected draft emitted unexpected edits: %+v", edits)
	}
}
