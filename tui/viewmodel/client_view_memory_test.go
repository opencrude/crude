package viewmodel

import (
	"encoding/json"
	"path/filepath"
	"testing"

	"crude/tui/viewstate"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/internal/clientstate"
)

func attachViewMemoryProfile(t *testing.T, store *clientstate.Store, shell remoteJourneyShell, profile string) clientstate.Attachment {
	t.Helper()
	attachment, err := store.Acquire(t.Context(), profile, clientstate.AcquireOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if err := shell.app.ConfigureComposerDrafts(store, attachment, shell.app.ws.(shellport.Connection).WorkspaceID()); err != nil {
		t.Fatal(err)
	}
	return attachment
}

// The user minimizes an agent and hides dotfiles in one terminal. A second
// terminal that is open on the same workspace keeps its own view. When the
// first terminal comes back, the minimized agent stays minimized, the agent it
// was looking at is shown again and dotfiles stay hidden.
func TestReturningClientKeepsItsOwnViewChoices(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	// Registered first, so it closes after every shell's teardown barrier.
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	root := t.TempDir()
	left := newRemoteJourneyShell(t, runtime, root)
	leftProfile := attachViewMemoryProfile(t, store, left, "left-terminal")
	minimized := remoteJourneyCreate(t, left)
	kept := remoteJourneyCreate(t, left)
	left.app.flushViewMemory()
	right := newRemoteJourneyShell(t, runtime, root)
	attachViewMemoryProfile(t, store, right, "right-terminal")
	shells := []remoteJourneyShell{left, right}
	// A new terminal opens the agents that are open in the project.
	remoteJourneyUntil(t, shells, func() bool { return agentTabPresent(right.app, minimized) && agentTabPresent(right.app, kept) })
	right.app.restoreAgent(minimized)
	assertAgentIsPaintedView(t, right.app, minimized)
	right.app.flushViewMemory()

	_, cmd := left.app.Update(tea.KeyPressMsg{Code: tea.KeyRight}) // any input ends the frame
	runAppCommand(t, left.app, cmd)
	tab := left.app.Win.TabByTitle(left.app.agentTabTitle(minimized))
	runAppCommand(t, left.app, left.app.handleAgentTabClose(left.app.Win.IndexOf(tab.ID)))
	left.app.restoreAgent(kept)
	left.app.tree.screen.SetShowHidden(false) // what the tree's Ctrl+. does
	_, cmd = left.app.Update(tea.WindowSizeMsg{Width: 120, Height: 40})
	runAppCommand(t, left.app, cmd)

	if right.app.AgentView.IsHidden(minimized) || !agentTabPresent(right.app, minimized) || !right.app.Tree.Model.ShowHidden() {
		t.Fatal("one terminal's view choices changed another terminal")
	}
	// Leaving the workspace runs the teardown barrier; the profile is then
	// released, exactly as closing the terminal does.
	left.app.StopAsyncIO()
	if err := store.Release(t.Context(), leftProfile.ClientID, leftProfile.Epoch); err != nil {
		t.Fatal(err)
	}
	left.app.composer.draftClient, left.app.savedViews.store = nil, nil
	// The other terminal saves its own view later; that must not win.
	right.app.Tree.Visible = !right.app.Tree.Visible
	right.app.flushViewMemory()

	back := newRemoteJourneyShell(t, runtime, root)
	attachViewMemoryProfile(t, store, back, "left-terminal")
	shells = append(shells, back)
	remoteJourneyUntil(t, shells, func() bool {
		return back.app.ws.AgentMgr().Node(minimized) != nil && back.app.AgentView.ActiveID() == kept
	})
	assertAgentIsPaintedView(t, back.app, kept)
	if agentTabPresent(back.app, minimized) || !back.app.AgentView.IsHidden(minimized) {
		t.Fatal("an agent minimized in this terminal came back as an open tab")
	}
	if back.app.Tree.Model.ShowHidden() {
		t.Fatal("the tree forgot that this terminal hides dotfiles")
	}
	// The returning view stays restorable: one click brings the agent back.
	back.app.restoreAgent(minimized)
	assertAgentIsPaintedView(t, back.app, minimized)

	raw, err := store.LoadViewMemory(t.Context(), mustProfile(t, store, "right-terminal"), back.app.composer.draftClient.workspaceID)
	if err != nil {
		t.Fatal(err)
	}
	var memory viewstate.Memory
	if err := json.Unmarshal(raw, &memory); err != nil {
		t.Fatal(err)
	}
	if len(memory.MinimizedAgents) != 0 || memory.ShowHiddenFiles != nil {
		t.Fatalf("the other terminal stored this terminal's choices: %+v", memory)
	}
}

// A phone ends the page of an app at any time. Its next shell opens the chat
// that was on the screen; at the home it stays at the home, and a terminal
// never opens a chat by itself.
func TestPhoneShellReturnsToItsChat(t *testing.T) {
	const agent = "2026-12-14_084227_7fc1f5b8_orch_1"
	for _, tc := range []struct {
		name                 string
		returns, shown, want bool
	}{
		{name: "chat", returns: true, shown: true, want: true},
		{name: "home", returns: true},
		{name: "terminal", shown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, _ := findChatApp(t)
			memory := viewstate.Memory{Version: viewstate.Format, SelectedAgent: agent, AgentShown: tc.shown}
			if tc.returns {
				app.SetReturnToChat()
			}
			app.installViewMemory(memory)
			if got := app.returnToChat() != nil; got != tc.want {
				t.Fatalf("opens the chat = %v, want %v", got, tc.want)
			}
			if app.returnToChat() != nil {
				t.Fatal("the chat opened a second time")
			}
		})
	}
}

func TestClosedFileStaysClosedAcrossProfileReturnAndLateRead(t *testing.T) {
	store, err := clientstate.Open(filepath.Join(t.TempDir(), "clients.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := t.TempDir()
	path := writePaneFile(t, root, "closed.txt", "original")
	other := writePaneFile(t, root, "stay.txt", "still open")
	runtime := remoteJourneyRuntime(t, "http://127.0.0.1:1")
	first := newRemoteJourneyShell(t, runtime, root)
	a := attachViewMemoryProfile(t, store, first, "first")
	m := first.app
	runAppCommand(t, m, m.openPaneFiles([]string{path}, m.Win.ActiveGroup()))
	if !editorTabPresent(m, path) {
		t.Fatal("file did not open")
	}
	m.flushViewMemory()
	late := m.openPaneFiles([]string{path, other}, m.Win.ActiveGroup())()
	_, closeCmd := m.Update(tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	runAppCommand(t, m, closeCmd)
	if editorTabPresent(m, path) {
		t.Fatal("Ctrl+W did not close the file")
	}
	_, finish := m.Update(late)
	runAppCommand(t, m, finish)
	if editorTabPresent(m, path) || !editorTabPresent(m, other) {
		t.Errorf("late open did not respect the close or lost an unrelated file: %+v", m.Win.Tabs())
	}
	m.StopAsyncIO()
	if err := store.Release(t.Context(), a.ClientID, a.Epoch); err != nil {
		t.Fatal(err)
	}
	m.composer.draftClient, m.savedViews.store = nil, nil
	for _, profile := range []string{"web-fresh", "first"} {
		next := newRemoteJourneyShell(t, runtime, root)
		attachViewMemoryProfile(t, store, next, profile)
		runAppCommand(t, next.app, next.app.drainLiveEditorCommands())
		if editorTabPresent(next.app, path) || !editorTabPresent(next.app, other) {
			t.Errorf("wrong restored tabs for %s: %+v", profile, next.app.Win.Tabs())
		}
		runAppCommand(t, next.app, next.app.openPaneFiles([]string{path}, next.app.Win.ActiveGroup()))
		if !editorTabPresent(next.app, path) {
			t.Fatal("explicitly opening a closed file failed")
		}
		next.app.flushViewMemory()
		runAppCommand(t, next.app, next.app.closeMainTab(next.app.Win.IndexOf(next.app.Win.TabByTitle(next.app.editorTabTitle(path)).ID), false))
		next.app.flushViewMemory()
	}
}

func mustProfile(t *testing.T, store *clientstate.Store, profile string) clientstate.Attachment {
	t.Helper()
	state, err := store.Profile(t.Context(), profile)
	if err != nil {
		t.Fatal(err)
	}
	return clientstate.Attachment{ClientID: profile, Epoch: state.Epoch}
}
