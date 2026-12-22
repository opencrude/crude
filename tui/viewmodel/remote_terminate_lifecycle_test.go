package viewmodel

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/internal/clientstate"
	"crude/internal/providersim"
)

func TestRemoteCloseUnusedAgent(t *testing.T) {
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	one := newRemoteJourneyShell(t, runtime, root)
	attachViewMemoryProfile(t, store, one, "owner")
	app := one.app
	draft := remoteJourneyCreate(t, one)
	app.composer.input.SetInput("do not send this")
	empty := remoteJourneyCreate(t, one)
	session := app.ActiveSession.SessionID
	registered := func() bool {
		for _, row := range app.ws.ListSessions() {
			if row.ID == session {
				return true
			}
		}
		return false
	}
	remoteJourneyUntil(t, []remoteJourneyShell{one}, registered)
	// Closing a background tab checks its own retained draft, not the
	// currently focused empty composer.
	runAppCommand(t, app, app.handleAgentTabClose(app.Win.IndexOf(app.Win.TabByTitle(app.agentTabTitle(draft)).ID)))
	if agentTabPresent(app, draft) || app.ws.AgentMgr().Node(draft) == nil {
		t.Fatal("closing a draft did not minimize it")
	}
	clickLastTabClose(t, app)
	if agentTabPresent(app, empty) {
		t.Fatal("clicking Close did not close the empty tab")
	}
	// Live inventory and the saved registry are independent publications.
	// Even between them the old metadata must never create a Previous row.
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool {
		rows, _ := app.savedAgentRows(&app.agents.previousRows, &app.agents.accordion, false)
		for _, row := range rows {
			if row.ID == sidebarItemPreviousPrefix+session {
				t.Fatal("the empty agent appeared in Previous agents")
			}
		}
		return app.ws.AgentMgr().Node(empty) == nil && app.ws.SessionsByID()[session] == nil && !registered()
	})
	app.restoreAgent(draft)
	assertAgentIsPaintedView(t, app, draft)
	if app.composer.input.Value() != "do not send this" {
		t.Fatal("closing another agent lost the retained draft")
	}
}

func TestRemoteCloseProtectsPeerDraft(t *testing.T) {
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.activeAgentTabID() == id })
	two.app.composer.input.SetInput("peer draft")
	runAppCommand(t, one.app, one.app.handleAgentTabClose(one.app.Win.ActiveIndex()))
	if agentTabPresent(one.app, id) || one.app.ws.AgentMgr().Node(id) == nil ||
		two.app.activeAgentTabID() != id || two.app.composer.input.Value() != "peer draft" {
		t.Fatal("a tab close ended a shared agent or changed the other window")
	}
}

// Termination moves a running agent's saved conversation into Previous agents
// for every shell. Reopening hydrates the conversation without restarting work.
func TestRemoteAppJourneyTerminateRunningAgentWithoutResync(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var requests atomic.Int32
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		if requests.Add(1) == 1 {
			return simulatedAnswer("SAVED answer")
		}
		return simulatedAnswer("WORKING").WithGateAfter(chatFirstTextEvents, gate)
	})
	runtime := remoteJourneyRuntimeConfig(t, server.BaseURL(providersim.Chat), nil)
	root := t.TempDir()
	one := newRemoteJourneyShell(t, runtime, root)
	id := remoteJourneyCreate(t, one)
	sessionID := one.app.ActiveSession.SessionID
	two := newRemoteJourneyShell(t, runtime, root)
	shells := []remoteJourneyShell{one, two}
	remoteJourneyUntil(t, shells, func() bool { return two.app.AgentView.ActiveID() == id })

	send := func(text string) {
		one.app.composer.input.SetInput(text)
		one.app.setFocusInput()
		_, cmd := one.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
		runAppCommand(t, one.app, cmd)
	}
	send("Keep this prompt")
	remoteJourneyUntil(t, shells, func() bool {
		node := one.app.ws.AgentMgr().Node(id)
		return requests.Load() == 1 && node != nil && !node.IsActive() && strings.Contains(one.app.View().RenderContent(), "SAVED answer")
	})
	send("HOLD until terminated")
	remoteJourneyUntil(t, shells, func() bool {
		node := one.app.ws.AgentMgr().Node(id)
		return requests.Load() == 2 && node != nil && node.State.Streaming
	})

	started := time.Now()
	runAppCommand(t, one.app, one.app.terminateAgent(id))
	noIssue := func() {
		for index, shell := range shells {
			if shell.app.issues.owner != nil {
				t.Fatalf("shell %d showed an error after Terminate: %+v", index, shell.app.issues.owner.screen.Issue())
			}
			for _, issue := range shell.app.issues.pending {
				t.Fatalf("shell %d queued an error after Terminate: %+v", index, issue)
			}
		}
	}
	remoteJourneyUntil(t, shells, func() bool {
		noIssue()
		for _, shell := range shells {
			if shell.app.ws.AgentMgr().Node(id) != nil {
				return false
			}
		}
		return true
	})
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("Terminate took %v to reach every shell", elapsed)
	}
	remoteJourneyUntil(t, shells, func() bool {
		for _, shell := range shells {
			if shell.app.launcher.screen == nil || !shell.app.mainAreaEmpty() {
				return false
			}
		}
		return true
	})
	// Late cancellation events from the stopped run must not resurrect the
	// agent or desynchronize either replica.
	settle := time.Now().Add(500 * time.Millisecond)
	remoteJourneyUntil(t, shells, func() bool {
		noIssue()
		for index, shell := range shells {
			if shell.app.ws.AgentMgr().Node(id) != nil {
				t.Fatalf("shell %d shows the terminated agent again", index)
			}
			if strings.Contains(shell.app.View().RenderContent(), "resynchron") {
				t.Fatalf("shell %d mentions resynchronization", index)
			}
		}
		return time.Now().After(settle)
	})

	// Also attach a new shell in the same live core: it must see the same saved
	// conversation without needing a restart to unload the old owner.
	three := newRemoteJourneyShell(t, runtime, root)
	shells = append(shells, three)
	for index, shell := range shells {
		app := shell.app
		app.showPreviousAgents()
		rows := agentsPanel(t, app)
		item, ok := app.activity.list.SelectedItem()
		if !ok || item.ID != sidebarItemPreviousPrefix+sessionID || !strings.Contains(item.Tooltip, "Keep this prompt") ||
			panelRow(rows, item.Label) <= panelRow(rows, "Previous agents") {
			t.Fatalf("shell %d lost the terminated conversation: selected=%+v\n%s", index, item, strings.Join(rows, "\n"))
		}
		if app.ws.SessionsByID()[sessionID] != nil || app.Win.TabByTitle(app.agentTabTitle(id)) != nil {
			t.Fatalf("shell %d still has a live owner or tab for the terminated agent", index)
		}
	}

	_, cmd := two.app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, two.app, cmd)
	remoteJourneyUntil(t, shells, func() bool {
		if two.app.ActiveSession == nil || two.app.ActiveSession.SessionID != sessionID {
			return false
		}
		view := two.app.View().RenderContent()
		return strings.Contains(view, "SAVED answer") && strings.Contains(view, "HOLD until terminated")
	})
	if requests.Load() != 2 || two.app.ws.AgentMgr().Node(two.app.AgentView.ActiveID()).IsActive() {
		t.Fatal("reopening started the terminated turn again")
	}
	if rows := agentsPanel(t, two.app); panelRow(rows, previousAgentsEmpty) < 0 {
		t.Fatalf("reopened agent is still in Previous agents:\n%s", strings.Join(rows, "\n"))
	}
}
