package viewmodel

import (
	"slices"
	"strings"
	"testing"

	"crude/agent/sessiondb"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// Every shape has one meaning. The old dot, hollow circle, dash and the
// minimize glyph never stand for a state, and nothing that waits for the
// person looks like work in progress.
func TestAgentStateIconsHaveOneMeaning(t *testing.T) {
	retired := []string{"●", "○", "\ueacc", "\ueaba", "\uf10c"}
	want := map[statuscenter.AgentPhase]struct{ nerd, plain, word string }{
		statuscenter.AgentQuestion:       {"\uf128", "?", "question"},
		statuscenter.AgentApproval:       {"\uf132", "!", "approval"},
		statuscenter.AgentNeedsAttention: {"\uf0f3", "!", "needs you"},
		statuscenter.AgentFailed:         {"\uf00d", "x", "failed"},
		statuscenter.AgentRetrying:       {"\uf021", "~", "retrying"},
		statuscenter.AgentRecovering:     {"\uf021", "~", "recovering"},
		statuscenter.AgentCompacting:     {"\uf066", "=", "compacting"},
		statuscenter.AgentChildren:       {"\uf0e8", ">", "subagents"},
		statuscenter.AgentCancelling:     {"\uf04d", "#", "stopping"},
		statuscenter.AgentThinking:       {"\uf04b", ">", "running"},
		statuscenter.AgentTool:           {"\uf04b", ">", "running"},
		statuscenter.AgentBackground:     {"\uf0ae", "$", "background"},
		statuscenter.AgentInterrupted:    {"\uf04c", "||", "paused"},
		statuscenter.AgentCancelled:      {"\uf04c", "||", "cancelled"},
		statuscenter.AgentCompleted:      {"\ueab2", "+", "finished"},
	}
	for phase, w := range want {
		s := stateOfAgentPhase(statuscenter.AgentStatusSnapshot{Phase: phase})
		if s.icon.Nerd != w.nerd || s.icon.Text != w.plain || s.word != w.word {
			t.Errorf("%s = %q/%q %q, want %q/%q %q", phase, s.icon.Nerd, s.icon.Text, s.word, w.nerd, w.plain, w.word)
		}
		if slices.Contains(retired, s.icon.Nerd) || slices.Contains(retired, s.icon.Text) {
			t.Errorf("%s uses a retired shape", phase)
		}
	}
	for _, phase := range []statuscenter.AgentPhase{statuscenter.AgentQuestion, statuscenter.AgentApproval, statuscenter.AgentNeedsAttention} {
		if s := stateOfAgentPhase(statuscenter.AgentStatusSnapshot{Phase: phase}); s.working || s.rank != agentRankNeedsYou {
			t.Errorf("%s waits for the person but looks like work or is not first", phase)
		}
	}
	if idle := stateOfAgentPhase(statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentIdle}); !idle.idle || idle.word != "" {
		t.Errorf("idle shows a state: %+v", idle)
	}
}

// A saved agent is never live: it never shows the play icon. One that
// stopped before it finished shows the pause icon and says so.
func TestSavedAgentsNeverLookLive(t *testing.T) {
	for _, outcome := range []string{"completed", "blocked", "in-progress", ""} {
		s := savedAgentState(outcome)
		if s.icon.Nerd == agentRunningIcon.Nerd || s.working {
			t.Fatalf("saved %q shows the running icon", outcome)
		}
	}
	if s := savedAgentState("in-progress"); s.icon != agentPausedIcon || s.word != "Unfinished" {
		t.Fatalf("an unfinished saved agent = %+v", s)
	}
	for _, run := range []string{"succeeded", "failed", "cancelled", "interrupted", ""} {
		if s := savedSubagentState(sessiondb.SavedSubagent{RunState: run}); s.icon.Nerd == agentRunningIcon.Nerd || s.icon.Nerd == "\uf10c" {
			t.Fatalf("saved subagent %q uses a live or retired shape", run)
		}
	}
}

// Current agents lists what waits for the person first, then running work,
// then idle agents. Within one state the creation order stays.
func TestCurrentAgentsPutUrgentAgentsFirst(t *testing.T) {
	app := newFullTestApp(t)
	app.Theme.Tree.Config.UseNerdFont = new(true)
	app.rootHost.SetTheme(app.Theme)
	mgr := app.ws.AgentMgr()
	mgr.AddOrchestrator("idle-first", agentstate.New("idle-first", nil, nil))
	mgr.AddOrchestrator("running", &agentstate.State{Running: true})
	mgr.AddOrchestrator("idle-second", agentstate.New("idle-second", nil, nil))
	mgr.AddOrchestrator("asking", agentstate.New("asking", nil, nil))
	wsOf(app).Status.SetAgent(statuscenter.AgentStatusSnapshot{Ref: statuscenter.ResourceRef{ID: "asking"}, Phase: statuscenter.AgentQuestion})
	var order []string
	for _, item := range app.chatRows(&app.agents.chats, false) {
		if item.Depth == 0 && strings.HasPrefix(item.ID, "agent:") {
			order = append(order, strings.TrimPrefix(item.ID, "agent:"))
		}
	}
	if want := []string{"asking", "running", "idle-first", "idle-second"}; !slices.Equal(order, want) {
		t.Fatalf("order = %q, want %q", order, want)
	}
	asking := findSidebarAgent(t, app, "asking")
	if asking.Icon != app.chatIcon(mgr.Node("asking")) || asking.Detail != "\uf128" || !strings.Contains(strings.ToLower(asking.Tooltip), "question") {
		t.Fatalf("asking agent row = %+v", asking)
	}
	running := findSidebarAgent(t, app, "running")
	if running.Icon != app.chatIcon(mgr.Node("running")) || !running.Busy || running.Detail == "" || !strings.Contains(strings.ToLower(running.Tooltip), "running") {
		t.Fatalf("running agent row = %+v", running)
	}
}
