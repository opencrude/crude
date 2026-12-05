package workspace

import (
	"testing"

	"crude/workspace/agentstate"
	"crude/workspace/projectstore"

	"crude/internal/testterminal"
	"crude/workspace/terminalruntime"
)

func TestWorkspaceRecentActivityCountsOnlyRetainedResourceState(t *testing.T) {
	docs, snapshot, owner, _ := documentFixture(t, "text")
	documentEdit(t, docs, owner, snapshot.ID, "unsaved", snapshot.Revision, 0, 0, "edited ")
	ws := &Workspace{
		AgentMgr:      agentstate.NewManager(),
		TermMgr:       terminalruntime.NewManager(t.TempDir()),
		LiveDocuments: docs,
	}
	t.Cleanup(ws.TermMgr.CloseAll)
	command, args := testterminal.Command(t, "idle")
	term, err := ws.TermMgr.Create(terminalruntime.CreateOptions{Command: command, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	root := &agentstate.State{Running: true}
	waiting := &agentstate.State{PendingBlockID: "question"}
	ws.AgentMgr.AddOrchestrator("root", root)
	ws.AgentMgr.AddSubAgent("waiting", "root", "", "", "", waiting)
	ws.AgentMgr.AddSubAgent("done", "root", "", "", "", &agentstate.State{Completed: true})
	ws.AgentMgr.AddOrchestrator("idle", &agentstate.State{})

	if got := ws.RecentActivity(); got != (projectstore.Activity{
		Agents: projectstore.ActivityCount{Value: 2, Observed: true}, Terminals: projectstore.ActivityCount{Value: 1, Observed: true}, Unsaved: projectstore.ActivityCount{Value: 1, Observed: true},
	}) {
		t.Fatalf("retained activity = %+v", got)
	}
	root.Running, root.Completed, waiting.PendingBlockID = false, true, ""
	ws.TermMgr.Close(term.ID)
	if got := ws.RecentActivity(); got != (projectstore.Activity{
		Agents: projectstore.ActivityCount{Observed: true}, Terminals: projectstore.ActivityCount{Observed: true}, Unsaved: projectstore.ActivityCount{Value: 1, Observed: true},
	}) {
		t.Fatalf("settled resources did not read as observed zero: %+v", got)
	}
}
