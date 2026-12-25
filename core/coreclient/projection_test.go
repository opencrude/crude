package coreclient

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"crude/workspace/agentstate"
	"crude/workspace/transcript"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/core/coreprotocol"
	"crude/types/activity"
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
)

func projectionFixture() coreprotocol.WorkspaceSnapshot {
	pad := 3
	return coreprotocol.WorkspaceSnapshot{ID: "w", Root: "/project", Revision: 1,
		Settings: coreprotocol.ShellSettings{Theme: setting.Theme{PadLeft: &pad}},
		Sessions: []coreprotocol.SessionSnapshot{{ID: "s", AgentID: "root", Settings: coreprotocol.SessionSettings{Model: "next-model"},
			References: []sessiondb.Reference{{ID: "ref", SessionID: "s", Kind: sessiondb.KindPastedImage, Content: "not-decoded-or-written", Label: "[image]"}}}},
		Agents: []agentstate.Snapshot{
			{ID: "child", ParentID: "root", SessionID: "s", Label: "Child", ConversationRevision: 1,
				Messages: []conversation.Message{{InternalID: "c", Role: conversation.RoleAssistant, Content: "child text"}}},
			{ID: "root", SessionID: "s", Label: "Root", Running: true, Yolo: true, ConversationRevision: 1,
				Messages: []conversation.Message{{InternalID: "m", Role: conversation.RoleAssistant, Content: "a", ReferenceLabels: []string{"original"},
					Collaboration: &provider.CollaborationAttribution{RecipientIDs: []string{"recipient"}}}},
				Activity: statuscenter.AgentActivityView{Active: true, Plan: &activity.Plan{Steps: []activity.Step{{Text: "original"}}}}},
		}}
}

func newProjection(t *testing.T, snapshot coreprotocol.WorkspaceSnapshot) *WorkspaceView {
	t.Helper()
	v, err := NewWorkspaceView(nil, mustDetach(t, snapshot))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestWorkspaceViewYoloFollowsRootAcrossPartialUpdates(t *testing.T) {
	snapshot := projectionFixture()
	snapshot.Agents = append(snapshot.Agents,
		agentstate.Snapshot{ID: "grandchild", ParentID: "child", SessionID: "s"},
		agentstate.Snapshot{ID: "unrelated"})
	view := newProjection(t, snapshot)
	check := func(want bool) {
		t.Helper()
		for _, id := range []string{"root", "child", "grandchild"} {
			if view.YoloForAgent(id) != want || view.YoloForAgent("unrelated") {
				t.Fatalf("YOLO for %s must follow only its own root (%v)", id, want)
			}
		}
	}
	check(true)
	apply := func(revision uint64, state agentstate.Snapshot, enabled bool) {
		t.Helper()
		state.Yolo, state.Messages = enabled, nil
		if _, err := view.ApplyChanges(coreprotocol.AgentChangesResult{Revision: revision, Agents: []coreprotocol.AgentDelta{{
			State: state, Conversation: transcript.Delta{BaseRevision: 1, Revision: 1},
		}}}); err != nil {
			t.Fatal(err)
		}
	}
	apply(2, snapshot.Agents[1], false)
	check(false)
	apply(3, snapshot.Agents[0], true)
	check(false)
	apply(4, snapshot.Agents[1], true)
	check(true)
}

func TestAgentReasoningLevelFollowsItsOwnConnection(t *testing.T) {
	snapshot := projectionFixture()
	snapshot.Sessions[0].Settings.ThinkingEffort = "xhigh"
	snapshot.Agents[1].TurnIdentity = conversation.TurnIdentity{ModelID: "old", ThinkingEffort: "medium"}
	snapshot.Agents[0].TurnIdentity = conversation.TurnIdentity{ModelID: "worker", ThinkingEffort: "low"}
	view := newProjection(t, snapshot)
	if root, child := view.AgentModelIdentity("root"), view.AgentModelIdentity("child"); root.ModelID != "next-model" || root.ThinkingEffort != "xhigh" || child.ModelID != "worker" || child.ThinkingEffort != "low" {
		t.Fatalf("wrong model or effort: root=%+v child=%+v", root, child)
	}
}

func TestWorkspaceViewIndependentStreamStablePointers(t *testing.T) {
	snapshot := projectionFixture()
	a, b := newProjection(t, snapshot), newProjection(t, snapshot)
	node, state, retained := a.AgentMgr.Node("root"), a.AgentMgr.Node("root").State, a.AgentMgr.Node("root").State.Messages
	session, settings, refs := a.Sessions[0], a.Sessions[0].Settings, a.Sessions[0].RefStore
	if a.AgentMgr.Node("child").Parent != node || a.SessionForAgent("child") != session || session.AgentState != state {
		t.Fatal("family not installed")
	}
	for _, id := range []string{"root", "child"} {
		if pane := a.PaneMgr.Get(id); pane == nil || pane.Messages != a.AgentMgr.Node(id).State.Messages {
			t.Fatalf("%s pane is not bound to its canonical replica transcript", id)
		}
	}
	if node == b.AgentMgr.Node("root") || state == b.AgentMgr.Node("root").State {
		t.Fatal("clients share mutable state")
	}
	message := conversation.Message{InternalID: "m", Role: conversation.RoleAssistant, Content: "accepted whole token body"}
	delta := coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{{
		State:        agentstate.Snapshot{ID: "root", SessionID: "s", Label: "Root", Running: true, ConversationRevision: 2},
		Conversation: transcript.Delta{BaseRevision: 1, Revision: 2, Upserts: []conversation.Message{message}},
	}}}
	for _, view := range []*WorkspaceView{a, b} {
		// Each client decodes its own batch from the wire.
		changed, err := view.ApplyChanges(mustDetach(t, delta))
		if err != nil || len(changed) != 1 {
			t.Fatalf("apply: %v %v", changed, err)
		}
		if _, err := view.ApplyChanges(mustDetach(t, delta)); err != nil {
			t.Fatal(err)
		}
		messages := view.AgentMgr.Node("root").State.Messages.Messages()
		if len(messages) != 1 || messages[0].Content != message.Content || view.Revisions()["root"] != 2 {
			t.Fatalf("tokens duplicated or wrong cursor: %+v", messages)
		}
	}
	if a.AgentMgr.Node("root") != node || node.State != state || state.Messages != retained || a.Sessions[0] != session {
		t.Fatal("delta replaced stable identities")
	}
	snapshot.Revision = 3
	snapshot.Agents[1].Messages = []conversation.Message{message}
	snapshot.Agents[1].ConversationRevision = 2
	if err := a.InstallSnapshot(snapshot); err != nil {
		t.Fatal(err)
	}
	if a.AgentMgr.Node("root") != node || node.State != state || state.Messages != retained || a.Sessions[0] != session || session.Settings != settings || session.RefStore != refs {
		t.Fatal("resync replaced identities")
	}
	if !a.YoloForAgent("root") || !a.AgentTurnActive("root") || a.AgentModelIdentity("root").ModelID != "next-model" {
		t.Fatal("metadata not installed")
	}
	if _, err := a.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 4, Removed: []string{"root"}}); err != nil {
		t.Fatal(err)
	}
	if a.AgentMgr.Count() != 0 || a.SessionForAgent("child") != nil || len(a.Revisions()) != 0 {
		t.Fatal("removed family retained")
	}
	if len(a.PaneMgr.Panes()) != 0 {
		t.Fatal("removed family retained replica panes")
	}
	if session.AgentState != nil {
		t.Fatal("removed root retained by session")
	}
	if b.AgentMgr.Count() != 2 {
		t.Fatal("removal affected other client")
	}
}

func TestWorkspaceViewDetachedNestedData(t *testing.T) {
	snapshot := projectionFixture()
	v := newProjection(t, snapshot)
	snapshot.Agents[1].Messages[0].Collaboration.RecipientIDs[0] = "mutated"
	snapshot.Agents[1].Messages[0].ReferenceLabels[0] = "mutated"
	snapshot.Agents[1].Activity.Plan.Steps[0].Text = "mutated"
	*snapshot.Settings.Theme.PadLeft = 99
	message := v.AgentMgr.Node("root").State.Messages.Messages()[0]
	if message.Collaboration.RecipientIDs[0] != "recipient" || message.ReferenceLabels[0] != "original" {
		t.Fatal("snapshot aliases nested message data")
	}
	view := v.AgentActivity("root")
	view.Plan.Steps[0].Text = "consumer mutation"
	if v.AgentActivity("root").Plan.Steps[0].Text != "original" {
		t.Fatal("activity read exposes retained mutable slices")
	}
	settings := v.LoadAppSettings()
	*settings.Theme.PadLeft = 88
	if *v.LoadAppSettings().Theme.PadLeft != 3 {
		t.Fatal("settings alias producer or reader")
	}
	ref, ok := v.Sessions[0].RefStore.Reference("ref")
	if !ok || ref.Content != "not-decoded-or-written" || ref.FilePath != "" {
		t.Fatal("reference cache performed attachment I/O")
	}
	delta := coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{{
		State: agentstate.Snapshot{ID: "root", SessionID: "s", ConversationRevision: 2,
			Activity: statuscenter.AgentActivityView{Plan: &activity.Plan{Steps: []activity.Step{{Text: "delta plan"}}}}},
		Conversation: transcript.Delta{BaseRevision: 1, Revision: 2, Upserts: []conversation.Message{{InternalID: "m", ReferenceLabels: []string{"delta label"}}}},
	}}}
	if _, err := v.ApplyChanges(mustDetach(t, delta)); err != nil {
		t.Fatal(err)
	}
	delta.Agents[0].State.Activity.Plan.Steps[0].Text = "changed producer"
	delta.Agents[0].Conversation.Upserts[0].ReferenceLabels[0] = "changed producer"
	if v.AgentActivity("root").Plan.Steps[0].Text != "delta plan" || v.AgentMgr.Node("root").State.Messages.Messages()[0].ReferenceLabels[0] != "delta label" {
		t.Fatal("delta retains producer-owned nested values")
	}
}

func TestWorkspaceViewRejectsGapAndInvalidBatchAtomically(t *testing.T) {
	v := newProjection(t, projectionFixture())
	root := v.AgentMgr.Node("root")
	valid := coreprotocol.AgentDelta{State: agentstate.Snapshot{ID: "root", SessionID: "s", ConversationRevision: 2},
		Conversation: transcript.Delta{BaseRevision: 1, Revision: 2, Upserts: []conversation.Message{{InternalID: "m", Content: "new"}}}}
	invalid := coreprotocol.AgentDelta{State: agentstate.Snapshot{ID: "child", ParentID: "root", SessionID: "s", ConversationRevision: 3},
		Conversation: transcript.Delta{BaseRevision: 2, Revision: 3}}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{valid, invalid}}); !errors.Is(err, ErrResync) {
		t.Fatalf("gap accepted: %v", err)
	}
	if v.Revision() != 1 || root.State.Messages.Messages()[0].Content != "a" {
		t.Fatal("invalid batch partially installed")
	}
	valid.Conversation.Order = []string{"m", "unavailable"}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{valid}}); !errors.Is(err, ErrResync) {
		t.Fatalf("bad order accepted: %v", err)
	}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 0, Removed: []string{"root"}}); err != nil || v.AgentMgr.Node("root") != root {
		t.Fatal("stale delta changed inventory")
	}
}

func TestWorkspaceViewTextAppendBatchAtomicAndIdentity(t *testing.T) {
	v := newProjection(t, projectionFixture())
	retained := v.AgentMgr.Node("root").State.Messages
	root := coreprotocol.AgentDelta{State: agentstate.Snapshot{ID: "root", SessionID: "s", ConversationRevision: 2},
		Conversation: transcript.Delta{BaseRevision: 1, Revision: 2,
			Appends: []transcript.TextAppend{{InternalID: "m", Offset: 1, Text: " new content"}}}}
	child := coreprotocol.AgentDelta{State: agentstate.Snapshot{ID: "child", ParentID: "root", SessionID: "s", ConversationRevision: 2},
		Conversation: transcript.Delta{BaseRevision: 1, Revision: 2,
			Appends: []transcript.TextAppend{{InternalID: "c", Offset: 999, Text: "must fail"}}}}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{root, child}}); !errors.Is(err, ErrResync) {
		t.Fatalf("invalid append accepted: %v", err)
	}
	if v.Revision() != 1 || retained.Messages()[0].Content != "a" {
		t.Fatal("batch partially applied before offset validation")
	}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{root}}); err != nil {
		t.Fatal(err)
	}
	if v.AgentMgr.Node("root").State.Messages != retained || v.PaneMgr.Get("root").Messages != retained || retained.Messages()[0].Content != "a new content" {
		t.Fatal("append did not update retained renderer conversation identity")
	}
}

func TestWorkspaceViewUsageScopes(t *testing.T) {
	snapshot := projectionFixture()
	snapshot.Agents[1].Usage = statuscenter.UsageSummary{Requests: 2, Turns: 1, TurnsKnown: true, ContextUsed: statuscenter.UsageValue{Value: 123, Known: true},
		Output: statuscenter.UsageValue{Value: 10, Known: true, Confidence: statuscenter.ConfidenceMeasured}, Cost: statuscenter.CostValue{USD: 1, Known: true}}
	snapshot.Agents[0].Usage = statuscenter.UsageSummary{Requests: 1, Turns: 0, TurnsKnown: false,
		Output: statuscenter.UsageValue{Value: 5, Known: false}, Cost: statuscenter.CostValue{USD: 2, Known: false}}
	v := newProjection(t, snapshot)
	summary, ok := v.UsageSummary("root", statuscenter.UsageSession)
	if !ok || summary.Requests != 3 || summary.Output.Value != 15 || summary.Output.Known || summary.Cost.Known || summary.Cost.USD != 3 || summary.TurnsKnown || summary.ContextUsed.Value != 123 {
		t.Fatalf("wrong scoped accounting: %+v", summary)
	}
	child, _ := v.UsageSummary("child", statuscenter.UsageSubtree)
	if child.Requests != 1 {
		t.Fatal("subtree borrowed parent accounting")
	}
	// The view keeps a total between frames, but not past a new request.
	paid := snapshot.Agents[0]
	paid.Usage.Requests, paid.Usage.Cost = 2, statuscenter.CostValue{USD: 5, Known: true}
	delta := coreprotocol.AgentDelta{State: paid, Conversation: transcript.Delta{BaseRevision: 1, Revision: 1}}
	if _, err := v.ApplyChanges(coreprotocol.AgentChangesResult{Revision: 2, Agents: []coreprotocol.AgentDelta{delta}}); err != nil {
		t.Fatal(err)
	}
	if summary, _ = v.UsageSummary("root", statuscenter.UsageSession); summary.Requests != 4 || summary.Cost.USD != 6 {
		t.Fatalf("the session total did not follow the child's request: %+v", summary)
	}
}

// mustDetach models the wire: every client decodes its own copy of a batch.
func mustDetach[T any](t *testing.T, value T) T {
	t.Helper()
	var out T
	data, err := json.Marshal(value)
	if err == nil {
		err = json.Unmarshal(data, &out)
	}
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// validateChanges reports the agent whose parent is missing, not the
// agent the outer loop happened to start from. The previous message used
// the outer-loop `parent` and `id`, so for a chain A -> B -> C with C
// removed it said "missing parent B for A" even though B was present and
// the actually-missing node was C (the parent of B).
func TestWorkspaceViewMissingParentNamesTheOrphanedAgent(t *testing.T) {
	v := newProjection(t, projectionFixture())
	// Build a chain A -> B -> C with C absent, so B's parent is the
	// missing node C. Drop the fixture's existing agents to isolate the
	// structural check.
	v.agents = map[string]agentstate.Snapshot{
		"A": {ID: "A", ParentID: "B"},
		"B": {ID: "B", ParentID: "C"},
	}
	err := v.validateChanges(coreprotocol.AgentChangesResult{})
	if err == nil {
		t.Fatal("missing-parent chain accepted")
	}
	if !errors.Is(err, ErrResync) {
		t.Fatalf("expected ErrResync, got %v", err)
	}
	// The orphan is B (its parent C is absent); A is present and is not
	// named. The previous message named B as the parent and A as the id.
	if !strings.Contains(err.Error(), "missing parent C for B") {
		t.Fatalf("error does not name the orphaned agent B and its missing parent C: %v", err)
	}
	if strings.Contains(err.Error(), "missing parent B for A") {
		t.Fatalf("error still uses the old wrong message: %v", err)
	}
}
