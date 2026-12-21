package viewmodel

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/lsp/lspclient/lspclienttest"
	"crude/tui/screens/termdock"
	"crude/types/insight"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/workspace"
)

type connectedPendingCleanup struct{ done chan struct{} }

func (*connectedPendingCleanup) Error() string                  { return "server shutdown timed out" }
func (c *connectedPendingCleanup) CleanupDone() <-chan struct{} { return c.done }
func (*connectedPendingCleanup) CleanupResult() error           { return nil }

// The real connected shell must show a core refusal after the actual Problems
// link is clicked. The fake server never creates or stops an OS process.
func TestConnectedProblemsRestartReportsRetainedShutdown(t *testing.T) {
	for _, size := range []struct{ width, height int }{{160, 40}, {80, 24}} {
		t.Run(fmt.Sprintf("%dx%d", size.width, size.height), func(t *testing.T) {
			connectedProblemsRestart(t, size.width, size.height)
		})
	}
}

func connectedProblemsRestart(t *testing.T, width, height int) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "main.go")
	if err := os.WriteFile(path, []byte("package main\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module example.test\n\ngo 1.22\n"), 0600); err != nil {
		t.Fatal(err)
	}
	executable, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	pending := &connectedPendingCleanup{done: make(chan struct{})}
	defer func() {
		select {
		case <-pending.done:
		default:
			close(pending.done)
		}
	}()
	provider := &lspclienttest.Runtime{StopErr: pending}
	var owned *workspace.Workspace
	runtime := remoteJourneyRuntime(t, "http://unused.invalid", func(w *workspace.Workspace) {
		owned = w
		w.LSPMgr.SetRuntime(provider)
		settings := w.AppDefaults()
		settings.LSP = setting.DefaultLSP()
		settings.LSP.AutoDetect = false
		settings.LSP.Languages = map[string]setting.LSPLanguage{"go": {Enabled: true, Command: executable, RootMarkers: []string{"go.mod"}}}
		w.SetAppDefaults(settings)
		grantSemanticFixture(t, w)
	})
	shell := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{shell}
	liveTestOpen(t, shell.app, path)
	shell.app.Update(tea.WindowSizeMsg{Width: width, Height: height})
	remoteJourneyUntil(t, shells, func() bool {
		return len(provider.Snapshot()) == 1 && shell.app.ws.LSPMgr().ServerReady()
	})
	health := owned.LSPMgr.ServerHealthSnapshots()
	if len(health) != 1 || !owned.LSPMgr.StopServer(health[0].ID) {
		t.Fatal("the fake server could not enter its failed shutdown")
	}
	remoteJourneyUntil(t, shells, func() bool {
		health := shell.app.ws.LSPMgr().ServerHealthSnapshots()
		return len(health) == 1 && strings.Contains(health[0].Error, "teardown is unverified")
	})
	app := shell.app
	app.toggleWorkspacePanel(termdock.PanelProblems)
	app.paintShellFrame()
	label := app.problemsModel().Status.ActionLabel
	if !strings.HasPrefix(label, "Restart ") {
		t.Fatalf("the failed server has no restart action: %q", label)
	}
	clickProblemsAction(t, app, label)
	remoteJourneyUntil(t, shells, func() bool {
		return strings.Contains(strings.Join(notificationSummaries(app), " "), "could not confirm")
	})
	var footer []string
	for _, segment := range app.footerHelpSegments() {
		footer = append(footer, segment.Text)
	}
	if !strings.Contains(strings.Join(footer, " "), "Restart blocked. See Workspace.") {
		t.Fatalf("the failure is not visible at the action: %q", footer)
	}
	app.paintShellFrame()
	if line := rowText(app, app.height-1); !strings.Contains(line, "Restart blocked. See Workspace.") {
		t.Fatalf("the shell did not paint the restart result: %q", line)
	}
	if len(provider.Snapshot()) != 1 {
		t.Fatal("the rejected restart created another server")
	}
	close(pending.done)
	remoteJourneyUntil(t, shells, func() bool {
		health := shell.app.ws.LSPMgr().ServerHealthSnapshots()
		return len(health) == 1 && health[0].Status == "Stopped" &&
			shell.app.ws.LSPMgr().ProjectInsights().Language.Action == insight.LanguageActionStartServer
	})
	clickProblemsAction(t, app, app.problemsModel().Status.ActionLabel)
	remoteJourneyUntil(t, shells, func() bool {
		clients := provider.Snapshot()
		return len(clients) == 2 && len(clients[1].Snapshot()) > 0 && app.ws.LSPMgr().ServerReady()
	})
}

func clickProblemsAction(t *testing.T, app *App, label string) {
	t.Helper()
	app.paintShellFrame()
	x, y := -1, -1
	for row := 0; row < app.height; row++ {
		text := []rune(rowText(app, row))
		if at := strings.Index(string(text), label); at >= 0 {
			x, y = len([]rune(string(text)[:at])), row
			break
		}
	}
	if x < 0 {
		t.Fatalf("the restart action is not visible: %q", label)
	}
	_, command := app.Update(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
	runAppCommand(t, app, command)
}

// TestProblemsRestartVisualAcceptance uses the real shell and terminal input,
// with an inert server fixture. The capture driver opens Problems with F2 and
// activates its restart link before F9 verifies the visible response.
func TestProblemsRestartVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_PROBLEMS_RESTART") != "1" {
		t.Skip("dedicated native capture")
	}
	app, ws := newRealShellApp(t)
	root := ws.RootPath
	restrictFixture(t, ws)
	openEditorTabs(t, app, "main.go")
	app.Tree.Visible = true
	path := filepath.Join(root, "main.go")
	warning := insight.Diagnostics{
		ID: "visual-warning", State: insight.Current, Freshness: insight.FreshCurrent,
		Diagnostics: []insight.LSPDiagnostic{{Line: 3, Severity: insight.DiagWarning, Message: "Check this declaration.", Source: "fixture"}},
	}
	service := &diagnosticFixtureService{LSPService: app.ws.LSPMgr(), facts: map[string]insight.Diagnostics{path: warning},
		generation: "visual-problems", version: 1}
	fixture := &refusedRestartFixture{coverageFixture: &coverageFixture{LSPService: service}}
	fixture.insights = insight.ProjectInsights{Language: insight.LanguageServiceStatus{
		State: insight.LanguageFailed, Label: "Language server failed",
		Message: "Crude could not confirm that gopls stopped. Open Workspace for details.",
		Action:  insight.LanguageActionRestartServer, ActionLabel: "Restart gopls",
	}}
	fixture.servers = []statuscenter.LSPServerHealth{
		{ID: "go", Name: "gopls", Error: "shutdown timed out"},
		{ID: "json", Name: "json", Error: "shutdown timed out"},
	}
	app.ws = &diagnosticFixtureWorkspace{Workspace: app.ws, service: fixture, root: root}
	app.applyLSPDiagnostics(path, warning)
	model := &problemsRestartVisual{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	restore := installDetachedMessageSinkForTest(app, program.Send)
	defer restore()
	_, err := program.Run()
	app.StopAsyncIO()
	if err != nil || !model.sawResult || !model.sawFeedback {
		t.Fatalf("restart capture: result=%v feedback=%v error=%v", model.sawResult, model.sawFeedback, err)
	}
	if path := os.Getenv("CRUDE_CAPTURE_EVIDENCE"); path != "" {
		if err := os.WriteFile(path, fmt.Appendln(nil, "PASS problems restart"), 0600); err != nil {
			t.Fatal(err)
		}
	}
}

type problemsRestartVisual struct {
	captureShell
	sawResult, sawFeedback bool
}

func (*problemsRestartVisual) Init() tea.Cmd { return tickCmd() }

func (m *problemsRestartVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.App.toggleWorkspacePanel(termdock.PanelProblems)
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	if result, ok := msg.(failedServerRestartResult); ok && len(result.failures) > 0 {
		m.sawResult = true
		for _, segment := range m.App.footerHelpSegments() {
			m.sawFeedback = m.sawFeedback || strings.Contains(segment.Text, "Restart blocked. See Workspace.")
		}
	}
	return m, cmd
}
