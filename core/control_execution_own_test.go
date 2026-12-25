package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"crude/agent/collaboration"
	"crude/agent/worktree"
	"crude/core/coreprotocol"
	"crude/types/control"
)

// An agent works in its own worktree and finishes with it in one run: nobody
// else has to start or stop for it. Another agent cannot take it meanwhile.
func TestAgentFinishesItsOwnWorktreeInOneRun(t *testing.T) {
	a := controlExecutionFixture(t)
	start := func(id string) control.Caller {
		t.Helper()
		agent, err := a.ws.Collaboration.RegisterAgent(t.Context(), collaboration.AgentRegistration{ID: id, Name: id, SessionID: id, OwnerInstance: "own-test"})
		if err != nil {
			t.Fatal(err)
		}
		run, err := a.ws.Collaboration.StartRun(t.Context(), collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
		if err != nil {
			t.Fatal(err)
		}
		return control.Caller{Kind: control.AgentCaller, AgentID: agent.ID, RunID: run.ID}
	}
	own, other := start("own"), start("other")
	call := func(caller control.Caller, command, id string, input any, out any) *control.Fault {
		t.Helper()
		raw, _ := json.Marshal(input)
		work, _, ok := a.prepareControlDomain(control.Request{ID: command + caller.AgentID, CommandID: command, Caller: caller, Target: control.Target{ResourceID: id}, Input: raw}, coreprotocol.Owner{ClientID: "agents", Epoch: 1})
		if !ok {
			t.Fatal("route missing", command)
		}
		result := work(t.Context())
		if result.Fault == nil && out != nil {
			if err := json.Unmarshal(result.Output, out); err != nil {
				t.Fatal(err)
			}
		}
		return result.Fault
	}
	create := func() worktree.Context {
		t.Helper()
		var c worktree.Context
		if fault := call(own, "execution.create", "", map[string]any{"mode": "worktree"}, &c); fault != nil {
			t.Fatal(fault)
		}
		if err := os.WriteFile(filepath.Join(c.Root, "new.txt"), []byte("made in the worktree\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		return c
	}
	review := func(id string, discard bool) worktree.PlanDelta {
		t.Helper()
		var review executionReview
		if fault := call(own, "execution.review", id, map[string]any{"id": id, "discard": discard}, &review); fault != nil {
			t.Fatal(fault)
		}
		return review.Plan
	}

	c := create()
	plan := map[string]any{"plan": review(c.ID, false)}
	if fault := call(other, "execution.apply", c.ID, plan, nil); fault == nil || fault.Code != control.Denied {
		t.Fatalf("another agent took a worktree in use: %+v", fault)
	}
	if fault := call(own, "execution.apply", c.ID, plan, nil); fault != nil {
		t.Fatal("the owner cannot apply its own work: ", fault)
	}
	if text, err := os.ReadFile(filepath.Join(a.ws.RootPath, "new.txt")); err != nil || string(text) != "made in the worktree\n" {
		t.Fatalf("the project did not get the change: %q %v", text, err)
	}
	if fault := call(own, "execution.cleanup", c.ID, map[string]any{"id": c.ID}, nil); fault != nil {
		t.Fatal("the owner cannot remove its own worktree: ", fault)
	}
	if _, err := os.Stat(c.Root); !os.IsNotExist(err) {
		t.Fatal("the worktree is still on the disk", err)
	}

	// Unwanted work goes with a review for discard. A refused removal keeps
	// the worktree in use by its owner.
	c = create()
	if fault := call(own, "execution.cleanup", c.ID, map[string]any{"id": c.ID, "discard": true, "digest": "wrong"}, nil); fault == nil {
		t.Fatal("work was removed without a review")
	}
	if kept, err := a.ws.Executions.Inspect(c.ID); err != nil || len(kept.Pins) != 1 || kept.Removed {
		t.Fatalf("a refused removal released the worktree: %+v %v", kept.Pins, err)
	}
	if fault := call(own, "execution.cleanup", c.ID, map[string]any{"id": c.ID, "discard": true, "digest": review(c.ID, true).DiscardDigest}, nil); fault != nil {
		t.Fatal(fault)
	}
}
