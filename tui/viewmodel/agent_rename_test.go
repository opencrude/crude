package viewmodel

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/rendering"
	"crude/tui/screens/activitylist"
	"crude/tui/screens/termdock"
)

func TestAgentRenameFromInactiveTab(t *testing.T) {
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	shell := newRemoteJourneyShell(t, runtime, root)
	app := shell.app
	app.onboarding.trust.askedOwner = app.ws
	app.onboarding.trust.askedGen = app.workspaces.switchGen.Load()
	paneJourneySize(app, 160, 40)
	id := remoteJourneyCreate(t, shell)
	other := remoteJourneyCreate(t, shell)
	old := app.ws.AgentMgr().Node(id).Label
	session := app.ws.SessionsByAgent()[id].SessionID
	app.paintShellFrame()
	tab := app.Win.TabByTitle(app.agentTabTitle(id))
	x, y, ok := visualTabPoint(app, tab.ID)
	if !ok {
		t.Fatal("no inactive tab")
	}
	rowJourneyClick(t, app, x, y, tea.MouseRight)
	chooseMenuItem(t, app, "Rename chat…")
	if app.TextPrompt == nil || app.TextPrompt.ValueText() != old {
		t.Fatal("rename did not target the clicked agent")
	}
	app.handleTextPromptInput(tea.PasteMsg{Content: "Errand"})
	app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	if app.TextPrompt == nil || app.TextPrompt.Error == "" {
		t.Fatal("reserved name accepted")
	}
	app.TextPrompt.Edit.SelectAll()
	app.handleTextPromptInput(tea.PasteMsg{Content: "Release review"})
	cmd := app.handleTextPromptInput(tea.KeyPressMsg{Code: tea.KeyEnter})
	if cmd == nil {
		t.Fatal("rename did not submit")
	}
	msg := cmd()
	if result, ok := msg.(agentRenamedMsg); ok && result.err != nil {
		t.Fatal(result.err)
	}
	app.Update(msg)
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		return app.ws.AgentMgr().Node(id).Label == "Release review"
	})
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		app.paintShellFrame()
		return strings.Contains(app.Win.TabByTitle(app.agentTabTitle(id)).DisplayTitle, "Release review")
	})
	if app.AgentView.ActiveID() != other {
		t.Fatal("rename changed focus")
	}
	if err := app.ws.(shellport.AgentRenamer).RenameAgent(t.Context(), coreprotocol.AgentRenameRequest{
		SessionID: session, Previous: old, Name: "Stale",
	}); err == nil {
		t.Fatal("a stale prompt overwrote the new name")
	}
	app.toggleWorkspacePanel(termdock.PanelWorkspace)
	clickHubTab(t, app, "Chats")
	// Target the panel, not the tab with the same label.
	rect, _ := app.mountedRowRect(app.hub.agents.list)
	for y = rect.Y; y < rect.Y+rect.H; y++ {
		if before, _, found := strings.Cut(rowTextFrom(app, y, rect.X), "Release review"); found {
			x = rect.X + rendering.VisibleWidth(before)
			break
		}
	}
	if y >= rect.Y+rect.H {
		t.Fatalf("new name missing from Agents:\n%s", paintedText(app))
	}
	rowJourneyClick(t, app, x, y, tea.MouseRight)
	if app.LastContextMenu == nil {
		t.Fatalf("no row menu at %d,%d in %v, hit=%v:\n%s", x, y, rect, app.rootHost.HitTest(x, y), paintedText(app))
	}
	chooseMenuItem(t, app, "Rename chat…")
	if app.TextPrompt == nil || app.TextPrompt.ValueText() != "Release review" {
		t.Fatal("panel rename did not use the committed name")
	}
	app.closeTextPrompt()
	app.hideWorkspacePanel()
	app.setActivity(activityAgents, true)
	rows := agentsPanel(t, app)
	at := panelRow(rows, "Release review")
	if at < 0 {
		t.Fatalf("missing renamed agent in sidebar: %v", rows)
	}
	side, _ := app.screenRectOf(activitylist.ScreenID)
	rowJourneyClick(t, app, side.X+4, side.Y+at, tea.MouseRight)
	chooseMenuItem(t, app, "Rename chat…")
	if app.TextPrompt == nil || app.TextPrompt.ValueText() != "Release review" {
		t.Fatal("sidebar did not offer the same name")
	}
}
