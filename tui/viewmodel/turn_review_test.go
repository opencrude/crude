package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/internal/providersim"
	historyscreen "crude/tui/screens/localhistory"
	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/localhistory"
)

func TestConnectedTurnReviewOpensOnlyRecordedChanges(t *testing.T) {
	server := providersim.New(t)
	server.Script(
		simulatedCalls(providersim.ToolCall{ID: "create-note", Name: "write_file", Arguments: `{"path":"turn-note.txt","content":"first line\nsecond line\n"}`}),
		simulatedAnswer("Finished the note."), simulatedAnswer("No edits needed."),
	)
	root := t.TempDir()
	runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(ws *workspace.Workspace) {
		settings := ws.EffectiveAppSettings()
		settings.LocalHistory = setting.LocalHistory{Enabled: "on"}
		ws.SetAppDefaults(settings)
	})
	one := newRemoteJourneyShell(t, runtime, root)
	app := one.app
	id := remoteJourneyCreate(t, one)
	if !app.ws.SetYoloForAgent(id, true) {
		t.Fatal("could not configure test agent")
	}
	until := func(condition func() bool) { t.Helper(); remoteJourneyUntil(t, []remoteJourneyShell{one}, condition) }
	until(func() bool { return app.ws.YoloForAgent(id) })
	send := func(text string) {
		app.setFocusInput()
		app.composer.input.SetInput(text)
		questionDockSend(t, app, tea.KeyPressMsg{Code: tea.KeyEnter})
	}
	view := func() string { return ansi.Strip(app.View().RenderContent()) }
	send("Write the note.")
	until(func() bool { return strings.Contains(view(), "Review 1 file  +2 -0") })
	name := app.agentLabel(app.ws.AgentMgr().Node(id))
	last := app.subPaneProjections.Existing(id).review
	promptID := app.ws.AgentMgr().Node(id).State.Messages.LastPromptID()
	if name == "" || last == nil || last.data.RunID == "" {
		t.Fatalf("missing identity: %q, %+v", name, last)
	}
	if err := os.WriteFile(filepath.Join(root, "turn-note.txt"), []byte("outside edit\n"), 0600); err != nil {
		t.Fatal(err)
	}
	questionDockClickText(t, app, app.chat.rect, "+2 -0")
	until(func() bool {
		return strings.Contains(view(), "second line") && app.history.panel.Mode() == historyscreen.ModeAgent && len(app.history.panel.PreviewFiles()) == 1
	})
	if got := view(); !strings.Contains(got, name+"'s edits") || !strings.Contains(got, "This turn") || strings.Contains(got, "outside edit") || strings.Contains(got, "Undo latest changes") || app.history.panel.Agent().RunID != last.data.RunID {
		t.Fatalf("wrong audit:\n%s", got)
	}
	if file := app.history.panel.PreviewFiles()[0]; file.Added != 2 || file.Removed != 0 || string(file.Comparison.After) != "first line\nsecond line\n" {
		t.Fatal("wrong recorded versions")
	}
	questionDockSend(t, app, tea.KeyPressMsg{Code: 'w', Mod: tea.ModCtrl})
	if app.AgentView.ActiveID() != id {
		t.Fatal("closing a review did not return to the original agent")
	}
	send("Check without editing.")
	until(func() bool { return strings.Contains(view(), "No edits needed.") && !app.ws.AgentActivity(id).Active })
	app.applyTurnReview(turnReviewMsg{read: last, data: last.data})
	if strings.Contains(view(), "Review 1 file") || app.openTurnReview(last.data) != nil {
		t.Fatal("a later turn reused the old audit")
	}

	// An older prompt's menu must keep its own scope, not the latest attempt.
	x, y := questionDockTextPoint(t, app, app.chat.rect, "Write the note.")
	menu := app.buildChatContextMenu(tea.Mouse{X: x, Y: y})
	if _, ok := contextMenuItem(menu, "Preview "+name+"'s changes"); !ok {
		t.Fatalf("menu lost the name %q", name)
	}
	item, ok := contextMenuItem(menu, "Review this turn")
	if !ok || item.Disabled {
		t.Fatal("no review for the earlier turn")
	}
	batches := make(chan tea.Msg, 1)
	restore := installDetachedMessageSinkForTest(app, func(msg tea.Msg) {
		if _, ok := msg.(tea.BatchMsg); ok {
			batches <- msg
		} else {
			one.fifo <- msg
		}
	})
	defer restore()
	before := app.hub.reads.receiptsSeq
	item.Action()
	if app.hub.reads.receiptsSeq != before+1 {
		t.Fatal("opening the review did not start exactly one scoped read")
	}
	select {
	case batch := <-batches:
		runAppCommand(t, app, func() tea.Msg { return batch })
	case <-time.After(5 * time.Second):
		t.Fatal("no history read")
	}
	until(func() bool {
		return app.history.panel.Agent().MessageID == promptID && len(app.history.panel.PreviewFiles()) == 1 && strings.Contains(view(), "second line")
	})
}

func TestHistorySavedNamesAndWorkspaceFence(t *testing.T) {
	app := newWorkspaceSwitchLifecycleApp(t, t.TempDir())
	agent := "former-child"
	evt := localhistory.Event{ID: "point", Kind: "after_message", AgentIDs: []string{agent}, AgentNames: []string{"Sasha"}, Paths: []string{"readme.md"}}
	msg := historyEventsMsg{owner: app.ws, generation: app.workspaces.switchGen.Load(), events: []localhistory.Event{evt}}
	app.applyHistoryEvents(msg)
	if rows := app.history.panel.RowList().Items(); len(rows) != 1 || rows[0].Label != "Sasha changed 1 file" {
		t.Fatalf("wrong saved author: %+v", rows)
	}
	if err := app.SwitchProject(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	app.applyHistoryEvents(msg)
	if app.historyAgentNames()[agent] != "" {
		t.Fatal("author from a different workspace survived the switch")
	}
}
