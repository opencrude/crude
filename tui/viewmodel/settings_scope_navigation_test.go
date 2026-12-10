package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsScopeRetainsTheOtherDraft(t *testing.T) {
	app, _, _ := newSettingsPromptApp(t)
	body, _ := app.openSettingsPage(setting.ScopeApplication, "code-intelligence", "")
	model, id := body.Model(), app.Win.ActiveTab().ID
	model.SetValueForTest(model.SelectedCategory(), "max-servers", "31")
	settingsHostForTest(app, body).Focus(body.ControlID(settingsui.WorkspaceSettingsScopeID))
	rowJourneyKey(t, app, tea.KeyRight)
	workspace := app.activeSettingsPage()
	if workspace == nil || workspace == body || workspace.Model().Scope() != setting.ScopeWorkspace ||
		workspace.Model().Page() != model.Page() || app.Win.ActiveTab().ID != id || app.settings.prompt != nil {
		t.Fatal("scope switch did not use the working tab without a discard prompt")
	}
	settingsHostForTest(app, workspace).Focus(workspace.ControlID(settingsui.WorkspaceSettingsScopeID))
	rowJourneyKey(t, app, tea.KeyLeft)
	if app.activeSettingsPage() != body || body.Model() != model || model.ValueForTest(model.SelectedCategory(), "max-servers") != "31" {
		t.Fatal("returning to Application did not restore the exact dirty draft")
	}
}

// TestSettingsScopeNativeCapture uses F2 for fixture setup, ordinary Right and
// Left to switch scope, and F9 to exit. The scope change is not simulated.
func TestSettingsScopeNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_SETTINGS_SCOPE") != "1" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	wsOf(app).RootPath = t.TempDir()
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	fixture := &settingsScopeVisual{App: app}
	program := tea.NewProgram(fixture)
	app.SetProgram(program)
	defer app.SetProgram(nil)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if len(fixture.scopes) != 2 || fixture.scopes[0] != setting.ScopeWorkspace || fixture.scopes[1] != setting.ScopeApplication {
		t.Fatalf("native scope switches: %v", fixture.scopes)
	}
}

type settingsScopeVisual struct {
	*App
	scopes []setting.Scope
}

func (m *settingsScopeVisual) Init() tea.Cmd { return tickCmd() }

func (m *settingsScopeVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.openSettingsPage(setting.ScopeApplication, "code-intelligence", "")
			m.FocusStack.Clear()
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if _, ok := msg.(settingsui.ScopeMsg); ok {
		if body := m.activeSettingsPage(); body != nil && body.Model().Page() == "code-intelligence" {
			m.scopes = append(m.scopes, body.Model().Scope())
		}
	}
	return m, cmd
}

func TestSettingsDeckHasAReachableScopeAtNarrowSize(t *testing.T) {
	app, _, body := newSettingsPromptApp(t)
	app.width, app.height = 80, 24
	app.dockSettingsTab(app.Win.ActiveTab().ID)
	host := settingsHostForTest(app, body)
	if rect, ok := host.ScreenRect(body.ControlID(settingsui.WorkspaceSettingsScopeID)); !ok || rect.Empty() || !(ui.Rect{W: 80, H: 24}).Contains(rect.X, rect.Y) {
		t.Fatalf("scope not visible in the bottom panel: %+v", rect)
	}
}
