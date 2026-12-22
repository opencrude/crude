package viewmodel

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/prompthistory"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/screens/findinfiles"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/memorybrowser"
	settingsui "crude/tui/screens/settingspages"
	"crude/tui/screens/termdock"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/types/usertext"
	"crude/workspace"
	"crude/workspace/fileio"
	"crude/workspace/localhistory"
)

func TestIncognitoClearAfterBillingFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"message":"Add usage credits.","type":"api_error"}}`))
	}))
	defer server.Close()
	root := t.TempDir()
	var dir string
	runtime := remoteJourneyRuntime(t, server.URL, func(w *workspace.Workspace) {
		dir = w.WorkspaceDir
		config := w.AppDefaults()
		config.UI.SessionClear.KeepBoard = true
		config.UI.SessionClear.KeepMemory = true
		w.SetAppDefaults(config)
	})
	shell := newRemoteJourneyShell(t, runtime, root)
	app := shell.app
	other := remoteJourneyCreate(t, shell)
	originalGroup := app.Win.ActiveGroup()
	agent := remoteJourneyCreate(t, shell)
	id := app.ActiveSession.SessionID
	group := app.Win.SplitGroup(app.Win.ActiveGroup(), ui.Horizontal, false)
	tab := app.Win.TabByTitle(app.agentTabTitle(agent))
	if group == 0 || tab == nil || !app.Win.MoveTabToGroup(tab.ID, group, 0) {
		t.Fatal("could not move the agent into its own split")
	}
	app.focusMainGroup(group)
	send := func(text string) {
		app.setFocusInput()
		app.composer.input.SetInput(text)
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd)
	}
	send("/incognito")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.incognitoAgent(agent) })
	send("private test")
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.ws.AgentTurnActive(agent) && strings.Contains(ansi.Strip(app.View().RenderContent()), "Turn failed")
	})
	peer := newRemoteJourneyShell(t, runtime, root)
	_, err := peer.app.ws.(shellport.SessionCleaner).PreviewSessionClear(t.Context(), id)
	if err == nil || !strings.Contains(usertext.Reason(err), "Incognito") {
		t.Errorf("a different window must get an actionable refusal: %v, %q", err, usertext.Reason(err))
	}
	peer.app.showSessionClearPreview(sessionClearPreviewMsg{owner: peer.app.ws, generation: peer.app.workspaces.switchGen.Load(), err: err})
	if text := paintedOperationIssue(t, peer.app); !strings.Contains(text, "Use /clear in the window") || strings.Contains(text, "session_clear_") {
		t.Fatalf("private refusal was blank or showed technical text:\n%s", text)
	}
	for _, w := range []int{171, 40} {
		paneJourneySize(app, w, 24)
		send("/clear")
		view := ansi.Strip(app.View().RenderContent())
		if !app.overlayHost.IsOpen(sessionClearOverlay) || !strings.Contains(view, "Incognito agent") ||
			!strings.Contains(view, "Cancel") || !strings.Contains(view, "Clear") || strings.Contains(view, "Keep:") {
			t.Fatalf("width %d: missing private review:\n%s", w, view)
		}
		if w == 171 {
			paneJourneyKey(app, tea.KeyEnter, 0)
			if app.overlayHost.IsOpen(sessionClearOverlay) || !app.incognitoAgent(agent) {
				t.Fatal("default choice must cancel and preserve the private agent")
			}
		}
	}
	paneJourneyKey(app, tea.KeyRight, 0)
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd, func(msg tea.Msg) {
		if result, ok := msg.(sessionClearedMsg); ok && result.err != nil {
			t.Fatal(result.err)
		}
	})
	remoteJourneyUntil(t, []remoteJourneyShell{shell, peer}, func() bool {
		return app.ws.SessionsByID()[id] == nil && peer.app.ws.SessionsByID()[id] == nil &&
			app.ActiveSession != nil && app.ActiveSession.SessionID != id && app.ActiveSession.AgentID != other
	})
	fresh := app.ActiveSession
	if !fresh.Incognito || fresh.AgentID == agent || fresh.RetainPrompts() || app.Win.ActiveGroup() != group ||
		app.Win.ActiveTab() == nil || app.Win.ActiveTab().Title != app.agentTabTitle(fresh.AgentID) ||
		strings.Contains(ansi.Strip(app.View().RenderContent()), "private test") || app.composer.input.Value() != "" {
		t.Fatal("clear did not replace the private agent with a blank Incognito agent in its pane")
	}
	if app.Win.GroupTabByTitle(originalGroup, app.agentTabTitle(other)) == nil || app.Win.GroupTabCount(group) != 1 {
		t.Fatal("clear removed the other pane or left the old agent tab open")
	}
	for _, suffix := range []string{"", ".db", ".db-wal", ".db-shm"} {
		if _, err := os.Stat(filepath.Join(dir, "sessions", id+suffix)); !os.IsNotExist(err) {
			t.Errorf("private session storage %q survived: %v", suffix, err)
		}
	}
}

func TestClearReplacementFailureIsNotASecondDelete(t *testing.T) {
	app := newTestAppWithLauncher(t)
	app.sessions.lifecyclePending = true
	app.applyRemoteSession(remoteSessionReadyMsg{
		owner: app.ws, sequence: app.sessions.lifecycleSequence,
		newAgent: newAgentRequest{incognito: true, afterClear: true},
		result:   &workspace.NewSessionResult{Error: "technical-create-failure", NeedsAccount: true},
	})
	text := paintedOperationIssue(t, app)
	if !strings.Contains(text, "Conversation cleared") || !strings.Contains(text, "new Incognito agent") ||
		!strings.Contains(text, "Add account") || strings.Contains(text, "technical-create-failure") ||
		app.sessions.lifecyclePending || app.overlayHost.IsOpen(sessionClearOverlay) {
		t.Fatalf("replacement failure lost the outcome or the safe next step:\n%s", text)
	}
}

func TestSessionClearConnectedComposerJourney(t *testing.T) {
	server := providersim.New(t)
	server.Script(providersim.Text("disposable answer"))
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat))
	shell := newRemoteJourneyShell(t, runtime, t.TempDir())
	app := shell.app
	agent := remoteJourneyCreate(t, shell)
	id := app.ActiveSession.SessionID
	app.setFocusInput()
	app.composer.input.SetInput("disposable prompt")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return !app.ws.AgentTurnActive(agent) && strings.Contains(ansi.Strip(app.View().RenderContent()), "disposable answer")
	})
	arm := func() {
		app.setFocusInput()
		app.composer.input.SetInput("/clear")
		_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, app, cmd, func(msg tea.Msg) {
			if preview, ok := msg.(sessionClearPreviewMsg); ok && preview.err != nil {
				t.Fatal(preview.err)
			}
		})
		if !app.overlayHost.IsOpen(sessionClearOverlay) {
			t.Fatalf("/clear did not open a preview:\n%s", ansi.Strip(app.View().RenderContent()))
		}
	}
	arm()
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	if app.overlayHost.IsOpen(sessionClearOverlay) || app.ws.SessionsByID()[id] == nil {
		t.Fatal("default confirmation did not cancel safely")
	}
	arm()
	app.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	_, cmd = app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd, func(msg tea.Msg) {
		if clear, ok := msg.(sessionClearedMsg); ok && clear.err != nil {
			t.Fatal(clear.err)
		}
	})
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.ws.SessionsByID()[id] == nil && app.ActiveSession != nil && app.ActiveSession.SessionID != id
	})
	if app.ActiveSession.Incognito || app.ActiveSession.AgentID == agent || app.composer.input.Value() != "" ||
		strings.Contains(ansi.Strip(app.View().RenderContent()), "disposable answer") {
		t.Fatal("clear did not open a fresh ordinary agent")
	}
	entries, err := app.ws.(shellport.PromptHistory).ListPromptHistory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if entry.SessionID == id {
			t.Fatal("cleared prompt remained in application history")
		}
	}
}

func TestPromptHistoryMenuTargetsClickedRowNotSelection(t *testing.T) {
	app, request := newMemoryBrowserTestApp(t)
	wsOf(app).Logger = &slashPointerLogger{}
	app.applyMemoryBrowserSearch(memoryBrowserCommandMessage[memoryBrowserSearchResultMsg](t, app.handleMemoryBrowserSearch(request)))
	store := prompthistory.New()
	app.SetPromptHistory(store)
	app.composer.historyPath = filepath.Join(t.TempDir(), "history.json")
	store.RecordForSession("first-project", "first", "first prompt to remove", time.Now())
	store.RecordForSession("second-project", "second", "second prompt to keep", time.Now())
	x, y, ok := presentedTextAt(app, "Prompts")
	if !ok {
		t.Fatal("Prompts tab is not visible")
	}
	questionDockClick(t, app, x, y)
	if _, _, ok := presentedTextAt(app, "Prompts"); !ok {
		t.Fatal("Prompts tab disappeared after activation")
	}
	target, ok := app.screenRectOf(memorybrowser.PromptTableID)
	if !ok {
		t.Fatal("Prompts table did not mount")
	}
	if _, _, ok := presentedTextAt(app, "first-project"); !ok {
		t.Fatal("project column does not show the first workspace")
	}
	// A desktop context click must target the row under the pointer.
	x, y = target.X+target.W-2, target.Y+2
	questionDockSend(t, app, tea.MouseMotionMsg{X: x, Y: y})
	questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	popup := app.overlayHost.Window(ui.OverlayContextMenu)
	if popup == nil {
		t.Fatal("row menu did not open on right-click")
	}
	mx, my := popup.Position()
	mw, mh := popup.Size()
	if x < mx || x >= mx+mw || y < my-1 || y > my+mh {
		t.Fatalf("menu %d,%d %dx%d detached from row at %d,%d", mx, my, mw, mh, x, y)
	}
	app.overlayHost.Close(ui.OverlayContextMenu)
	app.Update(tea.MouseClickMsg{X: target.X + 1, Y: target.Y + 2, Button: tea.MouseRight})
	if app.LastContextMenu == nil || app.LastContextMenu.Title != "Prompt" {
		t.Fatal("right click did not open row menu")
	}
	app.LastContextMenu.Sections[0].Items[1].Action()
	app.overlayHost.Close(ui.OverlayContextMenu)
	result := app.memoryBrowser.HandleAction(ui.EventContext{}, ui.Action{ID: "memorybrowser.confirm-delete"})
	runAppCommand(t, app, result.Cmd)
	got, err := prompthistory.LoadFile(app.composer.historyPath)
	if err != nil {
		t.Fatal(err)
	}
	if entries := got.Entries(); len(entries) != 1 || entries[0].SessionID != "second" {
		t.Fatalf("deleted the selected row instead of the clicked row: %+v", entries)
	}
}

func TestNoticeMenuInspectsExactAgent(t *testing.T) {
	app := newPromptFamilyApp(t)
	wsOf(app).Logger = &slashPointerLogger{}
	app.registerOverlayHandlers()
	paneJourneySize(app, 120, 40)
	const summary = "Report output failed"
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: summary, Severity: statuscenter.SeverityError,
		Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "beta", SessionID: "beta-family"}})
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	app.syncStatusOverview()
	x, y, ok := presentedTextAt(app, summary)
	if !ok {
		t.Fatalf("notice is missing from the panel:\n%s", ansi.Strip(app.View().RenderContent()))
	}
	questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	paneChooseMenu(t, app, "Inspect agent", false)
	if app.AgentView.ActiveID() != "beta" || app.termDockOwnsKeys() {
		t.Fatalf("Inspect agent selected %q; Notices has focus: %t", app.AgentView.ActiveID(), app.termDockOwnsKeys())
	}
}

func TestHistoryMenuTargetsExactSnapshot(t *testing.T) {
	app, _ := newRealShellApp(t)
	app.openWorkspaceHub(workspacehub.TabHistory)
	app.history.panel.SetTimeline("", []localhistory.Event{{ID: "one", Label: "Prior point"}, {ID: "two", Label: "Clicked point"}}, "", "")
	app.forceFrame()
	_ = app.View()
	list, ok := app.screenRectOf(historyscreen.EventsID)
	if !ok {
		t.Fatal("Local History timeline did not mount")
	}
	questionDockSend(t, app, tea.MouseClickMsg{X: list.X + 2, Y: list.Y + 1, Button: tea.MouseRight})
	clickPresentedPromptText(t, app, "Review restore")
	if app.history.screen == nil || app.history.screen.Request().SnapshotID != "two" {
		t.Fatal("row menu did not review the clicked restore point")
	}
}

func TestSearchMenuOpensClickedFile(t *testing.T) {
	app, ws := newRealShellApp(t)
	paneJourneySize(app, 90, 34)
	_, _ = app.toggleGoToFile()
	search := app.find.inFiles
	search.SetQuery(".txt")
	search.ScheduleSearch()
	a, b := filepath.Join(ws.RootPath, "alpha.txt"), filepath.Join(ws.RootPath, "beta.txt")
	if err := os.WriteFile(b, []byte("Exact file"), 0600); err != nil {
		t.Fatal(err)
	}
	app.find.inFilesRequest, app.find.inFilesGen = 1, search.Generation()
	questionDockSend(t, app, workspace.ProjectSearchCompletedMsg{Result: workspace.ProjectSearchResult{RequestID: 1, Matches: []fileio.ProjectSearchMatch{
		{Path: a, RelativePath: "alpha.txt", NameOnly: true},
		{Path: b, RelativePath: "beta.txt", NameOnly: true},
	}}})
	app.advanceReveals(time.Now().Add(revealDuration))
	x, y, ok := presentedTextAt(app, "beta.txt")
	if !ok {
		win := app.overlayHost.Window(ui.OverlayFindInFiles)
		frame := win.Content.(*ui.WindowFrameWidget)
		list, mounted := frame.Host().ScreenRect(findinfiles.ListID)
		t.Fatalf("search result is missing (list %v, mounted %t):\n%s", list, mounted, ansi.Strip(app.View().RenderContent()))
	}
	sent := make(chan tea.Msg, 8)
	defer installDetachedMessageSinkForTest(app, func(msg tea.Msg) { sent <- msg })()
	questionDockSend(t, app, tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseRight})
	if app.LastContextMenu == nil || app.LastContextMenu.Title != "Search result" {
		t.Fatal("right click did not open the search row menu")
	}
	paneChooseMenu(t, app, "Open", false)
	select {
	case msg := <-sent:
		opened, ok := msg.(paneFilesOpenedMsg)
		if !ok || opened.landing == nil || opened.landing.Path != b || len(opened.files) != 1 || opened.files[0].err != nil {
			t.Fatalf("row menu did not open the clicked file: %+v", msg)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("file open did not finish")
	}
}

func TestSessionCleanupVisualAcceptance(t *testing.T) {
	if os.Getenv("CRUDE_VISUAL_SESSION_CLEANUP") != "1" {
		t.Skip("dedicated native capture")
	}
	app := newFullTestApp(t)
	wsOf(app).Logger = &slashPointerLogger{}
	app.registerOverlayHandlers()
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	store := prompthistory.New()
	app.SetPromptHistory(store)
	for i := range 18 {
		project, text := "atlas", "Check why the settings reset when this folder opens again."
		if i%2 != 0 {
			project, text = "weather-station", "Review the log, then explain the failed tests."
		}
		store.RecordForSession(project, string(rune('a'+i)), text, time.Now())
	}
	app.ws.Status().Notify(statuscenter.NotificationRecord{Summary: "Background job failed: test-report", Detail: "Crude could not open the report output.", Severity: statuscenter.SeverityError, Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceAgent, ID: "archived-agent", SessionID: "unavailable-session"}})
	model := &sessionCleanupVisual{App: app}
	program := tea.NewProgram(model, tea.WithWidthMethod(ansi.GraphemeWidth))
	app.SetProgram(program)
	cancel := installDetachedMessageSinkForTest(app, program.Send)
	defer cancel()
	if _, err := program.Run(); err != nil {
		t.Fatal(err)
	}
}

type sessionCleanupVisual struct{ captureShell }

func (m *sessionCleanupVisual) Init() tea.Cmd { return tickCmd() }
func (m *sessionCleanupVisual) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF2:
			m.App.toggleMemoryBrowser()
			result := m.App.memoryBrowser.HandleAction(ui.EventContext{}, ui.Action{ID: "tabs.activate", Payload: memorybrowser.ModePrompts})
			return m, result.Cmd
		case tea.KeyF3:
			if r, ok := m.App.screenRectOf(memorybrowser.PromptTableID); ok {
				_, cmd := m.App.Update(tea.MouseClickMsg{X: r.X + 2, Y: r.Y + 2, Button: tea.MouseRight})
				return m, cmd
			}
		case tea.KeyF4:
			m.App.toggleWorkspacePanel(termdock.PanelWorkspace)
			return m, nil
		case tea.KeyF5:
			m.App.showSessionClearPreview(sessionClearPreviewMsg{owner: m.App.ws, generation: m.App.workspaces.switchGen.Load(), plans: []coreprotocol.SessionClearPlan{{SessionID: "visual", Label: "Atlas review"}}})
			return m, nil
		case tea.KeyF6:
			m.App.openApplicationSettings()
			return m, nil
		case tea.KeyF7:
			if x, y, ok := presentedTextAt(m.App, "General"); ok {
				_, press := m.App.Update(tea.MouseClickMsg{X: x, Y: y, Button: tea.MouseLeft})
				_, release := m.App.Update(tea.MouseReleaseMsg{X: x, Y: y, Button: tea.MouseLeft})
				return m, tea.Batch(press, release)
			}
		case tea.KeyF8:
			if win := m.App.activeSettingsPage(); win != nil {
				if frame := settingsHostForTest(m.App, win); frame != nil {
					if r, mounted := frame.ScreenRect(win.ControlID(settingsui.WorkspaceSettingsFormID)); mounted {
						x, y := 0, 0
						for range 24 {
							if _, _, visible := presentedTextAt(m.App, "Keep Board log"); visible {
								break
							}
							m.App.Update(tea.MouseWheelMsg{X: x + r.X + 2, Y: y + r.Y + 1, Button: tea.MouseWheelDown})
						}
					}
				}
			}
			return m, nil
		case tea.KeyF9:
			return m, tea.Quit
		}
	}
	_, cmd := m.App.Update(msg)
	return m, cmd
}
