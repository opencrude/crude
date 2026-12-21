package viewmodel

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/types/conversation"
	"crude/workspace"
)

// Run only through scripts/tuishot with this isolated test binary. All
// pointer/key behavior is production; F7 changes theme and F9 verifies/exits.
func TestMainPaneVisualAcceptance(t *testing.T) {
	mode := os.Getenv("CRUDE_VISUAL_MAIN_PANES")
	if mode != "1" && mode != "restore" && mode != "close" {
		t.Skip("dedicated sequential terminal capture")
	}
	app, ws := newRealShellApp(t)
	defer ws.Close()
	app.Tree.Visible = false
	for _, id := range []string{"Alpha", "Beta"} {
		if mode == "close" && id == "Beta" {
			break
		}
		sess := workspace.NewSession(id, t.TempDir(), nil, nil)
		app.ws.SessionsByAgent()[id] = sess
		app.AddOrchestrator(id)
		app.ws.AgentMgr().Node(id).Label = id
		app.ws.AgentMgr().Node(id).State.Messages.AppendMessage(conversation.Message{Role: conversation.RoleAssistant, Content: "This is " + id + ". Drag my tab to an edge to split, or to the middle to join a group. My conversation and draft stay mine.", Time: time.Now()})
		app.syncAgentMessages(id, false)
		app.composer.input.SetInput(id + " draft stays with this session")
	}
	for name, text := range map[string]string{
		"main.go":  "package main\n\n// Drag tabs. The shaded target previews the exact landing pane.\nfunc main() {\n\tprintln(\"Independent editor, shared shell\")\n}\n",
		"notes.md": "# Main view panes\n\n- Drag to left, right, top or bottom\n- Drop in the middle to merge tabs\n- Ctrl+Alt+L / D: empty pane\n- Alt+[ / ]: focus previous / next pane\n- Open File or New Session in an empty pane\n- The plus remains reachable when tabs overflow\n",
	} {
		if err := os.WriteFile(filepath.Join(app.ws.RootPath(), name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	switch mode {
	case "close":
		runAppCommand(t, app, app.launcherNewSession())
		app.AgentView.ActiveNode().Label = "Empty"
		app.syncAgentWindowTabs()
		openEditorTabs(t, app, "main.go")
	case "restore":
		app.minimizeAgent("Alpha")
		for id, title := range map[string]string{"saved-a": "Review changes", "saved-b": "Fix terminal resize"} {
			seedWorkspaceSession(t, app, id, title)
			saveAgentHistory(t, app, id, title, "Reviewed the changes", "completed")
		}
		app.workspaces.sessions.stale = true
	default:
		openEditorTabs(t, app, "main.go", "notes.md")
	}
	model := &mainPaneVisualModel{App: app, t: t}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
	if mode == "close" && (app.Win.TabCount() != 1 || ws.AgentMgr.Count() != 1 ||
		app.activeAgentTabID() != "Alpha" || app.composer.input.Value() != "Alpha draft stays with this session") {
		t.Fatal("expected only Alpha with the original draft after both closes")
	}
}

type mainPaneVisualModel struct {
	captureShell
	t     *testing.T
	light bool
}

func (m *mainPaneVisualModel) Init() tea.Cmd {
	if os.Getenv("CRUDE_VISUAL_MAIN_PANES") == "restore" {
		return tea.Batch(m.App.Init(), m.App.probeTerminalImages())
	}
	return tickCmd()
}
func (m *mainPaneVisualModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF7:
			m.light = !m.light
			preset := "dark"
			if m.light {
				preset = "light"
			}
			m.App.ApplyThemePreset(preset)
			return m, nil
		case tea.KeyF9:
			if m.App.rootHost.HasPointerCapture() {
				m.t.Error("capture left armed")
			}
			if m.App.FocusStack.Top() == FocusTabBar {
				m.t.Error("tab operation retained strip focus")
			}
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
