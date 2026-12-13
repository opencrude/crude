package settingspages

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/control"
	"crude/types/setting"
)

func TestUpdatesAreOneSparseApplicationChoice(t *testing.T) {
	app := setting.App{Updates: setting.Updates{Mode: setting.UpdatesNotify}}
	m := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	if len(m.Edits()) != 0 {
		t.Fatal("opening General created an edit")
	}
	m.SelectCategory(catUI)
	m.SetValueForTest(catUI, fieldUpdatesMode, setting.UpdatesOff)
	edits := m.Edits()
	if len(edits) != 1 || len(edits[0].Path) != 2 || edits[0].Path[0] != "updates" || edits[0].Path[1] != "mode" || string(edits[0].After) != `"off"` {
		t.Fatalf("updates edits = %+v", edits)
	}
	m.SetValueForTest(catUI, fieldUpdatesMode, setting.UpdatesAutomatic)
	if m.AppSettings().Updates.Mode != "" {
		t.Fatal("automatic persisted a resolved default")
	}
	workspace := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeWorkspace, app, setting.WorkspaceOverrides{})
	field := workspace.categories[catUI].Form.Field(fieldUpdatesMode)
	if field == nil || !field.ReadOnly || field.Type != ui.FieldText || field.Value.String() != "Application only" {
		t.Fatal("the workspace must point to application policy, not offer another update picker")
	}
	workspace.SetValueForTest(catUI, fieldUpdatesMode, setting.UpdatesOff)
	workspace.SetValueForTest(catAppearance, "sidebar-width", "45")
	if workspace.AppSettings().Updates.Mode != setting.UpdatesNotify {
		t.Fatal("a workspace draft changed application update policy")
	}
	if edits := workspace.Edits(); len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.sidebar_width" {
		t.Fatalf("workspace save carried an application update edit: %+v", edits)
	}
}

func TestSaveWaitReasonIsReadableInAConstrainedSettingsWindow(t *testing.T) {
	th := theme.DefaultDark()
	cfg := setting.App{Updates: setting.Updates{Mode: setting.UpdatesNotify}}
	m := NewScoped(th, cfg, nil, setting.ScopeApplication, cfg, setting.WorkspaceOverrides{})
	m.SelectCategory(catUI)
	m.SetValueForTest(catUI, fieldUpdatesMode, setting.UpdatesOff)
	if !m.BeginSave() {
		t.Fatal("could not begin save")
	}
	m.SetSaveProgress("Waiting for an account change to finish")
	s := NewSurface(th, m)
	host := ui.NewHost(th, s)
	host.Resize(66, 17)
	host.Layout()
	buf := surface.NewCellBuffer(66, 17)
	host.Paint(buf)
	var text strings.Builder
	for y := range 17 {
		for x := range 66 {
			c := buf.Get(x, y)
			if c.Width > 0 && c.Char != 0 {
				text.WriteRune(c.Char)
			}
		}
		text.WriteByte('\n')
	}
	if strings.Contains(text.String(), "Waiting[") {
		t.Fatal("save status touched the Reset button")
	}
	if !strings.Contains(text.String(), "account change") || !strings.Contains(text.String(), "Waiting") {
		t.Fatalf("the constrained form hid what its save waits for:\n%s", text.String())
	}
}

// General contains the existing preferences and update policy in one form,
// not a separate empty page or another entry point to the old page.
func TestUpdatesShareGeneralWithExistingPreferences(t *testing.T) {
	m := New(theme.DefaultDark(), setting.App{}, nil)
	if m.categories[catUI].Name != "General" {
		t.Fatal("the merged General page is missing")
	}
	for _, category := range m.Categories() {
		if category.Name == "Updates" || category.Name == "Interface" {
			t.Fatalf("the replaced %s page is still present", category.Name)
		}
	}
	for _, id := range []string{fieldUpdatesMode, "attachment-open", fieldWorkspaceSwitchConfirm, fieldModelSwitchContext} {
		if m.categories[catUI].Form.Field(id) == nil {
			t.Fatalf("General lost %s", id)
		}
	}
	for _, query := range []string{"general", "updates", "install updates", "attachments", "conversations"} {
		if !slices.Contains(searchPages(m, query), catUI) {
			t.Fatalf("search %q did not find General", query)
		}
	}
	m.SetValueForTest(catUI, fieldUpdatesMode, setting.UpdatesOff)
	m.SetValueForTest(catAppearance, "sidebar-width", "45")
	edits := m.Edits()
	paths := make([]string, 0, len(edits))
	for _, edit := range edits {
		paths = append(paths, strings.Join(edit.Path, "."))
	}
	slices.Sort(paths)
	if !slices.Equal(paths, []string{"ui.sidebar_width", "updates.mode"}) {
		t.Fatalf("the shared form wrote unrelated preferences: %v", paths)
	}
}

func TestGeneralResetRespectsApplicationAndWorkspaceOwnership(t *testing.T) {
	off := false
	app := setting.App{Updates: setting.Updates{Mode: setting.UpdatesOff}, UI: setting.UI{SidebarWidth: 45, AttachmentOpen: "crude", DesktopNotifications: setting.DesktopNotifications{Sound: &off}}}
	for _, scope := range []setting.Scope{setting.ScopeApplication, setting.ScopeWorkspace} {
		t.Run(string(scope), func(t *testing.T) {
			m := NewScoped(theme.DefaultDark(), app, nil, scope, app, setting.WorkspaceOverrides{})
			m.SelectCategory(catUI)
			edits, ok := m.PageResetEdits()
			if !ok {
				t.Fatal("General has no Reset")
			}
			after := setting.CloneApp(app)
			if err := setting.ApplyEdits(&after, edits); err != nil {
				t.Fatal(err)
			}
			if after.UI.SidebarWidth != 45 || after.UI.AttachmentOpen == "crude" || after.UI.DesktopNotifications.SoundOrDefault() {
				t.Fatal("General Reset missed its interface choice or reset Notifications")
			}
			want := setting.UpdatesAutomatic
			if scope == setting.ScopeWorkspace {
				want = setting.UpdatesOff
			}
			if got := after.Updates.ModeOrDefault(); got != want {
				t.Fatalf("%s Reset changed the wrong update authority: %s", scope, got)
			}
			for _, edit := range edits {
				if scope == setting.ScopeWorkspace && edit.Path[0] == "updates" {
					t.Fatal("workspace Reset includes application update policy")
				}
			}
		})
	}
}

func TestGeneralScopeChangeKeepsUnrelatedDraftWithoutAnUpdateEdit(t *testing.T) {
	app := setting.App{Updates: setting.Updates{Mode: setting.UpdatesNotify}}
	m := New(theme.DefaultDark(), app, nil)
	m.SetValueForTest(catAppearance, "sidebar-width", "45")
	for _, scope := range []setting.Scope{setting.ScopeWorkspace, setting.ScopeApplication} {
		m.SetScope(scope)
		field := m.categories[catUI].Form.Field(fieldUpdatesMode)
		if field.ReadOnly != (scope == setting.ScopeWorkspace) {
			t.Fatal("update control retained the old scope")
		}
		if edits := m.Edits(); len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.sidebar_width" {
			t.Fatalf("scope change lost a sibling draft or created an update edit: %+v", edits)
		}
	}
}

func TestGeneralUpdateNativeInputPaintAndDirtyState(t *testing.T) {
	for name, th := range map[string]*theme.Theme{"dark": theme.DefaultDark(), "light": theme.DefaultLight()} {
		for _, size := range [][2]int{{130, 36}, {66, 17}} {
			t.Run(fmt.Sprintf("%s/%v", name, size), func(t *testing.T) {
				m := New(th, setting.App{Updates: setting.Updates{Mode: setting.UpdatesNotify}}, nil)
				m.SelectCategory(catUI)
				s := NewSurface(th, m)
				host := ui.NewHost(th, s)
				s.SetFocusHandler(func(id ui.ComponentID) { host.Focus(id) })
				host.Resize(size[0], size[1])
				host.Layout()
				if !s.form.FocusField(fieldUpdatesMode) {
					t.Fatal("update policy has no native focus target")
				}
				s.FocusForm()
				id := ui.NewID(WorkspaceSettingsFormID, fieldUpdatesMode)
				field, path := s.controlField(id)
				effect, human, err := s.ControlMetadata(id, "form.changed")
				if field == nil || path != "updates.mode" || err != nil || effect != control.Write || human || !s.ControlValueAllowed(id) {
					t.Fatalf("General lost canonical update metadata: %s %s %v %v", path, effect, human, err)
				}
				paint := func() string {
					host.Layout()
					buf := surface.NewCellBuffer(size[0], size[1])
					host.Paint(buf)
					if bufferRow(buf, "General") >= 0 {
						t.Fatal("the page repeated the tab title")
					}
					y := bufferRow(buf, "Install updates")
					x := bufferIndexOnRow(buf, y, "Install updates")
					if x < 0 || y < 0 || !buf.Get(x, y).FG.Equal(ui.NewTokenSet(th).Color(ui.ColorAccent)) {
						t.Fatal("the focused update row did not use the theme accent")
					}
					return bufferPlain(buf)
				}
				if text := paint(); !strings.Contains(text, "Install updates") || !strings.Contains(text, "Workspace") {
					t.Fatalf("the merged form was not painted:\n%s", text)
				}
				if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight}); !res.Handled {
					t.Fatal("native Right did not change update mode")
				}
				text := paint()
				if strings.Contains(text, "Unsaved[") {
					t.Fatal("dirty status touched the Reset button")
				}
				if m.AppSettings().Updates.Mode != setting.UpdatesOff || !m.categoryDirty(catUI) || strings.Contains(text, "Unsaved") {
					t.Fatalf("the edit failed to apply or painted an unsaved badge:\n%s", text)
				}
				if res := host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft}); !res.Handled {
					t.Fatal("native Left did not restore update mode")
				}
				text = paint()
				if m.categoryDirty(catUI) || m.hasUnsavedPreferences() || strings.Contains(text, "Unsaved") {
					t.Fatalf("returning to the saved choice left a dirty marker:\n%s", text)
				}
				// Semantic writes must reach the same bound field as keyboard input.
				target := s.form.Field(fieldUpdatesMode)
				result, err := target.HandleControl(ui.EventContext{}, ui.ControlOperation{Verb: "set_value", Value: json.RawMessage(`"off"`)})
				if err != nil || !result.Handled || m.AppSettings().Updates.Mode != setting.UpdatesOff {
					t.Fatalf("native field edit did not share update authority: %v", err)
				}
			})
		}
	}
}

func TestWorkspaceSwitchConfirmationIsOneApplicationChoice(t *testing.T) {
	app := setting.App{}
	m := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	m.SelectCategory(catUI)
	if m.ValueForTest(catUI, fieldWorkspaceSwitchConfirm) != "on" || len(m.Edits()) != 0 {
		t.Fatal("confirmation must be on by default without saving any edit")
	}
	m.SetValueForTest(catUI, fieldWorkspaceSwitchConfirm, "off")
	edits := m.Edits()
	if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.skip_workspace_switch_confirmation" || string(edits[0].After) != "true" {
		t.Fatalf("General saved unrelated fields: %+v", edits)
	}
	if err := setting.ApplyEdits(&app, edits); err != nil {
		t.Fatal(err)
	}
	m = NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	m.SetValueForTest(catUI, fieldWorkspaceSwitchConfirm, "on")
	if err := setting.ApplyEdits(&app, m.Edits()); err != nil || app.UI.SkipWorkspaceSwitchConfirmation {
		t.Fatal("turning confirmation back on did not clear the opt-out", err)
	}
}

func TestAgentStopConfirmationIsAnApplicationChoice(t *testing.T) {
	app := setting.App{}
	for _, next := range []string{"off", "on"} {
		m := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
		m.SelectCategory(catUI)
		if m.ValueForTest(catUI, fieldAgentStopConfirm) == next || len(m.Edits()) != 0 {
			t.Fatal("opening General changed the stop preference")
		}
		m.SetValueForTest(catUI, fieldAgentStopConfirm, next)
		edits := m.Edits()
		if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.skip_agent_stop_confirmation" {
			t.Fatalf("unexpected edits: %+v", edits)
		}
		if err := setting.ApplyEdits(&app, edits); err != nil || app.UI.SkipAgentStopConfirmation != (next == "off") {
			t.Fatalf("failed to set confirmation %s: %v", next, err)
		}
		m.SetScope(setting.ScopeWorkspace)
		if f := m.fieldAt(catUI, fieldAgentStopConfirm); f == nil || !f.ReadOnly {
			t.Fatal("workspace must not change the stop preference")
		}
	}
}

func TestModelSwitchContextCanBeResetInGeneral(t *testing.T) {
	app := setting.App{}
	m := NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	m.SelectCategory(catUI)
	if m.ValueForTest(catUI, fieldModelSwitchContext) != "ask" || len(m.Edits()) != 0 {
		t.Fatal("Ask must be the sparse default")
	}
	m.SetValueForTest(catUI, fieldModelSwitchContext, "keep")
	edits := m.Edits()
	if len(edits) != 1 || strings.Join(edits[0].Path, ".") != "ui.model_switch_context" || string(edits[0].After) != `"keep"` {
		t.Fatalf("unexpected edits: %+v", edits)
	}
	if err := setting.ApplyEdits(&app, edits); err != nil {
		t.Fatal(err)
	}
	m = NewScoped(theme.DefaultDark(), app, nil, setting.ScopeApplication, app, setting.WorkspaceOverrides{})
	m.SelectCategory(catUI)
	m.SetValueForTest(catUI, fieldModelSwitchContext, "ask")
	if err := setting.ApplyEdits(&app, m.Edits()); err != nil || app.UI.ModelSwitchContext != "" {
		t.Fatalf("Ask did not clear the remembered choice: %v", err)
	}
	m = NewScoped(theme.DefaultDark(), app, nil, setting.ScopeWorkspace, app, setting.WorkspaceOverrides{})
	m.SelectCategory(catUI)
	if field := m.fieldAt(catUI, fieldModelSwitchContext); field == nil || !field.ReadOnly {
		t.Fatal("workspace overrides must not change this policy")
	}
}

func TestSessionClearChoicesUseOnlyApplicationSettings(t *testing.T) {
	app := setting.App{}
	newModel := func(scope setting.Scope) *Model {
		m := NewScoped(theme.DefaultDark(), app, nil, scope, app, setting.WorkspaceOverrides{})
		m.SelectCategory(catUI)
		return m
	}
	one := newModel(setting.ScopeApplication)
	for _, field := range []string{"clear-keep-prompts", "clear-keep-memory", "clear-keep-board"} {
		if got := one.ValueForTest(catUI, field); got != "off" {
			t.Fatalf("%s default = %s", field, got)
		}
		one.SetValueForTest(catUI, field, "on")
	}
	if err := setting.ApplyEdits(&app, one.Edits()); err != nil {
		t.Fatal(err)
	}
	if want := (setting.SessionClear{KeepPrompts: true, KeepMemory: true, KeepBoard: true}); app.UI.SessionClear != want {
		t.Fatalf("choices were not persisted: %+v", app.UI.SessionClear)
	}
	two := newModel(setting.ScopeWorkspace)
	for _, id := range []string{"clear-keep-prompts", "clear-keep-memory", "clear-keep-board"} {
		row := two.fieldAt(catUI, id)
		if row == nil || !row.ReadOnly {
			t.Fatalf("workspace authorizes %s", id)
		}
	}
}
