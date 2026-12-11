package settingspages

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/tui/surface"
	"crude/tui/theme"
	"crude/tui/ui"
	"crude/types/setting"
)

func scopeSwitchHost(t *testing.T, scope setting.Scope, workspace bool) (*ScopeSwitch, *ui.Host) {
	t.Helper()
	th := theme.DefaultDark()
	toggle := NewScopeSwitch("settings-scope", ui.NewTokenSet(th))
	toggle.Sync(scope, workspace)
	host := ui.NewHost(th, toggle)
	host.Resize(30, 1)
	host.Layout()
	host.Focus(toggle.ID())
	return toggle, host
}

func scopeRequest(t *testing.T, result ui.EventResult) (setting.Scope, bool) {
	t.Helper()
	if result.Action == nil {
		return "", false
	}
	if result.Action.ID != ActionScope {
		t.Fatalf("scope switch emitted %q", result.Action.ID)
	}
	scope, ok := result.Action.Payload.(setting.Scope)
	if !ok {
		t.Fatalf("scope payload = %#v", result.Action.Payload)
	}
	return scope, true
}

// The sidebar scope switch is one control: the arrows choose a side, Enter and
// Space toggle it, and a click on a side asks for that scope while keyboard
// focus stays on the switch.
func TestScopeSwitchKeysAndClicksAskForAScope(t *testing.T) {
	toggle, host := scopeSwitchHost(t, setting.ScopeApplication, true)
	for _, tc := range []struct {
		key  tea.KeyPressMsg
		want setting.Scope
	}{
		{tea.KeyPressMsg{Code: tea.KeyRight}, setting.ScopeWorkspace},
		{tea.KeyPressMsg{Code: tea.KeyLeft}, setting.ScopeApplication},
		{tea.KeyPressMsg{Code: tea.KeyEnter}, setting.ScopeWorkspace},
		{tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, setting.ScopeWorkspace},
	} {
		if got, ok := scopeRequest(t, host.Handle(tc.key)); !ok || got != tc.want {
			t.Fatalf("%v asked for %q, want %q", tc.key, got, tc.want)
		}
	}
	toggle.Sync(setting.ScopeWorkspace, true)
	if got, _ := scopeRequest(t, host.Handle(tea.KeyPressMsg{Code: tea.KeyEnter})); got != setting.ScopeApplication {
		t.Fatalf("Enter on Workspace asked for %q", got)
	}
	right, ok := host.ScreenRect(toggle.workspace.ID())
	if !ok {
		t.Fatal("the Workspace side is not mounted")
	}
	left, _ := host.ScreenRect(toggle.application.ID())
	if got, _ := scopeRequest(t, host.Handle(tea.MouseClickMsg{X: left.X + 1, Y: left.Y, Button: tea.MouseLeft})); got != setting.ScopeApplication {
		t.Fatalf("a click on Application asked for %q", got)
	}
	if got, _ := scopeRequest(t, host.Handle(tea.MouseClickMsg{X: right.X + 1, Y: right.Y, Button: tea.MouseLeft})); got != setting.ScopeWorkspace {
		t.Fatalf("a click on Workspace asked for %q", got)
	}
	if host.Focused() != toggle.ID() {
		t.Fatalf("a click moved focus to %q", host.Focused())
	}
}

// Without a workspace, Workspace is unavailable and never asked for.
func TestScopeSwitchWithoutWorkspaceStaysOnApplication(t *testing.T) {
	toggle, host := scopeSwitchHost(t, setting.ScopeApplication, false)
	for _, key := range []tea.KeyPressMsg{{Code: tea.KeyRight}, {Code: tea.KeyEnter}} {
		if _, asked := scopeRequest(t, host.Handle(key)); asked {
			t.Fatal("the switch asked for Workspace without a workspace")
		}
	}
	if toggle.Scope() != setting.ScopeApplication {
		t.Fatal("the switch left Application")
	}
}

// The two sides share the width and read as one control, with the chosen
// side marked.
func TestScopeSwitchPaintsTwoEqualSides(t *testing.T) {
	_, host := scopeSwitchHost(t, setting.ScopeWorkspace, true)
	buf := surface.NewCellBuffer(30, 1)
	host.Paint(buf)
	row := settingsRow(buf, 0, 30)
	application, workspace := strings.Index(row, "Application"), strings.Index(row, "Workspace")
	if application < 0 || workspace < 0 || application > 15 || workspace < 15 {
		t.Fatalf("scope switch row = %q", row)
	}
	accent := ui.NewTokenSet(theme.DefaultDark()).Color(ui.ColorAccent)
	if !buf.Get(workspace, 0).FG.Equal(accent) && buf.Get(workspace, 0).BG.Equal(buf.Get(application, 0).BG) {
		t.Fatal("the chosen side is not the marked one")
	}
}

func settingsRow(buf *surface.CellBuffer, y, w int) string {
	var b strings.Builder
	for x := range w {
		c := buf.Get(x, y)
		if c.Char != 0 && c.Width != 0 {
			b.WriteRune(c.Char)
		} else {
			b.WriteByte(' ')
		}
	}
	return b.String()
}
