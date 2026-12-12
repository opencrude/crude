package viewmodel

import (
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
)

// TestTesterSettingsNativeCapture opens both controls in the actual shell.
// F2 shows switch consent; Esc cancels; F5 shows Review; F9 exits.
func TestTesterSettingsNativeCapture(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_TESTER_SETTINGS") != "1" {
		t.Skip("requires tuishot")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = stubLogger{}
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	fixture := &testerSettingsVisual{captureShell: captureShell{App: app}, target: filepath.Join(t.TempDir(), "other-workspace")}
	if err := os.Mkdir(fixture.target, 0o700); err != nil {
		t.Fatal(err)
	}
	program := tea.NewProgram(fixture)
	app.SetProgram(program)
	defer app.SetProgram(nil)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type testerSettingsVisual struct {
	captureShell
	target string
}

func (v *testerSettingsVisual) Init() tea.Cmd { return tickCmd() }

func (v *testerSettingsVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			return v, v.App.requestWorkspaceOpen(v.target, "")
		case tea.KeyF5:
			return v, v.App.openApplicationAgentPage("role/auto-review", "tools")
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, cmd := v.App.Update(msg)
	return v, cmd
}
