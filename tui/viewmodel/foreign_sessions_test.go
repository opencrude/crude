package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/tui/hostterm"
	"crude/tui/screens/shellheader"
	"crude/tui/ui"
	"crude/workspace/projectstore"
)

const claudeSession = "008b1ba5-d343-4ace-81ab-4127bdb0c03f"

// claudeStore puts a session of Claude Code for the folder root in home.
func claudeStore(t *testing.T, home, root string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "agent", "sessionimport", "testdata", "claude-code", "home", ".claude", "projects", "-tmp-fx-claude-proj", claudeSession+".jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	folder := strings.ReplaceAll(root, `\`, `\\`)
	path := filepath.Join(home, ".claude", "projects", "-here", claudeSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "/tmp/fx/claude/proj", folder)), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// A session of Claude Code stands among the earlier agents. A click opens it as
// a chat that Crude keeps, its file stays as it is, and it has one row only.
func TestAnotherAgentsSessionOpensAsAChat(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	path := claudeStore(t, home, root)
	before, _ := os.ReadFile(path)
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
	app := shell.app
	until := func(condition func() bool) {
		t.Helper()
		remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
			runAppCommand(t, app, app.foreignSessionsTick(time.Now()))
			return condition()
		})
	}
	foreign := func() []sessionimport.Entry {
		var entries []sessionimport.Entry
		for _, agent := range app.earlierAgents() {
			if agent.entry != nil {
				entries = append(entries, *agent.entry)
			}
		}
		return entries
	}
	until(func() bool { return len(foreign()) == 1 })
	entry := foreign()[0]
	if entry.Source != "claude-code" || entry.ID != claudeSession {
		t.Fatalf("the row is %+v", entry)
	}
	// /import is the list of the earlier agents.
	menu := app.restoreAgentMenu(0)
	row := menuItem(t, menu, app.foreignSessionItem(entry, time.Now()).Label)
	if !strings.Contains(row.SearchText, "Claude Code") {
		t.Fatalf("a search for the agent does not find %+v", row)
	}
	row.Action()
	until(func() bool {
		return app.ActiveSession != nil && app.ActiveSession.SessionID != "" && len(foreign()) == 0
	})
	id := app.ActiveSession.SessionID
	until(func() bool {
		_ = app.View()
		return strings.Contains(ansi.Strip(app.View().RenderContent()), "First. Run the command.")
	})
	if from, ok := app.pickedUpFrom(id); !ok || from.ID != claudeSession {
		t.Fatalf("the chat does not know where it came from: %+v", from)
	}
	// The account menu of the chat offers the agent that it came from.
	runAppCommand(t, app, app.openAgentSelector(shellheader.ActionMsg{Action: shellheader.AccountAction, TargetID: "agent:" + app.ActiveSession.AgentID}))
	if labels := menuLabels(app.LastContextMenu); !strings.HasPrefix(labels, "[Go on where it came from] Claude Code [Go on in Crude with] ") {
		t.Fatalf("the account menu has %s", labels)
	}
	app.closeContextMenu()
	runAppCommand(t, app, app.openForeignSession(app.agents.foreign.entries[0]))
	if app.ActiveSession.SessionID != id {
		t.Fatal("the session opened a second chat")
	}
	if after, _ := os.ReadFile(path); string(after) != string(before) {
		t.Fatal("Crude changed the file of the other agent")
	}
}

// A chat that cannot open says so, and what to do. The window said that Crude
// could not create a session and named an internal code.
func TestAForeignChatThatDoesNotOpenSaysWhy(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := shell.app
	_, resize := app.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	runAppCommand(t, app, resize)
	runAppCommand(t, app, app.openForeignSession(sessionimport.Entry{Source: "opencode", Store: "gone", Locator: "gone", ID: "gone", Title: "Gone"}))
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool { return app.overlayHost.IsOpen(ui.OverlayOperationIssue) })
	painted := paintedOperationIssue(t, app)
	if !strings.Contains(painted, "Session could not be opened") || !strings.Contains(painted, "OpenCode is writing to this chat.") || strings.Contains(painted, "history_source") {
		t.Fatalf("the dialog says:\n%s", painted)
	}
}

// The earlier agents of Crude and of other programs are one list, the one used
// last first.
func TestEarlierAgentsAreOneListByTime(t *testing.T) {
	app := railApp(t)
	at := func(minutes int) time.Time { return time.Now().Add(-time.Duration(minutes) * time.Minute) }
	app.refreshWorkspaceSessions(false)
	app.workspaces.sessions.sessions = []sessiondb.SessionMeta{{ID: "new", TurnCount: 1, LastUsedAt: at(1).UnixNano()}, {ID: "old", TurnCount: 1, LastUsedAt: at(30).UnixNano()}}
	app.agents.foreign = foreignSessions{owner: app.ws, entries: []sessionimport.Entry{
		{Source: "codex", Locator: "a", ID: "a", Updated: at(5)}, {Source: "codex", Locator: "b", ID: "b", Updated: at(60)}, {Source: "codex", Locator: "c", ID: "c", Updated: at(2), Imported: "new"},
	}}
	var order []string
	for _, agent := range app.earlierAgents() {
		if agent.entry != nil {
			order = append(order, agent.entry.ID)
		} else {
			order = append(order, agent.meta.ID)
		}
	}
	if got := strings.Join(order, " "); got != "new a old b" {
		t.Fatalf("the list is %q", got)
	}
}

// A folder where only another agent worked is a row like a workspace. Crude keeps
// nothing for it, so its menu deletes nothing.
func TestAFolderOfAnotherAgentStandsAmongTheWorkspaces(t *testing.T) {
	home, root, other := t.TempDir(), t.TempDir(), t.TempDir()
	path := claudeStore(t, home, other)
	now := time.Now()
	data, _ := os.ReadFile(path)
	if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(data), "2026-12-24T", now.UTC().Format("2006-01-02T"))), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	shell := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), root)
	app := shell.app
	listed := func(path string) *projectstore.Info {
		for i, info := range app.workspaces.infos {
			if samePath(info.ProjectDir, path) {
				return &app.workspaces.infos[i]
			}
		}
		return nil
	}
	app.openLauncher()
	remoteJourneyUntil(t, []remoteJourneyShell{shell}, func() bool {
		runAppCommand(t, app, app.foreignSessionsTick(time.Now()))
		return listed(other) != nil
	})
	if info := listed(other); info.ID != "" || info.SessionCount != 1 {
		t.Fatalf("the row is %+v", info)
	}
	if labels := menuLabels(app.launcherWorkspaceMenu(listed(other).ProjectDir)); strings.Contains(labels, "Delete") || !strings.Contains(labels, "Open") {
		t.Fatalf("the menu has %s", labels)
	}
}

// The subagents of another program stand below the chat that started them, and
// each of its rows has the mark of a chat from elsewhere.
func TestSubagentsOfOtherProgramsStandBelowTheirChat(t *testing.T) {
	app := railApp(t)
	nerd := true
	app.Theme.Tree.Config.UseNerdFont = &nerd
	app.rootHost.SetTheme(app.Theme)
	at := func(minutes int) time.Time { return time.Now().Add(-time.Duration(minutes) * time.Minute) }
	app.agents.foreign = foreignSessions{owner: app.ws, generation: app.workspaces.switchGen.Load(), entries: []sessionimport.Entry{
		{Source: "opencode", Locator: "c1", ID: "c1", Parent: "p", Title: "Explore", Updated: at(1)},
		{Source: "opencode", Locator: "c2", ID: "c2", Parent: "c1", Title: "Read", Updated: at(2)},
		{Source: "opencode", Locator: "p", ID: "p", Title: "Refactor", Updated: at(5)},
		{Source: "codex", Locator: "p2", ID: "p", Title: "Other program", Updated: at(6)},
		{Source: "opencode", Locator: "lost", ID: "lost", Parent: "gone", Title: "Alone", Updated: at(7)},
		{Source: "opencode", Locator: "picked", ID: "picked", Title: "Picked up", Updated: at(8), Imported: "x"},
		{Source: "opencode", Locator: "c3", ID: "c3", Parent: "picked", Title: "Below it", Updated: at(9)},
	}}
	labels := func() string {
		app.agents.foreign.revision++
		var cache chatRowsCache
		var out []string
		for _, row := range app.chatRows(&cache, false) {
			if strings.HasPrefix(row.ID, sidebarItemForeignPrefix) {
				if row.Icon != app.rootHost.Tokens().AwayIcon("") {
					t.Errorf("%q has the icon %q of a chat of Crude", row.Label, row.Icon)
				}
				out = append(out, strings.Repeat(">", row.Depth)+row.Label)
			}
		}
		return strings.Join(out, ", ")
	}
	if got := labels(); got != "Refactor, Other program, Alone" {
		t.Fatalf("closed: %s", got)
	}
	app.toggleAgentFold(sidebarItemForeignPrefix + "opencode\x00p")
	app.toggleAgentFold(sidebarItemForeignPrefix + "opencode\x00c1")
	if got := labels(); got != "Refactor, >Explore, >>Read, Other program, Alone" {
		t.Fatalf("open: %s", got)
	}
	// The menu names every program, also those whose chats are in the list.
	menu := app.newChatMenu()
	item := menuItem(t, menu, otherProgramsLabel)
	if item.Submenu == nil {
		t.Fatal("no menu of the programs")
	}
	if open := menuItem(t, item.Submenu, "OpenCode"); open.Detail != "2" || open.Submenu == nil {
		t.Fatalf("OpenCode is %+v", open)
	}
	if codex := menuItem(t, item.Submenu, "Codex"); codex.Detail != "1" {
		t.Fatalf("Codex is %+v", codex)
	}
}

// The chevron of a chat with subagents opens them; it never opens the chat.
func TestSubagentChevronAnswersThePointer(t *testing.T) {
	app := railApp(t)
	app.ConfigureHostedTerminal(&hostterm.Terminal{Context: t.Context(), NerdFont: true, ShapeCells: true})
	_, _ = app.Update(tea.WindowSizeMsg{Width: 150, Height: 44})
	now := time.Now()
	app.agents.foreign = foreignSessions{owner: app.ws, generation: app.workspaces.switchGen.Load(), busy: true, entries: []sessionimport.Entry{
		{Source: "codex", Locator: "p", ID: "p", Title: "Write a table test for the parser and the lexer", Updated: now},
		{Source: "codex", Locator: "c", ID: "c", Parent: "p", Title: "Check the edge cases", Updated: now},
	}}
	app.setActivity(activityAgents, true)
	app.forceFrame()
	app.View()
	chevron := []rune(ui.AccordionChevron(app.rootHost.Tokens(), false))[0]
	for y := range app.height {
		row := rowText(app, y)
		if !strings.Contains(row, "Write a table") {
			continue
		}
		for x := range 50 {
			if app.mainSurf.Buffer().Get(x, y).Char != chevron {
				continue
			}
			// The blank cell after the chevron is the edge of the same target.
			_, _ = app.Update(tea.MouseClickMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
			_, _ = app.Update(tea.MouseReleaseMsg{X: x + 1, Y: y, Button: tea.MouseLeft})
			app.forceFrame()
			app.View()
			if text := rowText(app, y+1); !strings.Contains(text, "Check the edge") {
				t.Fatalf("the chevron at %d did not open the row: %q", x, text)
			}
			return
		}
		t.Fatalf("no chevron: %q", row)
	}
	t.Fatal("no row")
}
