package viewmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/eventbus"
	"crude/workspace/projectstore"

	tea "charm.land/bubbletea/v2"

	"crude/agent/collaboration"
	"crude/tui/screens/shellheader"
	"crude/tui/screens/workspacehub"
	"crude/tui/ui"
)

// TestAgentsAccordionNativeCapture shows the Agents view of a workspace with
// saved agents in a real terminal for visual acceptance (scripts/tuishot).
// The capture driver uses normal keys and clicks. F5 starts a run on a user
// agent, as a sent prompt does; F6 opens the workspace switcher; F7 opens
// Workspace Sessions; F9 quits.
func TestAgentsAccordionNativeCapture(t *testing.T) {
	out := os.Getenv("CRUDE_AGENTS_CAPTURE")
	if out == "" {
		t.Skip("requires tuishot")
	}
	app := newTransitionApp(t)
	saved := []struct{ id, name, title, prompt, outcome string }{
		{"saved-a", "Casey", "Design the Agents sidebar", "Make the Agents sidebar a VS Code style accordion with current and previous agents", "completed"},
		{"saved-b", "Nova", "Fix terminal resize", "Fix the flaky terminal resize test on Windows", "blocked"},
		{"saved-c", "", "Explain workspace topics", "Explain how the core publishes workspace state topics to connected shells", "completed"},
		{"saved-d", "Errol", "Profile dense sessions", "Profile dense session resize and remove the per-frame export", "in-progress"},
		{"saved-e", "Mira", "Write plugin release notes", "Write release notes for the plugin preview", "completed"},
	}
	now := time.Now()
	for index, session := range saved {
		seedWorkspaceSession(t, app, session.id, session.prompt)
		saveAgentHistory(t, app, session.id, session.title, "Reviewed the current behavior and checked the changes in the terminal.", session.outcome)
		if session.name != "" {
			if err := wsOf(app).WorkspaceDB.SetAgentName(session.id, session.name); err != nil {
				t.Fatal(err)
			}
		}
		created := now.Add(-time.Duration(index*index*7+index*3) * time.Hour)
		if _, err := wsOf(app).WorkspaceDB.DB.Exec(`UPDATE workspace_sessions SET created_at = ? WHERE session_id = ?`, created.UnixNano(), session.id); err != nil {
			t.Fatal(err)
		}
	}
	for _, reg := range []collaboration.AgentRegistration{
		{ID: "casey", Name: "Casey", SessionID: "saved-a"},
		{ID: "api-review", Name: "Review API", SessionID: "api-review-log", ParentID: "casey"},
		{ID: "broken-links", Name: "Find broken links", SessionID: "broken-links-log", ParentID: "api-review", State: collaboration.AgentClosed},
		{ID: "copy-review", Name: "Review copy", SessionID: "copy-review-log", ParentID: "casey", State: collaboration.AgentClosed},
	} {
		if _, err := wsOf(app).Collaboration.RegisterAgent(t.Context(), reg); err != nil {
			t.Fatal(err)
		}
	}
	// Mira was created first but used last, so both visible lists put her first.
	board := wsOf(app).Collaboration
	mira, err := board.RegisterAgent(t.Context(), collaboration.AgentRegistration{
		ID: "mira", Name: "Mira", SessionID: "saved-e", OwnerInstance: "capture",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := board.StartRun(t.Context(), collaboration.StartRunRequest{
		AgentID: mira.ID, RuntimeEpoch: mira.RuntimeEpoch, Origin: collaboration.OriginHuman,
	}); err != nil {
		t.Fatal(err)
	}
	app.workspaces.sessions.stale = true
	app.eventBus = eventbus.New()
	wsOf(app).SetEventBus(app.eventBus)
	app.setActivity(activityAgents, true)
	v := &agentsCapture{captureShell: captureShell{App: app}}
	p := tea.NewProgram(v)
	app.SetProgram(p)
	defer app.SetProgram(nil)
	if _, err := p.Run(); err != nil {
		t.Fatal(err)
	}
	if v.popup && (!v.popupScrolled || !v.popupSearched) {
		t.Fatalf("capture did not browse and filter the workspace switcher: scroll=%t search=%t", v.popupScrolled, v.popupSearched)
	}
	if !v.started || !app.agents.accordion.engaged {
		t.Fatalf("capture did not start a run: started=%t engaged=%t", v.started, app.agents.accordion.engaged)
	}
	if err := os.WriteFile(out, []byte("PASS\n"), 0o600); err != nil {
		t.Fatal(err)
	}
}

type agentsCapture struct {
	captureShell
	started                             bool
	popup, popupScrolled, popupSearched bool
}

func (v *agentsCapture) Init() tea.Cmd { return tickCmd() }

func (v *agentsCapture) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if key, ok := msg.(tea.KeyPressMsg); ok {
		switch key.Code {
		case tea.KeyF5:
			v.started = true
			v.App.ws.AgentMgr().AddOrchestrator("capture-run", &agentstate.State{Streaming: true})
			v.App.forceFrame()
			return v, nil
		case tea.KeyF6:
			root := v.App.ws.RootPath()
			v.App.workspaces.infos = []projectstore.Info{{ProjectDir: root, ProjectName: "Current project"}}
			for i := 1; i <= 42; i++ {
				v.App.workspaces.infos = append(v.App.workspaces.infos, projectstore.Info{
					ID: fmt.Sprint(i), ProjectName: fmt.Sprintf("Project %02d", i),
					ProjectDir: filepath.Join("D:/repos", "workspace-projects", fmt.Sprintf("location-%02d", i)),
				})
			}
			v.popup = true
			_, cmd := v.App.Update(shellheader.ActionMsg{Action: "workspace-path"})
			return v, cmd
		case tea.KeyF7:
			return v, v.App.openWorkspaceHub(workspacehub.TabSessions)
		case tea.KeyF9:
			return v, tea.Quit
		}
	}
	_, cmd := v.App.Update(msg)
	if fw := v.App.overlayHost.Window(ui.OverlayContextMenu); v.popup && fw != nil {
		if frame, ok := fw.Content.(*ui.ComponentWidget); ok {
			list := ui.ContextMenuList(frame)
			v.popupScrolled = v.popupScrolled || list.Scroll().Offset() > 0
			if picked, ok := list.Selected(); ok && picked.Label == "Project 42" {
				filter := frame.Host().Component(ui.ContextMenuFilterID).(*ui.FilterField)
				v.popupSearched = v.popupSearched || strings.Contains(filter.Value(), "42")
			}
		}
	}
	return v, cmd
}
