package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/termdock"
	"crude/tui/window"
	"crude/types/setting"
	"crude/workspace"
)

// TestAgentMenusVisualAcceptance is the native capture of the tab rail's
// Agents section, its searchable submenus, the chat input menu, the palette
// and the Appearance page. Keys: F2 tab menu, F3 New agent with, F4 Restore
// agent, F5 chat input menu, F6 Appearance, F7 rename, F8 Workspace,
// F9 quit. Ctrl+Alt+P opens the
// palette on the active editor.
func TestAgentMenusVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_AGENT_MENUS") != "1" {
		t.Skip("dedicated sequential native capture")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "notes.md"), []byte("# Notes\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1", func(w *workspace.Workspace) {
		settings := w.AppDefaults()
		settings.UI.ShowIcons, settings.UI.UseNerdFont = new(true), new(true)
		w.SetAppDefaults(settings)
	})
	sh := newRemoteJourneyShell(t, runtime, root)
	app := sh.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	minimized := remoteJourneyCreate(t, sh)
	agent := remoteJourneyCreate(t, sh)
	app.minimizeAgent(minimized)
	if _, err := app.openEditorTab(filepath.Join(root, "notes.md")); err != nil {
		t.Fatal(err)
	}
	model := &agentMenusVisualModel{App: app, agent: agent}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if model.failure != nil {
		t.Fatal(model.failure)
	}
}

type agentMenusVisualModel struct {
	captureShell
	agent   string
	failure error
}

func (m *agentMenusVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	key, ok := msg.(tea.KeyPressMsg)
	if !ok {
		_, cmd := m.App.Update(msg)
		return m, cmd
	}
	tabMenu := func() tea.Cmd {
		m.App.closeContextMenu()
		tab := m.App.Win.TabByTitle(m.App.agentTabTitle(m.agent))
		if tab == nil {
			m.failure = fmt.Errorf("agent tab is missing")
			return nil
		}
		x, y, ok := visualTabPoint(m.App, tab.ID)
		if !ok {
			m.failure = fmt.Errorf("agent tab is not painted")
			return nil
		}
		_, cmd := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
		return cmd
	}
	openRow := func(label string) tea.Cmd {
		cmd := tabMenu()
		menu := m.App.LastContextMenu
		for range menu.FlatItems {
			if paneMenuLabel(menu) == label {
				code := tea.KeyRight
				if label == "Rename agent…" {
					code = tea.KeyEnter
				}
				_, right := m.App.Update(tea.KeyPressMsg{Code: code})
				return tea.Batch(cmd, right)
			}
			_, _ = m.App.Update(tea.KeyPressMsg{Code: tea.KeyDown})
		}
		m.failure = fmt.Errorf("the tab menu has no %q row", label)
		return cmd
	}
	switch key.Code {
	case tea.KeyF2:
		return m, tabMenu()
	case tea.KeyF3:
		return m, openRow("New agent with")
	case tea.KeyF4:
		return m, openRow("Restore agent")
	case tea.KeyF5:
		m.App.closeContextMenu()
		if tab := m.App.Win.TabByTitle(m.App.agentTabTitle(m.agent)); tab != nil {
			m.App.Win.SwitchTo(m.App.Win.IndexOf(tab.ID))
			m.App.handleTabSwitch()
		}
		m.App.composer.input.SetInput("Review the notes")
		m.App.paintShellFrame()
		r := m.App.composer.rect
		_, cmd := m.App.Update(tea.MouseClickMsg{X: r.X + 3, Y: r.Y + 1, Button: tea.MouseRight})
		if m.App.LastContextMenu == nil || m.App.LastContextMenu.Title != "Input" {
			m.failure = fmt.Errorf("the chat input menu did not open")
		}
		return m, cmd
	case tea.KeyF6:
		m.App.closeContextMenu()
		m.App.openSettingsAt(setting.ScopeApplication, settingsui.Page("appearance"), "")
		return m, nil
	case tea.KeyF7:
		return m, openRow("Rename agent…")
	case tea.KeyF8:
		m.App.toggleWorkspacePanel(termdock.PanelWorkspace)
		return m, nil
	case tea.KeyF9:
		return m, tea.Quit
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}

// visualTabPoint finds a painted tab cell without failing the running TUI.
func visualTabPoint(app *App, tab window.TabID) (int, int, bool) {
	g := app.panes.layout.groups[app.Win.GroupOf(tab)]
	if g == nil {
		return 0, 0, false
	}
	r, ok := app.screenRectOf(g.tabs.ID())
	if !ok {
		return 0, 0, false
	}
	for x := r.X; x < r.X+r.W; x++ {
		if _, index := app.paneRailAt(x, r.Y); index == app.Win.IndexOf(tab) {
			return x, r.Y, true
		}
	}
	return 0, 0, false
}
