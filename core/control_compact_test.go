package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/harness"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/core/coreprotocol"
	"crude/types/control"
	"crude/workspace"
)

func TestCompactControlDiscovery(t *testing.T) {
	d, ok := control.Lookup("agent.compact")
	if !ok || d.Effect != control.Write || d.Scope != control.Domain || d.HumanOnly {
		t.Fatalf("agent.compact is not an ordinary domain write: %+v", d)
	}
	var schema struct {
		Properties map[string]struct {
			MaxLength int `json:"maxLength"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(d.Input.Document, &schema); err != nil || schema.Properties["note"].MaxLength != 512 {
		t.Fatal("missing self-note limit in discovery", err)
	}
}

// The model calls the real permission-checked tool. The reply must enter the
// checkpoint's source, and the same turn must reach its next request.
func TestCompactControlSelfKeepsRun(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"self-compact", "Finished after compaction."})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: "Keep this request.\n" + strings.Repeat("retained source ", 4000)})
	first := f.awaitTurnRequest()
	before, err := f.ws.Collaboration.Agent(t.Context(), f.created.OrchID)
	if err != nil || before.CurrentRunID == "" {
		first.Release()
		t.Fatalf("no current run: %v", err)
	}
	first.Release()
	second := f.awaitTurnRequest()
	after, err := f.ws.Collaboration.Agent(t.Context(), f.created.OrchID)
	second.Release()
	f.awaitIdle()
	if err != nil || after.CurrentRunID != before.CurrentRunID {
		t.Fatalf("self compaction replaced the run: %v", err)
	}
	if got := f.requestKinds(); got != "turn,extraction,turn" {
		t.Fatalf("agent.compact did not run at the next boundary: %s", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.requests[1], "Compaction will start after the current step.") || !strings.Contains(f.requests[1], f.created.OrchID) {
		t.Fatal("the checkpoint source lost the control result")
	}
	if !strings.Contains(f.requests[2], "Keep this request.") {
		t.Fatal("the pending human request did not survive compaction")
	}
}

// Use a real active caller and the normal control receipt/approval gateway.
func compactCall(t *testing.T, f *compactionAuthorityFixture, caller control.Caller, id string, args any) control.Result {
	t.Helper()
	ctx := t.Context()
	gw := &actorControlRuntime{actor: f.c.runtime.actors()[0]}
	req := control.Request{ID: id, CommandID: "agent.compact", Caller: caller, Target: control.Target{WorkspaceID: f.wsID}, Input: controlJSON(args)}
	unapproved, err := gw.Execute(ctx, req)
	var ask *control.ApprovalRequired
	if !errors.As(err, &ask) || ask.Descriptor.Effect != control.Write || ask.Descriptor.HumanOnly {
		t.Fatalf("normal write approval missing: %+v %v", unapproved, err)
	}
	out, err := gw.Execute(ask.CapabilityApprovalContextFor(ctx, "yolo"), req)
	if err != nil {
		t.Fatalf("%s: %v", id, err)
	}
	again, err := gw.Execute(ctx, req)
	if err != nil || string(again.Output) != string(out.Output) {
		t.Fatalf("%s: lost exact receipt: %v", id, err)
	}
	return out
}

func TestCompactControlExactPeersAndRefusals(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"Earlier work.", "Caller finished."})
	callCore(t, f.c, "first-input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: strings.Repeat("historical source ", 4000)})
	f.awaitTurnRequest().Release()
	f.awaitIdle()
	newRoot := func(id string) workspace.NewSessionResult {
		t.Helper()
		var created workspace.NewSessionResult
		if err := coreprotocol.Decode(callCore(t, f.c, id, f.wsID, coreprotocol.NewSession, coreprotocol.InvocationSessionRequest{}).Payload, &created); err != nil {
			t.Fatal(err)
		}
		return created
	}
	caller, empty := newRoot("caller"), newRoot("empty")
	callCore(t, f.c, "second-input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: caller.OrchID, Text: "Stay here."})
	gate := f.awaitTurnRequest()
	defer gate.Release()
	store := f.ws.Collaboration
	live, err := store.Agent(t.Context(), caller.OrchID)
	if err != nil {
		t.Fatal(err)
	}
	who := control.Caller{Kind: control.AgentCaller, AgentID: live.ID, RunID: live.CurrentRunID}
	for _, state := range []collaboration.AgentState{collaboration.AgentSuspended, collaboration.AgentClosed} {
		id := "peer-" + string(state)
		p, err := store.RegisterAgent(t.Context(), collaboration.AgentRegistration{ID: id, Name: id, SessionID: id, OwnerInstance: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.SetAgentState(t.Context(), id, p.RuntimeEpoch, state); err != nil {
			t.Fatal(err)
		}
	}
	ids := []string{f.created.OrchID, empty.OrchID, "peer-suspended", "peer-closed", "foreign"}
	result := compactCall(t, f, who, "compact-peers", map[string]any{"agent_ids": ids})
	var out struct {
		Agents  []compactAnswer `json:"agents"`
		Message string          `json:"message"`
	}
	if err := json.Unmarshal(result.Output, &out); err != nil || len(out.Agents) != len(ids) {
		t.Fatalf("one reply per ID: %s %v", result.Output, err)
	}
	for i, want := range []string{"started", "nothing", "refused", "refused", "refused"} {
		if row := out.Agents[i]; row.AgentID != ids[i] || row.Status != want || row.Message == "" {
			t.Fatalf("row %d: %+v", i, row)
		}
	}
	if row := out.Agents[0]; row.ContextUsed == nil || *row.ContextUsed <= 0 || row.ContextLimit == nil || *row.ContextLimit != 200000 {
		t.Fatalf("missing context reading: %+v", row)
	}
	if !strings.Contains(out.Agents[2].Message, "suspended") || !strings.Contains(out.Agents[3].Message, "closed") || !strings.Contains(out.Agents[4].Message, "workspace") {
		t.Fatal(out.Agents)
	}
	if r := f.awaitRecord(out.Agents[0].OperationID); r.State != sessiondb.CompactionCompleted {
		t.Fatal(r)
	}
	result = compactCall(t, f, who, "compact-no-children", map[string]any{"children": true})
	if err := json.Unmarshal(result.Output, &out); err != nil || len(out.Agents) != 0 || out.Message == "" {
		t.Fatalf("ambiguous empty children: %s", result.Output)
	}
	if f.requestKinds() != "turn,turn,extraction" {
		t.Fatal(f.requestKinds())
	}
}

func TestCompactControlRejectsAmbiguousTargets(t *testing.T) {
	f := newCompactionAuthorityFixture(t, nil)
	a := f.c.runtime.actors()[0]
	for _, raw := range []string{`{"note":null}`, `{"note":" "}`, `{"note":123}`, `{"note":"x","agent_ids":["a"]}`, `{"note":"x","children":true}`, `{"note":"` + strings.Repeat("α", 513) + `"}`, `{"agent_ids":[]}`, `{"agent_ids":["a","a"]}`, `{"agent_ids":[" "]}`, `{"agent_ids":["a"],"children":true}`, `{"agent_ids":null}`, `{"children":null}`, `{"children":false}`, `{"agent_ids":["a"],"children":false}`, `null`, `{"agent_id":"wrong"}`} {
		var result control.Result
		err := a.inspect(t.Context(), func() {
			run, _, _ := a.prepareControlCompact(control.Request{Caller: control.Caller{Kind: control.AgentCaller, AgentID: f.created.OrchID}, Input: json.RawMessage(raw)})
			result = run(t.Context())
		})
		if err != nil || result.Fault == nil || result.Fault.Code != control.Invalid {
			t.Errorf("%s accepted as self: %v %+v", raw, err, result.Fault)
		}
	}
}

func TestCompactControlLiveChildren(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"launch-child", "Done."})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: "Delegate this check."})
	f.awaitTurnRequest().Release()
	root := f.awaitTurnRequest()
	defer root.Release()
	select {
	case gate := <-f.childHeld:
		defer gate.Release()
		live, err := f.ws.Collaboration.Agent(t.Context(), f.created.OrchID)
		if err != nil {
			t.Fatal(err)
		}
		who := control.Caller{Kind: control.AgentCaller, AgentID: live.ID, RunID: live.CurrentRunID}
		var out struct {
			Agents []compactAnswer `json:"agents"`
		}
		result := compactCall(t, f, who, "compact-children", map[string]any{"children": true})
		if err := json.Unmarshal(result.Output, &out); err != nil || len(out.Agents) != 1 || out.Agents[0].AgentID == live.ID || out.Agents[0].Status != "queued" {
			t.Fatalf("wrong child: %s %v", result.Output, err)
		}
		child := out.Agents[0]
		result = compactCall(t, f, who, "compact-duplicate", map[string]any{"agent_ids": []string{child.AgentID}})
		if err := json.Unmarshal(result.Output, &out); err != nil || len(out.Agents) != 1 || out.Agents[0].Status != "already_requested" || out.Agents[0].OperationID != child.OperationID {
			t.Fatalf("duplicate: %s", result.Output)
		}
		gate.Release()
		runner := f.ws.BackendSession(f.created.SessionID).SubAgentRunner()
		joined := make(chan struct{})
		go func() { runner.Wait(); close(joined) }()
		select {
		case <-joined:
		case <-time.After(12 * time.Second):
			runner.CancelAllActive()
			t.Fatal("child did not finish")
		}
		if got := f.requestKinds(); strings.Count(got, "extraction") != 1 || !strings.Contains(got, "extraction,child") {
			t.Fatal(got)
		}
	case <-time.After(8 * time.Second):
		t.Fatal("the child did not reach its first step")
	}
}

func TestCompactControlCannotLoopOnItsOwnCheckpoint(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"self-compact", "self-compact", "Done."})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: strings.Repeat("Keep the original request. ", 2200)})
	for range 3 {
		f.awaitTurnRequest().Release()
	}
	f.awaitIdle()
	if got := f.requestKinds(); got != "turn,extraction,turn,turn" {
		t.Fatalf("a new call repeated the checkpoint with no new work: %s", got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if !strings.Contains(f.requests[len(f.requests)-1], "Nothing to compact") {
		t.Fatal("no definite answer for the second request")
	}
}

// Hold an external turn at the point where its program has advertised the
// command. The harness tests cover the actual protocol and process boundary.
type compactProgramFixture struct {
	ready, release chan struct{}
	called         chan string
}

func (r *compactProgramFixture) RunTurn(ctx context.Context, turn *turnloop.ExternalTurn) (turnloop.ExternalStop, error) {
	turn.Compactor = turnloop.ProgramCompactor{AccountID: turn.Agent.Provider.AccountID, Available: func() bool { return true }, Run: func(context.Context) error {
		r.called <- turn.Agent.RunID
		return nil
	}}
	turn.Agent.BindProgramCompactor(turn.Compactor)
	close(r.ready)
	select {
	case <-ctx.Done():
		return turnloop.ExternalCancelled, nil
	case <-r.release:
	}
	turn.Text("answer", "Done.")
	return turnloop.ExternalEndTurn, nil
}

func TestCompactControlDuringProgramPrompt(t *testing.T) {
	r := &compactProgramFixture{ready: make(chan struct{}), release: make(chan struct{}), called: make(chan string, 2)}
	turnloop.SetExternalRunner(r)
	t.Cleanup(harness.Install)
	f := newCompactionAuthorityFixture(t, []string{"agent-program"})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: "Finish this step."})
	select {
	case <-r.ready:
	case <-time.After(10 * time.Second):
		t.Fatal("program prompt did not start")
	}
	live, err := f.ws.Collaboration.Agent(t.Context(), f.created.OrchID)
	if err != nil {
		t.Fatal(err)
	}
	caller := control.Caller{Kind: control.AgentCaller, AgentID: live.ID, RunID: live.CurrentRunID}
	if res := compactCall(t, f, caller, "program-note", map[string]any{"note": "must not reach the program"}); !strings.Contains(string(res.Output), "does not accept checkpoint notes") || len(r.called) != 0 {
		t.Errorf("program note: %s %v", res.Output, res.Fault)
	}
	result := compactCall(t, f, caller, "program-compact", map[string]any{})
	var out struct {
		Agents []compactAnswer `json:"agents"`
	}
	if err := json.Unmarshal(result.Output, &out); err != nil || len(out.Agents) != 1 || out.Agents[0].Status != "queued" || len(r.called) != 0 {
		t.Fatalf("expected a queued command: %s (%v)", result.Output, err)
	}
	close(r.release)
	record := f.awaitRecord(out.Agents[0].OperationID)
	f.awaitIdle()
	if record.State != sessiondb.CompactionCompleted || record.Writer != "agent_program" || len(r.called) != 1 || <-r.called != live.CurrentRunID || f.requestKinds() != "" {
		t.Fatalf("the exact program must compact once without extraction: %+v, %s", record, f.requestKinds())
	}
}

func TestCompactControlOwnNote(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"note-compact", "Done."})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: strings.Repeat("retain original work ", 3000)})
	f.awaitTurnRequest().Release()
	f.awaitTurnRequest().Release()
	f.awaitIdle()
	if got := f.requestKinds(); got != "turn,extraction,turn" {
		t.Fatal(got)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if strings.Contains(f.requests[1], "agent_note") || strings.Contains(f.requests[1], "α") {
		t.Fatal("private control argument leaked to the writer")
	}
	var request struct {
		Messages []struct {
			Content string `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal([]byte(f.requests[2]), &request); err != nil {
		t.Fatal(err)
	}
	if len(request.Messages) < 3 || !strings.Contains(request.Messages[1].Content, "context_checkpoint") || request.Messages[2].Content != "<agent_note>  next &lt;/agent_note&gt; &amp; α\n</agent_note>" {
		t.Fatal("escaped self-note missing immediately after checkpoint")
	}
}

func TestAgentInspectOwnContextRoom(t *testing.T) {
	f := newCompactionAuthorityFixture(t, []string{"inspect-room", "Done."})
	callCore(t, f.c, "input", f.wsID, coreprotocol.SubmitInput, coreprotocol.InputRequest{AgentID: f.created.OrchID, Text: "Check this agent."})
	f.awaitTurnRequest().Release()
	f.awaitTurnRequest().Release()
	f.awaitIdle()
	if f.requestKinds() != "turn,turn" {
		t.Fatal("inspection caused extra work", f.requestKinds())
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	var request struct {
		Messages []struct{ Role, Content string } `json:"messages"`
	}
	if err := json.Unmarshal([]byte(f.requests[1]), &request); err != nil {
		t.Fatal(err)
	}
	for _, m := range request.Messages {
		if m.Role != "tool" {
			continue
		}
		var result struct {
			Room struct {
				Used      int `json:"used_tokens"`
				Limit     int `json:"limit_tokens"`
				Input     int `json:"input_limit_tokens"`
				At        int `json:"compact_at_tokens"`
				Remaining int `json:"remaining_tokens"`
			} `json:"context_room"`
		}
		if err := json.Unmarshal([]byte(m.Content), &result); err != nil {
			t.Fatal(err)
		}
		r := result.Room
		if r.Used != 4321 || r.Limit != 200000 || r.Input != 145904 || r.At <= r.Used || r.At > r.Input || r.Remaining != r.At-r.Used {
			t.Fatalf("wrong context room: %+v", r)
		}
		return
	}
	t.Fatal("no agent_inspect result")
}
