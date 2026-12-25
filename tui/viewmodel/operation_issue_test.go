package viewmodel

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/internal/clientstate"
	"crude/workspace/workstatus"

	"crude/tui/editor"
	"crude/tui/screens/operationissue"
	"crude/tui/surface"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace"

	tea "charm.land/bubbletea/v2"
)

func paintedOperationIssue(t *testing.T, app *App) string {
	t.Helper()
	fw := app.windowManager.Window(string(ui.OverlayOperationIssue))
	if fw == nil {
		t.Fatal("actionable recovery dialog was not opened")
	}
	frame, ok := fw.Content.(*ui.WindowFrameWidget)
	if !ok {
		t.Fatal("recovery is not a native WindowFrame")
	}
	w, h := fw.Size()
	frame.Host().Resize(w, h)
	frame.Host().Layout()
	buf := surface.NewCellBuffer(w, h)
	frame.Host().Paint(buf)
	return bufferPlain(buf)
}

func TestOperationFailurePromptExplainsReasonWithoutLauncherAnnotation(t *testing.T) {
	for _, size := range [][2]int{{160, 40}, {80, 24}} {
		app := newTestAppWithLauncher(t)
		app.width, app.height = size[0], size[1]
		wsOf(app).Status = workstatus.New(nil, &testLogger{})
		t.Cleanup(wsOf(app).Status.Close)
		app.registerOverlayHandlers()
		runAppCommand(t, app, app.launcherNewSession()) // no configured backend
		painted := paintedOperationIssue(t, app)
		for _, want := range []string{"Session could not be created", "Session configuration is unavailable", "Close"} {
			if !strings.Contains(painted, want) {
				t.Fatalf("missing %q in recovery:\n%s", want, painted)
			}
		}
		for _, unwanted := range []string{"Open Settings", "Review the error above", "No retry runs automatically", "Crude is still available"} {
			if strings.Contains(painted, unwanted) {
				t.Fatalf("unexpected %q in recovery dialog:\n%s", unwanted, painted)
			}
		}
		app.paintShellFrame()
		for _, forbidden := range []string{"could not be created", "Open Notices", "unavailable"} {
			if strings.Contains(bufferPlain(app.mainSurf.Buffer()), forbidden) {
				t.Fatalf("launcher action was annotated with %q", forbidden)
			}
		}
		notices := app.ws.Status().Notifications(false)
		if len(notices) != 1 || !strings.Contains(notices[0].Detail, "Session configuration is unavailable") {
			t.Fatal("recovery did not independently register its notice")
		}
		if !app.handlePopupClickOutside(tea.MouseClickMsg{X: 0, Y: 0, Button: tea.MouseLeft}) {
			t.Fatal("modal allowed an underlying launcher action")
		}
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		drainLauncherCommands(app, cmd)
		if app.overlayHost.IsOpen(ui.OverlayOperationIssue) || app.ws.AgentMgr().Count() != 0 || app.launcher.screen == nil {
			t.Fatal("default Close changed session or launcher state")
		}
	}
}

func TestWorkspaceSwitchOffersToCopyTheDraftThatDidNotSave(t *testing.T) {
	app := newTestAppWithLauncher(t)
	wsOf(app).Status = workstatus.New(nil, &testLogger{})
	t.Cleanup(wsOf(app).Status.Close)
	configureComposerDraftTest(t, app)
	var copied string
	t.Cleanup(installAsyncClipboardBackendForTest(app, clipboardAsyncBackend{writeText: func(text string) error {
		copied = text
		return nil
	}}))
	dir := t.TempDir()
	app.ActiveSession = workspace.NewSession("visible", dir, nil, nil)
	app.composer.input.SetInput("visible draft")
	other := workspace.NewSession("other", dir, nil, nil)
	owner := app.composer.draftOwner(other)
	draft := app.composer.input.NewDraft()
	draft.SetInput("unsent text from the other session")
	owner.input = &draft
	c := app.composer.draftClient
	r := owner.record
	if _, err := r.load(c); err != nil {
		t.Fatal(err)
	}
	if _, err := c.store.Save(t.Context(), clientstate.Put{ClientID: c.attachment.ClientID, Epoch: c.attachment.Epoch, RequestID: "other-save", Key: r.key,
		Draft: clientstate.Draft{Text: "the saved text"}}); err != nil {
		t.Fatal(err)
	}
	flush, err := app.prepareRemoteDraftFlush()
	if err != nil {
		t.Fatal(err)
	}
	err = flush()
	if !errors.Is(err, clientstate.ErrConflict) {
		t.Fatalf("want save conflict, got %v", err)
	}
	app.workspaces.attachPending = true
	app.applyRemoteWorkspace(remoteWorkspaceReadyMsg{owner: app.ws, err: err})
	painted := paintedOperationIssue(t, app)
	if !strings.Contains(painted, "Crude could not save a draft.") ||
		!strings.Contains(painted, "Copy the draft before you close this Crude window.") ||
		!strings.Contains(painted, "Copy draft text") ||
		strings.Contains(painted, "Your text stays") || strings.Contains(painted, "clientstate:") {
		t.Fatal(painted)
	}
	notices := app.ws.Status().Notifications(false)
	if len(notices) != 1 || !strings.Contains(notices[0].Detail, clientstate.ErrConflict.Error()) {
		t.Fatal("the technical error was not saved in Notices")
	}
	if strings.Contains(notices[0].Detail, draft.Value()) || copied != "" {
		t.Fatal("the draft text left the editor without a copy request")
	}
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyLeft})
	runAppCommand(t, app, cmd)
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if copied != draft.Value() || app.composer.input.Value() != "visible draft" || app.workspaces.attachPending {
		t.Fatalf("copy recovered the wrong text or changed the workspace: %q", copied)
	}
	saved, err := c.store.Load(c.attachment.ClientID, c.attachment.Epoch, r.key)
	if err != nil || saved.Draft.Text != "the saved text" {
		t.Fatalf("copy overwrote the saved version: %q, %v", saved.Draft.Text, err)
	}
}

func TestStartupIssuesWaitForSizeAndRemainActionable(t *testing.T) {
	app := newTestAppWithLauncher(t)
	app.width, app.height = 0, 0
	wsOf(app).QueueStartupIssue(statuscenter.OperationIssue{Title: "Account setup required", Summary: "Selected connection unavailable", Detail: `account "5c7eb662d2f8abcca6eeeb1cf1acbc50" not found`, Guidance: "Add an account and review Main Agent.", Target: statuscenter.RepairAccounts})
	app.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	text := paintedOperationIssue(t, app)
	if strings.Contains(text, "5c7eb662d2f8abcca6eeeb1cf1acbc50") || !strings.Contains(text, "Add account") || !strings.Contains(text, "Details") {
		t.Fatal(text)
	}
	app.Update(operationissue.ActionMsg{Screen: app.issues.owner.screen, Action: "repair"})
	if app.activeSettingsPage() == nil {
		t.Fatal("startup account repair did not open Settings")
	}
	if app.ws.AgentMgr().Count() != 0 {
		t.Fatal("repair action implicitly launched a session")
	}
}

func TestStartupResumeMissingSessionShowsPromptWithoutLeavingShell(t *testing.T) {
	fixtureHome := t.TempDir()
	t.Setenv("HOME", fixtureHome)
	t.Setenv("USERPROFILE", fixtureHome)
	app := newTestAppWithLauncher(t)
	wsOf(app).RootPath = t.TempDir()
	wsOf(app).SetBackendConfig(testAccountConfig(), t.TempDir())
	app.ws.SetEventSender(noopEventSender{})
	// The resume runs off Update; its failure returns as a message. A local
	// and a connected shell now tell the same thing: the saved session is
	// gone, with the reason in the details.
	_, cmd := app.Update(statuscenter.ResumeStartupMsg{SessionID: "missing-session"})
	runAppCommand(t, app, cmd)
	notes := strings.Join(notificationSummaries(app), "\n")
	if !strings.Contains(notes, "The saved session was not found") || strings.Contains(notes, "session database unavailable") {
		t.Fatalf("missing session notice: %s", notes)
	}
	if app.launcher.screen == nil || app.ws.AgentMgr().Count() != 0 {
		t.Fatal("startup resume failure left unusable shell")
	}
}

func TestNetworkRecoveryOpensPaintedNetworkForm(t *testing.T) {
	app := newTestAppWithLauncher(t)
	app.presentOperationIssue(statuscenter.OperationIssue{Title: "Network needs repair", Summary: "Outbound requests blocked", Detail: "invalid policy", Target: statuscenter.RepairNetwork})
	app.Update(operationissue.ActionMsg{Screen: app.issues.owner.screen, Action: "repair"})
	fw := app.activeSettingsPage()
	if fw == nil {
		t.Fatal("repair did not open Settings")
	}
	frame := settingsHostForTest(app, fw)
	w, h := app.width, app.height
	buf := surface.NewCellBuffer(w, h)
	frame.Paint(buf)
	if text := bufferPlain(buf); !strings.Contains(text, "Stop connecting after") {
		t.Fatalf("network recovery opened blank/wrong form:\n%s", text)
	}
}

func TestConfigRepairLoadsOffUIAndPreservesOriginalBytes(t *testing.T) {
	app := newTestAppWithLauncher(t)
	app.editor.buffers = editor.NewBufferManager()
	path := filepath.Join(t.TempDir(), "config.json")
	raw := []byte(`{"accounts":{`)
	if err := os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	app.presentOperationIssue(statuscenter.OperationIssue{Title: "Configuration needs repair", Summary: "Saved configuration could not load.", Detail: "unexpected end of JSON input", Guidance: "Correct the syntax, save, then restart.", Target: statuscenter.RepairConfigFile, Path: path})
	old := app.issues.owner.screen
	_, cmd := app.Update(operationissue.ActionMsg{Screen: old, Action: "repair"})
	if app.EditorState.ActiveView != "" || cmd == nil {
		t.Fatal("config load did not stay command-owned")
	}
	drainLauncherCommands(app, cmd)
	if app.EditorState.ActiveView != path || app.EditorState.Editor.Value() != string(raw) {
		t.Fatal("repair did not open the exact malformed config")
	}
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != string(raw) {
		t.Fatal("opening repair rewrote original config")
	}
	app.presentOperationIssue(statuscenter.OperationIssue{Title: "Later failure", Summary: "Current issue", Detail: "new reason", Target: statuscenter.RepairSettings})
	app.Update(operationissue.ActionMsg{Screen: old, Action: "close"})
	if app.issues.owner == nil || app.issues.owner.screen.Issue().Title != "Later failure" {
		t.Fatal("stale action dismissed a newer recovery prompt")
	}
}
