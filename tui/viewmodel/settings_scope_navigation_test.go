package viewmodel

import (
	"os"
	"testing"

	tea "charm.land/bubbletea/v2"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/ui"
	"crude/types/setting"
)

func TestSettingsScopeKeepsTheOpenPageAndViewport(t *testing.T) {
	app, window, body := newSettingsPromptApp(t)
	window.SetPosition(11, 6)
	width, height := window.Size()
	frame := window.Content.(*ui.WindowFrameWidget)
	host := frame.Host()
	body.Model().SetSearchQuery("Code Intelligence")
	body.SetModel(body.Model())
	host.MarkLayout()
	host.Layout()
	var form *ui.Form
	for _, child := range body.Children() {
		if candidate, ok := child.(*ui.Form); ok && candidate.ID() == settingsui.WorkspaceSettingsFormID {
			form = candidate
			break
		}
	}
	if form == nil || form.Scroll().MaxOffset() < 4 {
		t.Fatal("fixture did not open a scrollable settings page")
	}
	form.Scroll().ScrollTo(4)
	host.Focus(settingsui.WorkspaceSettingsScopeID)
	var stale settingsui.ScopeMsg
	for _, step := range []struct {
		key   rune
		scope setting.Scope
		title string
	}{
		{tea.KeyRight, setting.ScopeWorkspace, "Workspace Settings"},
		{tea.KeyLeft, setting.ScopeApplication, "Application Settings"},
	} {
		prior := body.Model()
		_, cmd := app.Update(tea.KeyPressMsg{Code: step.key})
		runAppCommand(t, app, cmd, func(msg tea.Msg) {
			if request, ok := msg.(settingsui.ScopeMsg); ok && request.Scope == setting.ScopeWorkspace {
				stale = request
			}
		})
		if app.overlayHost.Window(ui.OverlayWorkspaceSettings) != window {
			t.Fatal("changing scope replaced the Settings window")
		}
		if body.Model() == prior || body.Model().Scope() != step.scope || frame.Frame().Title() != step.title {
			t.Fatalf("scope = %q, title = %q; want %q", body.Model().Scope(), frame.Frame().Title(), step.title)
		}
		if category := body.Model().Categories()[body.Model().SelectedCategory()].Name; category != "Code Intelligence" {
			t.Fatalf("scope switch jumped to %q", category)
		}
		if x, y := window.Position(); x != 11 || y != 6 {
			t.Fatalf("scope switch moved the window to (%d,%d)", x, y)
		}
		if w, h := window.Size(); w != width || h != height {
			t.Fatalf("scope switch resized the window to %d×%d", w, h)
		}
		if host.Focused() != settingsui.WorkspaceSettingsScopeID || form.Scroll().Offset() != 4 {
			t.Fatalf("scope switch lost scope focus or form scroll: focus=%q scroll=%d", host.Focused(), form.Scroll().Offset())
		}
	}
	if stale.Scope == "" {
		t.Fatal("fixture did not observe the original scope request")
	}
	_, _ = app.Update(stale)
	if body.Model().Scope() != setting.ScopeApplication {
		t.Fatal("scope request from the replaced draft changed the current scope")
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
			m.openApplicationSettings()
			window := m.overlayHost.Window(ui.OverlayWorkspaceSettings)
			body := m.settingsSurface(window)
			body.Model().SetSearchQuery("Code Intelligence")
			body.SetModel(body.Model())
			frame := window.Content.(*ui.WindowFrameWidget)
			frame.Host().Focus(settingsui.WorkspaceSettingsScopeID)
			frame.Host().MarkLayout()
			window.MarkContentDirty()
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if _, ok := msg.(settingsui.ScopeMsg); ok {
		body := m.settingsSurface(m.overlayHost.Window(ui.OverlayWorkspaceSettings))
		if body != nil && body.Model().Categories()[body.Model().SelectedCategory()].Name == "Code Intelligence" {
			m.scopes = append(m.scopes, body.Model().Scope())
		}
	}
	return m, cmd
}
