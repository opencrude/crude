package viewmodel

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"crude/core/shellport"
	"crude/internal/providersim"
	"crude/tui/ui"
	"crude/workspace"
	"github.com/charmbracelet/x/ansi"
)

func TestIncognitoBelongsToCreatingConnection(t *testing.T) {
	for _, end := range []string{"terminate", "disconnect", "running"} {
		t.Run(end, func(t *testing.T) {
			server := providersim.New(t)
			gate := providersim.NewGate()
			defer gate.Release()
			server.Respond(func(providersim.Request) providersim.Turn {
				if end == "running" {
					return providersim.Turn{}.WithTextDeltas("private reply", " tail").WithoutUsage().WithGateAfter(chatFirstTextEvents, gate)
				}
				return providersim.Turn{}.WithTextDeltas("private reply").WithoutUsage()
			})
			var owned *workspace.Workspace
			root := t.TempDir()
			runtime := remoteJourneyRuntime(t, server.BaseURL(providersim.Chat), func(w *workspace.Workspace) { owned = w })
			one := newRemoteJourneyShell(t, runtime, root)
			app := one.app
			id := remoteJourneyCreate(t, one)
			app.Theme.Tree.Config.UseNerdFont = new(false)
			app.rootHost.SetTheme(app.Theme)
			sessionID := app.ActiveSession.SessionID
			peer := newRemoteJourneyShell(t, runtime, root)
			if err := peer.app.ws.(shellport.IncognitoSessions).SetIncognito(t.Context(), sessionID, true); err == nil {
				t.Fatal("another shell enrolled the agent")
			}
			send := func(text string) {
				app.setFocusInput()
				app.composer.input.SetInput(text)
				_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
				runAppCommand(t, app, cmd)
			}
			app.ws.SetYoloForAgent(id, true)
			remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return app.ws.YoloForAgent(id) })
			_ = app.View()
			chat := app.panes.layout.agentViews[id].chat
			r, ok := app.rootHost.ScreenRect(ui.NewID(chat.ID(), "incognito"))
			if !ok || r.Empty() {
				t.Fatalf("no incognito control next to Idle (eligible=%t)", app.ActiveSession.CanIncognito)
			}
			if end == "terminate" {
				send("/incognito")
			} else {
				_, cmd := app.Update(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
				runAppCommand(t, app, cmd)
			}
			remoteJourneyUntil(t, []remoteJourneyShell{one, peer}, func() bool { return app.incognitoAgent(id) && peer.app.incognitoAgent(id) })
			if !strings.Contains(app.Win.TabByTitle(app.agentTabTitle(id)).DisplayTitle, "Incognito") || !strings.Contains(findSidebarAgent(t, app, id).Label, "Incognito") || app.ActiveSession.RetainPrompts() {
				t.Fatal("privacy not reflected across shell")
			}
			if prefs := app.ActiveSession.Settings.Effective; prefs.SessionMemoryEnabled == nil || *prefs.SessionMemoryEnabled || prefs.SessionTurnLogs == nil || *prefs.SessionTurnLogs {
				t.Fatal("private settings allow memory or turn logs")
			}
			if err := peer.app.CloseWorkspaceAttachment(); err != nil {
				t.Fatal(err)
			}
			app.minimizeAgent(id)
			app.restoreAgent(id)
			if !app.incognitoAgent(id) {
				t.Fatal("minimizing or peer detach ended private agent")
			}
			send("private input")
			remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return strings.Contains(ansi.Strip(app.View().RenderContent()), "private reply") })
			if err := app.ws.(shellport.IncognitoSessions).SetIncognito(t.Context(), sessionID, false); err == nil {
				t.Fatal("private conversation became persistent after input")
			}
			observer := newRemoteJourneyShell(t, runtime, root)
			if end != "terminate" {
				if err := app.CloseWorkspaceAttachment(); err != nil {
					t.Fatal(err)
				}
			} else {
				app.terminateAgent(id)
			}
			remoteJourneyUntil(t, []remoteJourneyShell{observer}, func() bool {
				return observer.app.ws.SessionForAgent(id) == nil && observer.app.ws.AgentMgr().Node(id) == nil
			})
			if entries, err := observer.app.ws.(shellport.PromptHistory).ListPromptHistory(t.Context()); err != nil || len(entries) != 0 {
				t.Fatalf("private history: %d %v", len(entries), err)
			}
			for _, suffix := range []string{"", ".db", ".db-wal", ".db-shm"} {
				if _, err := os.Stat(filepath.Join(owned.WorkspaceDir, "sessions", sessionID+suffix)); !os.IsNotExist(err) {
					t.Errorf("session storage %q survived: %v", suffix, err)
				}
			}
			var n int
			for _, q := range []string{`SELECT COUNT(*) FROM workspace_sessions WHERE session_id=?`, `SELECT COUNT(*) FROM workspace_metadata WHERE value=?`, `SELECT COUNT(*) FROM collaboration_agents WHERE session_id=?`} {
				if err := owned.WorkspaceDB.DB.QueryRow(q, sessionID).Scan(&n); err != nil || n != 0 {
					t.Errorf("%s: %d %v", q, n, err)
				}
			}
		})
	}
}

func TestIncognitoRefusesExistingHistory(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		return providersim.Turn{}.WithTextDeltas("remembered reply").WithoutUsage()
	})
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, server.BaseURL(providersim.Chat)), t.TempDir())
	id := remoteJourneyCreate(t, one)
	app := one.app
	app.setFocusInput()
	app.composer.input.SetInput("ordinary message")
	_, cmd := app.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	runAppCommand(t, app, cmd)
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return strings.Contains(ansi.Strip(app.View().RenderContent()), "remembered reply") })
	if err := app.ws.(shellport.IncognitoSessions).SetIncognito(t.Context(), app.ActiveSession.SessionID, true); err == nil || app.incognitoAgent(id) {
		t.Fatal("incognito enrolled existing history")
	}
	if _, ok := app.rootHost.ScreenRect(ui.NewID(app.panes.layout.agentViews[id].chat.ID(), "incognito")); ok {
		t.Fatal("switch still available after admission")
	}
}

func TestIncognitoToggleBeforeFirstInput(t *testing.T) {
	one := newRemoteJourneyShell(t, remoteJourneyRuntime(t, "http://127.0.0.1:1"), t.TempDir())
	app := one.app
	id := remoteJourneyCreate(t, one)
	owner := app.ActiveSession
	app.Theme.Tree.Config.UseNerdFont = new(true)
	app.rootHost.SetTheme(app.Theme)
	toggle := func(on bool) {
		t.Helper()
		_ = app.View()
		chat := app.panes.layout.agentViews[id].chat
		r, ok := app.rootHost.ScreenRect(ui.NewID(chat.ID(), "incognito"))
		if !ok || r.Empty() {
			t.Fatal("missing privacy switch")
		}
		strip := app.mainSurf.Buffer()
		if got, want := strip.Get(r.X+1, r.Y).BG, strip.Get(r.X-1, r.Y).BG; got != want {
			t.Fatalf("Incognito has a separate background: got %v, strip %v", got, want)
		}
		_, cmd := app.Update(tea.MouseClickMsg{X: r.X + 1, Y: r.Y, Button: tea.MouseLeft})
		if cmd == nil {
			t.Fatalf("switch did not request Incognito=%v", on)
		}
		runAppCommand(t, app, cmd)
		remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return owner.Incognito == on && app.agents.privacyPending == "" })
		_ = app.View()
		const mask = "\uef07"
		if title := app.Win.TabByTitle(app.agentTabTitle(id)).DisplayTitle; strings.Contains(title, mask) || strings.Contains(title, "Incognito") != on {
			t.Fatalf("incognito=%t title=%q", on, title)
		}
		if row := findSidebarAgent(t, app, id); (row.Detail == mask) != on || row.Icon == mask || strings.Contains(row.Label, "Incognito") != on {
			t.Fatalf("unexpected private row: %q %q %q", row.Icon, row.Label, row.Detail)
		}
		if text := paneJourneyText(app, r); !strings.Contains(text, ui.IconText(mask, "Incognito")) || strings.Contains(text, "[x]") {
			t.Fatalf("switch: %q", text)
		}
		if owner.RetainPrompts() == on {
			t.Fatal("prompt history did not follow privacy")
		}
	}
	toggle(true)
	toggle(false)
	if prefs := owner.Settings.Effective; prefs.SessionMemoryEnabled != nil || prefs.SessionTurnLogs != nil {
		t.Fatal("temporary privacy became a stored setting")
	}
	toggle(true)
	runAppCommand(t, app, app.executeSlashCommand("/incognito"))
	remoteJourneyUntil(t, []remoteJourneyShell{one}, func() bool { return !owner.Incognito })
}
