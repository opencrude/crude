package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"crude/agent/collaboration"
	"crude/core/coreprotocol"
	"crude/types/control"
)

// A cleanup that a precondition stops leaves the execution as it was, so its
// outcome is known: it fails with the reason and the next step, never as an
// unknown outcome that tells the caller to reconcile. Pins of runs that have
// ended do not stop it; the output names the ones it released. A missing or different target names the field to fix.
func TestExecutionCleanupRefusalsAreDefiniteAndSayWhatToDo(t *testing.T) {
	a := controlExecutionFixture(t)
	ctx := t.Context()
	store := a.ws.Collaboration
	register := func(id string) (collaboration.Agent, collaboration.Run) {
		t.Helper()
		agent, err := store.RegisterAgent(ctx, collaboration.AgentRegistration{ID: id, Name: id, SessionID: id, OwnerInstance: "refusal-test"})
		if err != nil {
			t.Fatal(err)
		}
		run, err := store.StartRun(ctx, collaboration.StartRunRequest{AgentID: agent.ID, RuntimeEpoch: agent.RuntimeEpoch, Origin: collaboration.OriginHuman})
		if err != nil {
			t.Fatal(err)
		}
		return agent, run
	}
	owner, ownerRun := register("owner")
	janitor, janitorRun := register("janitor")
	call := func(command, target string, input any) control.Result {
		t.Helper()
		raw, _ := json.Marshal(input)
		work, _, ok := a.prepareControlDomain(control.Request{ID: command, CommandID: command,
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: janitor.ID, RunID: janitorRun.ID},
			Target: control.Target{ResourceID: target}, Input: raw}, coreprotocol.Owner{ClientID: "agents", Epoch: 1})
		if !ok {
			t.Fatal("route missing", command)
		}
		return work(ctx)
	}
	refused := func(got control.Result, code control.FaultCode, next string) {
		t.Helper()
		if got.State != control.Failed || got.Fault == nil || got.Fault.Code != code || !strings.Contains(got.Fault.Message, next) {
			t.Fatalf("want a definite %s refusal that says %q, got %s %+v", code, next, got.State, got.Fault)
		}
	}

	var created struct {
		ID   string `json:"id"`
		Root string `json:"root"`
	}
	ownerCall := func(command, target string, input any) control.Result {
		t.Helper()
		raw, _ := json.Marshal(input)
		work, _, _ := a.prepareControlDomain(control.Request{ID: command + "-owner", CommandID: command,
			Caller: control.Caller{Kind: control.AgentCaller, AgentID: owner.ID, RunID: ownerRun.ID},
			Target: control.Target{ResourceID: target}, Input: raw}, coreprotocol.Owner{ClientID: "agents", Epoch: 1})
		return work(ctx)
	}
	made := ownerCall("execution.create", "", map[string]any{"mode": "worktree"})
	if made.Fault != nil || json.Unmarshal(made.Output, &created) != nil {
		t.Fatal(made.Fault)
	}

	// Nothing was made, so the outcome is certain.
	refused(ownerCall("execution.create", "", map[string]any{"mode": "worktree", "include_ignored": []string{"gone/lib"}}), control.OperationFailed, "gone/lib")

	// The owner's run is live: its pin is intent and stays.
	refused(call("execution.cleanup", created.ID, map[string]any{"id": created.ID}), control.Denied, "still works in it")

	// The run ends. Its pin is stale and no longer stops a clean removal.
	if _, err := store.FinishRun(ctx, collaboration.FinishRunRequest{RunID: ownerRun.ID, AgentID: owner.ID, RuntimeEpoch: owner.RuntimeEpoch, ExpectedVersion: ownerRun.Version, State: collaboration.RunSucceeded, Outcome: "done"}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(created.Root, "draft.txt"), []byte("not applied\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Unapplied work is protected, and the refusal names both ways forward.
	protected := call("execution.cleanup", created.ID, map[string]any{"id": created.ID})
	refused(protected, control.Denied, "execution.review {id, discard:true}")
	// The ended run's pin was released before the refusal, and the output
	// says so: the refusal is definite about the cleanup, not about the pin.
	var released executionCleanupOutput
	if err := json.Unmarshal(protected.Output, &released); err != nil || len(released.ReleasedPins) != 1 || released.ReleasedPins[0].AgentID != owner.ID {
		t.Fatalf("the refusal output must name the released pin: %s %v", protected.Output, err)
	}
	if kept, err := a.ws.Executions.Inspect(created.ID); err != nil || kept.Removed || len(kept.Pins) != 0 {
		t.Fatalf("the refusal removed the execution or kept the ended run's pin: %+v %v", kept.Pins, err)
	}
	refused(call("execution.cleanup", created.ID, map[string]any{"id": created.ID, "discard": true, "digest": "old"}), control.Stale, "execution.review {id, discard:true} again")

	// The target names the field to fix.
	refused(call("execution.cleanup", created.ID, map[string]any{}), control.Invalid, "execution.list")
	refused(call("execution.cleanup", "other", map[string]any{"id": created.ID}), control.Invalid, "target.resource_id")

	var review executionReview
	reviewed := call("execution.review", created.ID, map[string]any{"id": created.ID, "discard": true})
	if reviewed.Fault != nil || json.Unmarshal(reviewed.Output, &review) != nil {
		t.Fatal(reviewed.Fault)
	}
	if got := call("execution.cleanup", created.ID, map[string]any{"id": created.ID, "discard": true, "digest": review.Digest}); got.State != control.Committed {
		t.Fatalf("the reviewed discard failed: %s %+v", got.State, got.Fault)
	}
	if _, err := os.Stat(created.Root); !os.IsNotExist(err) {
		t.Fatal("the worktree is still on the disk", err)
	}
}
