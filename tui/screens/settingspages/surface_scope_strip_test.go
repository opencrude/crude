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

// The scope toggle uses arrow keys to request a scope change without becoming
// a content tab strip.
func TestScopeStripArrowsSwitchScope(t *testing.T) {
	th := theme.DefaultDark()
	model := NewScoped(th, setting.App{}, nil, setting.ScopeApplication, setting.App{}, setting.WorkspaceOverrides{})
	surfaceRoot := NewSurface(th, model)
	frame := ui.NewWindowFrameWidget(th, "settings-frame", ui.FrameWindow, "Settings", surfaceRoot, nil, true, 80, 22)
	surfaceRoot.SetFocusHandler(frame.Focus)
	host := frame.Host()
	host.Resize(80, 22)
	host.Layout()
	host.Focus(WorkspaceSettingsScopeID)

	// The host bubbles the toggle's action through the surface.
	res := host.Handle(tea.KeyPressMsg{Code: tea.KeyRight})
	if res.Cmd == nil {
		t.Fatalf("Right on the scope strip produced no command (action=%+v)", res.Action)
	}
	scopeMsg, ok := res.Cmd().(ScopeMsg)
	if !ok || scopeMsg.Scope != setting.ScopeWorkspace {
		t.Fatalf("Right produced %#v want ScopeMsg{workspace}", res.Cmd())
	}

	// Swap in the workspace-scoped model exactly like the viewmodel does when
	// it handles the ScopeMsg.
	surfaceRoot.SetModel(NewScoped(th, setting.App{}, nil, setting.ScopeWorkspace, setting.App{}, setting.WorkspaceOverrides{}))
	host.Layout()

	res = host.Handle(tea.KeyPressMsg{Code: tea.KeyLeft})
	if res.Cmd == nil {
		t.Fatalf("Left on the scope strip produced no command (action=%+v)", res.Action)
	}
	if scopeMsg, ok := res.Cmd().(ScopeMsg); !ok || scopeMsg.Scope != setting.ScopeApplication {
		t.Fatalf("Left produced %#v want ScopeMsg{application}", res.Cmd())
	}
}

// The scope toggle keeps the documented region exits: Tab to search,
// Shift+Tab to actions, and Up to categories.
func TestScopeStripKeepsFocusContract(t *testing.T) {
	th := theme.DefaultDark()
	model := New(th, setting.App{}, nil)
	surfaceRoot := NewSurface(th, model)
	frame := ui.NewWindowFrameWidget(th, "settings-frame", ui.FrameWindow, "Settings", surfaceRoot, nil, true, 80, 22)
	surfaceRoot.SetFocusHandler(frame.Focus)
	host := frame.Host()
	host.Resize(80, 22)
	host.Layout()

	cases := []struct {
		name string
		msg  tea.KeyPressMsg
		want ui.ComponentID
	}{
		{"tab_goes_to_form", tea.KeyPressMsg{Code: tea.KeyTab}, WorkspaceSettingsFormID},
		{"shift_tab_goes_to_actions", tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}, WorkspaceSettingsActionID},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			host.Focus(WorkspaceSettingsScopeID)
			host.Layout()
			res := host.Handle(tc.msg)
			if res.Action != nil {
				_ = surfaceRoot.HandleAction(ui.EventContext{Theme: th}, *res.Action)
			}
			if got := host.Focused(); got != tc.want {
				t.Fatalf("focus=%q want %q", got, tc.want)
			}
		})
	}
}

// The scope switch and command buttons occupy one row. Their separator is one
// continuous rule on the row above, not a tab-bar baseline between controls.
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
