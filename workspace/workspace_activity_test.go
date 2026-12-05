package workspace

import (
	"errors"
	"testing"

	"crude/workspace/agentstate"
	"crude/workspace/projectstore"

	"crude/internal/testterminal"
	"crude/workspace/document"
	"crude/workspace/terminalruntime"
)

func TestWorkspaceRecentActivityCountsOnlyRetainedResourceState(t *testing.T) {
	ws := &Workspace{
		AgentMgr: agentstate.NewManager(),
		TermMgr:  terminalruntime.NewManager(t.TempDir()),
		LiveDocuments: &DocumentService{docs: map[string]*liveDocument{
			"saved":   {snapshot: document.Snapshot{Path: "saved.txt"}},
			"edited":  {snapshot: document.Snapshot{Path: "edited.txt", Dirty: true}},
			"unnamed": {snapshot: document.Snapshot{Dirty: true}},
		}},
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
		Agents: projectstore.ActivityCount{Value: 2, Observed: true}, Terminals: projectstore.ActivityCount{Value: 1, Observed: true}, Unsaved: projectstore.ActivityCount{Value: 2, Observed: true},
	}) {
		t.Fatalf("retained activity = %+v", got)
	}
	root.Running, root.Completed, waiting.PendingBlockID = false, true, ""
	ws.TermMgr.Close(term.ID)
	ws.LiveDocuments.docs["edited"].snapshot.Dirty = false
	ws.LiveDocuments.docs["unnamed"].snapshot.Dirty = false
	if got := ws.RecentActivity(); got != (projectstore.Activity{
		Agents: projectstore.ActivityCount{Observed: true}, Terminals: projectstore.ActivityCount{Observed: true}, Unsaved: projectstore.ActivityCount{Observed: true},
	}) {
		t.Fatalf("settled resources did not read as observed zero: %+v", got)
	}
}

func TestWorkspaceRecentActivityDoesNotWaitForResourceLocks(t *testing.T) {
	ws := &Workspace{AgentMgr: agentstate.NewManager(), LiveDocuments: &DocumentService{}}
	ws.LiveDocuments.mu.Lock()
	if got := ws.RecentActivity(); !got.Agents.Observed || !got.Terminals.Observed || got.Unsaved.Observed {
		t.Fatalf("unavailable resources were reported as measured zero: %+v", got)
	}
	ws.LiveDocuments.mu.Unlock()
	ws.LiveDocuments.stateErr = errors.New("recovery not available")
	if ws.RecentActivity().Unsaved.Observed {
		t.Fatal("failed recovery cannot establish that all files were saved")
	}
}
