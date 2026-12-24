package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"golang.org/x/term"

	"crude/core/coreprotocol"
	"crude/tui/screens/updatework"
)

// TestUpdateWorkVisualAcceptance shows the list of running work that blocks
// Restart to update. F4 asks for the restart and publishes fourteen items in
// three workspaces, F5 checks the list, then the capture moves to the search
// (Tab), types a query and F6 checks the result. F7 forces the restart and
// checks the note.
// F9 exits. The evidence file reads "PASS update work".
func TestUpdateWorkVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_UPDATE_WORK") != "1" {
		t.Skip("dedicated native capture")
	}
	if _, _, err := term.GetSize(int(os.Stdout.Fd())); err != nil {
		t.Fatal(err)
	}
	app, w := newUpdateApp(t, coreprotocol.UpdateStatus{State: coreprotocol.UpdateReady, Current: "v1.0.0", Latest: "v1.1.0", Program: "/installed/crude"})
	w.status.Carrier = "local"
	app.ws = w.Workspace
	ws := wsOf(app)
	ws.Logger = stubLogger{}
	nerd := true
	settings := ws.AppDefaults()
	settings.UI.UseNerdFont, settings.UI.ShowIcons = &nerd, &nerd
	ws.SetAppDefaults(settings)
	restrictSyntheticFixture(t, app, t.TempDir())
	app.ws = w
	app.ApplyThemePreset("dark")
	w.root = filepath.Join(t.TempDir(), "crude")
	model := &updateWorkVisual{App: app, port: w}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil || model.failure != nil || model.checks != 3 {
		t.Fatalf("update work capture: checks=%d failure=%v error=%v", model.checks, model.failure, err)
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, []byte("PASS update work\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
}

type updateWorkVisual struct {
	captureShell
	port    *updateTestWorkspace
	checks  int
	failure error
}

func (*updateWorkVisual) Init() tea.Cmd { return tickCmd() }

func visualUpdateBlockers(root string) []coreprotocol.UpdateBlocker {
	blockers := []coreprotocol.UpdateBlocker{
		{Kind: coreprotocol.UpdateBlockAgent, Root: root, ID: "a1", Name: "Amber", Detail: "Working, 2 subagents working"},
		{Kind: coreprotocol.UpdateBlockAgent, Root: root, ID: "a2", Name: "Errand", Detail: "Updating memory"},
		{Kind: coreprotocol.UpdateBlockTerminal, Root: root, ID: "t1", Name: "Terminal 2", Detail: "Running go."},
		{Kind: coreprotocol.UpdateBlockTerminal, Root: root, ID: "t2", Name: "Dev server", Detail: "Running node."},
	}
	for i, name := range []string{"Basil", "Cedar", "Dahlia", "Elm", "Fern", "Ginger", "Hazel"} {
		detail := "Working"
		if i%2 == 1 {
			detail = "1 background command"
		}
		blockers = append(blockers, coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockAgent, Root: "/work/site", ID: "s" + name, Name: name, Detail: detail})
	}
	return append(blockers,
		coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockTerminal, Root: "/work/site", ID: "st", Name: "Build server", Detail: "Running make."},
		coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockAgent, Root: "/work/notes", ID: "n1", Name: "Iris", Detail: "Goal active"},
		coreprotocol.UpdateBlocker{Kind: coreprotocol.UpdateBlockWindow, Name: "Disconnected window", Detail: "A Crude window disconnected. Reopen it or wait 2 minutes for the reconnect period to end."},
	)
}

func (m *updateWorkVisual) check(wants ...string) tea.Cmd {
	frame := ansi.Strip(m.App.View().RenderContent())
	m.checks++
	for _, want := range wants {
		if !strings.Contains(frame, want) {
			m.failure = fmt.Errorf("check %d: the list does not show %q:\n%s", m.checks, want, frame)
			return tea.Quit
		}
	}
	return nil
}

func (m *updateWorkVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF4:
			cmd := m.App.executePaletteCommand("update.restart")
			m.port.update.Restart, m.port.update.RestartID = coreprotocol.UpdateRestartWaiting, "visual"
			m.port.update.Blockers = visualUpdateBlockers(m.port.root)
			m.port.update.Waiting = fmt.Sprintf("Waiting for %d items of running work.", len(m.port.update.Blockers))
			return m, tea.Batch(cmd, m.App.syncUpdate())
		case tea.KeyF5:
			return m, m.check("Restart to update", "This work is still running.", "Amber", "Inspect", "Force Update Now", "Cancel Update", "Search running work")
		case tea.KeyF6:
			return m, m.check("Build server", "Running make.")
		case tea.KeyF7:
			// The same message the Force Update Now button sends.
			owner := m.App.updateUI.restart.owner
			if owner == nil {
				m.failure = fmt.Errorf("the list closed before Force Update Now")
				return m, tea.Quit
			}
			_, cmd := m.App.Update(updatework.ActionMsg{Screen: owner.screen, Action: updatework.ActionForce})
			return m, tea.Batch(cmd, m.check("Stopping the work"))
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
