package remote

import (
	"context"
	"testing"

	"crude/workspace/agentstate"
	"crude/workspace/transcript"

	"crude/core/coreclient"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/types/conversation"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace"
)

type stopFixture struct {
	t    *testing.T
	w    *Workspace
	seq  uint64
	turn conversation.TurnIdentity
}

func newStopFixture(t *testing.T) *stopFixture {
	t.Helper()
	turn := conversation.TurnIdentity{Generation: 3, ModelID: "m"}
	running := agentstate.Snapshot{ID: "root", Running: true, Thinking: true, TurnIdentity: turn, ConversationRevision: 1,
		Activity: statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking, Detail: "Thinking"}}}
	view, err := coreclient.NewWorkspaceView(nil, coreprotocol.WorkspaceSnapshot{ID: "w", Root: "/project", Revision: 1, Agents: []agentstate.Snapshot{running}})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := &Workspace{ctx: ctx, view: view, initialized: true, logger: nopLogger{}, topicClients: make(map[string]*coreclient.Client), topicCursors: map[string]uint64{coreprotocol.TopicWorkspace: 1}}
	return &stopFixture{t: t, w: w, seq: 1, turn: turn}
}

// publish installs one core publication of the agent's metadata through the
// shell's real replica commit path.
func (f *stopFixture) publish(state agentstate.Snapshot) {
	f.t.Helper()
	f.seq++
	state.ID, state.ConversationRevision = "root", 1
	batch := publicationBatch{ctx: f.w.ctx, topic: coreprotocol.TopicWorkspace, header: coreprotocol.TopicHeader{Seq: f.seq}, done: make(chan error, 1),
		update: coreprotocol.WorkspaceUpdate{Changes: coreprotocol.AgentChangesResult{Revision: f.seq, Agents: []coreprotocol.AgentDelta{{State: state, Conversation: transcript.Delta{BaseRevision: 1, Revision: 1}}}}}}
	applied := f.w.ApplyReplicaChanges(shellport.ReplicaChangesMsg{Owner: f.w, Batch: batch})
	if err := <-batch.done; err != nil {
		f.t.Fatalf("publication rejected: %v %+v", err, applied.Follow)
	}
}

func (f *stopFixture) publishUnrelated() {
	f.t.Helper()
	f.seq++
	batch := publicationBatch{ctx: f.w.ctx, topic: coreprotocol.TopicWorkspace, header: coreprotocol.TopicHeader{Seq: f.seq}, done: make(chan error, 1),
		update: coreprotocol.WorkspaceUpdate{Changes: coreprotocol.AgentChangesResult{Revision: f.seq}}}
	f.w.ApplyReplicaChanges(shellport.ReplicaChangesMsg{Owner: f.w, Batch: batch})
	if err := <-batch.done; err != nil {
		f.t.Fatalf("unrelated publication rejected: %v", err)
	}
}

func (f *stopFixture) running() agentstate.Snapshot {
	return agentstate.Snapshot{Running: true, Thinking: true, TurnIdentity: f.turn,
		Activity: statuscenter.AgentActivityView{Active: true, Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentThinking, Detail: "Thinking"}}}
}

// stopping reports what the user sees: the agent's turn state and the
// activity strip's phase.
func (f *stopFixture) stopping() bool {
	f.t.Helper()
	state := f.w.view.AgentMgr.Node("root").State
	activity := f.w.AgentActivity("root")
	shown := state.Cancelling && !state.IsActive() && activity.Status.Phase == statuscenter.AgentCancelling && !activity.Active
	if !shown && (state.Cancelling || activity.Status.Phase == statuscenter.AgentCancelling) && state.IsActive() {
		f.t.Fatalf("Stop half applied: cancelling=%v active=%v phase=%s", state.Cancelling, state.IsActive(), activity.Status.Phase)
	}
	return shown
}

func (f *stopFixture) held() bool {
	_, ok := f.w.stops.target("root")
	return ok
}

// Publications the core produced before it admitted Stop keep arriving while
// the turn streams. None of them may resume the turn the user just stopped.
func TestStopStaysVisibleUntilCoreAcknowledges(t *testing.T) {
	f := newStopFixture(t)
	if !f.w.BeginAgentCancellation("root") || !f.stopping() {
		t.Fatal("Stop did not show immediately")
	}
	f.publishUnrelated()
	if !f.held() || !f.stopping() {
		t.Fatal("unrelated workspace metadata was mistaken for a core Stop acknowledgement")
	}
	for range 5 {
		f.publish(f.running())
		if !f.stopping() {
			t.Fatal("an in-flight publication resumed the stopped turn: Stop flashed")
		}
	}
	if f.w.BeginAgentCancellation("root") {
		t.Fatal("a second Stop was admitted while the first is in progress")
	}
	acknowledged := f.running()
	acknowledged.Running, acknowledged.Thinking, acknowledged.Cancelling = false, false, true
	acknowledged.Activity = statuscenter.AgentActivityView{Status: workspace.StoppingStatus(statuscenter.AgentStatusSnapshot{})}
	f.publish(acknowledged)
	if !f.stopping() || f.held() {
		t.Fatal("core acknowledgement did not take over the stopping boundary")
	}
	idle := agentstate.Snapshot{TurnIdentity: f.turn, Activity: statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentCancelled}}}
	f.publish(idle)
	if state := f.w.view.AgentMgr.Node("root").State; state.Cancelling || f.w.AgentActivity("root").Status.Phase != statuscenter.AgentCancelled {
		t.Fatal("finished agent still shows Stopping")
	}
}

// When the turn ends on its own before the core sees Stop, the core refuses
// the Stop. The shell must show the finished agent, not a stuck Stopping.
func TestStopRefusedAfterTurnEndedShowsIdle(t *testing.T) {
	f := newStopFixture(t)
	f.w.BeginAgentCancellation("root")
	f.publish(agentstate.Snapshot{TurnIdentity: f.turn, Activity: statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentCompleted}}})
	if f.stopping() || f.w.view.AgentMgr.Node("root").State.Cancelling || f.held() {
		t.Fatal("finished agent stays at Stopping")
	}
	next := f.running()
	next.TurnIdentity.Generation++
	f.publish(next)
	if f.stopping() || !f.w.view.AgentMgr.Node("root").State.IsActive() {
		t.Fatal("old Stop leaked into the next turn")
	}
}

// The core may publish the terminal result directly, without a separate
// Stopping frame. Recovery and the next compaction can have the same turn ID.
func TestStopFenceReleasesWhenExactWorkSettles(t *testing.T) {
	for _, next := range []string{"parked recovery", "replacement compaction", "turn still stopping"} {
		t.Run(next, func(t *testing.T) {
			f := newStopFixture(t)
			before := f.running()
			before.ActiveCompaction = transcript.TurnStatus{OperationID: "compact-first", Phase: "compaction_extracting"}
			before.Recovery = recovery.Status{ID: "unfinished", State: recovery.Interrupted, Generation: f.turn.Generation}
			f.publish(before)
			if !f.w.BeginAgentCancellation("root") || !f.stopping() {
				t.Fatal("Stop did not show")
			}
			if got := f.w.AgentActivity("root").CompactionPhase; got != "compaction_cancelling" {
				t.Fatalf("the activity strip still shows extraction after Stop: %s", got)
			}
			f.publish(before)
			if !f.stopping() {
				t.Fatal("pre-Stop publication removed Stopping")
			}
			after := before
			switch next {
			case "parked recovery":
				after.ActiveCompaction = transcript.TurnStatus{}
				after.Running, after.Thinking = false, false
				after.Activity = statuscenter.AgentActivityView{Status: statuscenter.AgentStatusSnapshot{Phase: statuscenter.AgentInterrupted}}
			case "replacement compaction":
				after.ActiveCompaction.OperationID = "compact-next"
				after.Activity.Status.Phase = statuscenter.AgentCompacting
			case "turn still stopping":
				after.ActiveCompaction = transcript.TurnStatus{}
				after.Running, after.Thinking, after.Cancelling = false, false, true
				after.Activity = statuscenter.AgentActivityView{Status: workspace.StoppingStatus(statuscenter.AgentStatusSnapshot{})}
			}
			f.publish(after)
			if f.held() || f.stopping() != after.Cancelling {
				t.Fatalf("Stop leaked across operation boundary: %+v", f.w.AgentActivity("root"))
			}
		})
	}
}

// Housekeeping that reconciles every frame must not send unchanged status to
// the core: those calls queued ahead of real work on every tick.
func TestUnchangedIssuesSendNothing(t *testing.T) {
	w := &Workspace{}
	w.services.init()
	s := newStatusReplica(w)
	issue := statuscenter.IssueSnapshot{ID: "lsp:go", Owner: statuscenter.ResourceRef{Kind: statuscenter.ResourceLSP, ID: "go"}, Severity: statuscenter.SeverityError, Summary: "gopls failed", Detail: "exit 1"}
	s.SetIssue(issue)
	s.ResolveIssue("lsp:go")
	sent := 0
	for _, ok := w.services.pop(); ok; _, ok = w.services.pop() {
		sent++
	}
	if sent != 2 {
		t.Fatalf("real changes sent %d mutations, want 2", sent)
	}
	s.SetIssue(issue)
	version := s.Version()
	for range 100 {
		s.SetIssue(issue)
		s.ResolveIssue("lsp:never-reported")
	}
	s.ResolveIssue("lsp:go")
	s.ResolveIssue("lsp:go")
	sent = 0
	for _, ok := w.services.pop(); ok; _, ok = w.services.pop() {
		sent++
	}
	if sent != 2 || s.Version() != version+1 {
		t.Fatalf("frame reconciliation sent %d mutations (want reopen+resolve 2), version moved %d", sent, s.Version()-version)
	}
}
