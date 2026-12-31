package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"crude/agent/sessiondb"
	"crude/agent/sessionimport"
	"crude/tui/screens/shellheader"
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
