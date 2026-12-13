package session

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/internal/providersim"
	"crude/workspace/commandrun"
)

func TestStopBlockedQuestionKeepsInboxPassive(t *testing.T) {
	t.Run("direct", func(t *testing.T) { checkQuestionStop(t, false) })
	t.Run("journal_with_storage_failure", func(t *testing.T) { checkQuestionStop(t, true) })
}

func TestStopParkedRootKeepsEvidenceWithoutRestarting(t *testing.T) {
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn { return providersim.Text("New request handled.") })
	home, project := t.TempDir(), t.TempDir()
	s, err := NewWithSessionDir("", modelAttributionConfig(server.BaseURL(providersim.Chat), "parked-stop"), home, home)
	if err != nil {
		t.Fatal(err)
	}
	s.SetWorkDir(project)
	store, err := collaboration.Attach(s.db, project, filepath.Join(home, "locks"))
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); _ = store.Close() })
	s.SetCollaboration(store, "parked-owner")
	sender := newMockEventSender()
	root, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	// A panic releases the live slot and leaves the exact incident parked.
	// Returning an ordinary error would instead exercise a live Stop.
	s.SetBeforeTurnHook(func(context.Context, string) error { panic("simulated owner failure") })
	if !root.SubmitInput(provider.PlainInput("Hold for repair.")) {
		t.Fatal("input rejected")
	}
	status := waitRecoveryEvent(t, sender)
	if root.TurnActive() {
		t.Fatal("recovery still owns a live turn")
	}
	event, err := store.Publish(t.Context(), collaboration.PublishRequest{
		SenderID: root.ID, RecipientIDs: []string{root.ID}, IdempotencyKey: "while-parked",
		Origin: collaboration.OriginRuntime, Kind: collaboration.EventCommandOutcome, Body: "Finished while parked.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.CancelRecoveryFor(root.ID, status.ID, status.Generation); err != nil {
		t.Fatal(err)
	}
	waitControlJourneyAdmission(t, sender, root.ID, event.Event.ID)
	if root.TurnActive() || s.AgentTurnGeneration(root.ID) != status.Generation || len(server.Requests()) != 0 {
		t.Fatal("stopping the incident restarted work")
	}
	s.SetBeforeTurnHook(nil)
	if !root.SubmitInput(provider.PlainInput("Start fresh.")) {
		t.Fatal("fresh input rejected")
	}
	waitControlJourneyTurn(t, sender, root, "completed")
	if len(server.Requests()) != 1 {
		t.Fatal("provider did not receive exactly one fresh request")
	}
}

func TestLateCommandWakeUsesLaunchingAttempt(t *testing.T) {
	s, store, parent, _ := collaborationContractFixture(t)
	root := NewOrchestrator(parent.ID, s)
	for _, test := range []struct {
		state   collaboration.RunState
		passive bool
	}{
		{collaboration.RunCancelled, true},
		{collaboration.RunSucceeded, false},
		{collaboration.RunInterrupted, true},
		{collaboration.RunFailed, false},
	} {
		run, err := store.StartRun(t.Context(), collaboration.StartRunRequest{
			AgentID: parent.ID, RuntimeEpoch: parent.RuntimeEpoch, Origin: collaboration.OriginHuman,
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := store.FinishRun(t.Context(), collaboration.FinishRunRequest{
			RunID: run.ID, AgentID: parent.ID, RuntimeEpoch: parent.RuntimeEpoch, ExpectedVersion: run.Version,
			State: test.state, Outcome: string(test.state),
		}); err != nil {
			t.Fatal(err)
		}
		passive, err := root.stoppedOutcome(collaboration.Event{
			Kind: collaboration.EventCommandOutcome, SenderID: parent.ID, RunID: run.ID, Origin: collaboration.OriginRuntime,
		})
		if err != nil || passive != test.passive {
			t.Fatalf("launch %s: passive=%v err=%v", test.state, passive, err)
		}
	}
}

func checkQuestionStop(t *testing.T, journal bool) {
	t.Helper()
	server := providersim.New(t)
	server.Respond(func(r providersim.Request) providersim.Turn {
		if r.Index == 1 {
			return simTool("question-1", "question", `{"questions":[{"header":"Choice","question":"Which file?"}]}`)
		}
		return providersim.Text("New work handled.").WithoutUsage()
	})
	home, project := t.TempDir(), t.TempDir()
	cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "stop-question")
	cfg.Agents.Enabled = true
	*cfg.Agents.Profiles["default"].MultiAgent = true
	s, err := NewWithSessionDir("", cfg, home, home)
	if err != nil {
		t.Fatal(err)
	}
	s.SetWorkDir(project)
	store, err := collaboration.Attach(s.db, project, filepath.Join(home, "locks"))
	if err != nil {
		s.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close(); _ = store.Close() })
	s.SetCollaboration(store, "question-owner")
	sender := newMockEventSender()
	root, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	peer, err := store.RegisterAgent(t.Context(), collaboration.AgentRegistration{
		ID: "other", Name: "Other", SessionID: "other-session", OwnerInstance: "other-owner",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !root.SubmitInput(provider.PlainInput("Ask me first.")) {
		t.Fatal("input rejected")
	}
	waitEvent(t, sender, "blocking")
	runID, version := root.collaborationRunIdentity()
	generation := s.AgentTurnGeneration(root.ID)
	if ok, _ := s.CancelOrchestrator(root.ID, generation+1); ok {
		t.Fatal("a stale Stop cancelled the question")
	}
	// This job is not a turn-owned process. It may settle after the next
	// run, but its result must never resume the stopped owner.
	release := make(chan struct{})
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	start := func(done <-chan struct{}) {
		t.Helper()
		if _, err := s.asyncMgr.StartTask(t.Context(), "check", "test", project, func(ctx context.Context, _ commandrun.TaskOutput) error {
			select {
			case <-done:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}); err != nil {
			t.Fatal(err)
		}
	}
	start(release)
	if !s.initSubAgentRunner() {
		t.Fatal("missing child owner")
	}
	children := s.SubAgentRunner().Manager()
	child := &turnloop.SubAgentHandle{
		Spec:   turnloop.SubAgentSpec{ID: turnloop.AgentID(peer.ID), ParentID: turnloop.AgentID(root.ID), ParentTurn: generation},
		Cancel: func() {}, RunID: "child-before-stop",
	}
	if err := children.Register(child); err != nil {
		t.Fatal(err)
	}
	defer children.MarkInterrupted(child.Spec.ID)
	for i := range 2 {
		s.publishCommandOutcome(nil, root.ID, runID, commandrun.Info{
			Handle: fmt.Sprintf("toggle-%d", i), Command: "test", PID: 50 + i,
			Status: commandrun.AsyncCompleted, StartedAt: time.Now().Add(-7 * time.Hour), EndedAt: time.Now(),
		})
	}
	publish := func(kind collaboration.EventKind, key string) collaboration.Event {
		t.Helper()
		result, err := store.Publish(t.Context(), collaboration.PublishRequest{
			SenderID: peer.ID, RecipientIDs: []string{root.ID}, IdempotencyKey: key,
			Origin: collaboration.OriginPeer, Kind: kind, Body: key,
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Event
	}
	for i := range 22 {
		publish(collaboration.EventPeerNote, fmt.Sprintf("pending-%d", i))
	}
	for _, kind := range []collaboration.EventKind{
		collaboration.EventPeerReply, collaboration.EventReportPublished, collaboration.EventRunOutcome,
		collaboration.EventQuestionRequest, collaboration.EventPermissionRequest, collaboration.EventControlOutcome,
		collaboration.EventHumanMessage,
	} {
		publish(kind, string(kind))
	}
	request := publish(collaboration.EventWorkRequest, "inbound")
	publish(collaboration.EventWorkRequest, "other-request")
	if _, err := store.Publish(t.Context(), collaboration.PublishRequest{
		SenderID: peer.ID, RecipientIDs: []string{root.ID}, IdempotencyKey: "revision",
		RequestID: request.RequestID, RequestRevision: 2, Kind: collaboration.EventWorkRevision,
		Origin: collaboration.OriginPeer, Body: "Changed the scope.",
	}); err != nil {
		t.Fatal(err)
	}
	outbound, err := store.Publish(t.Context(), collaboration.PublishRequest{
		SenderID: root.ID, RecipientIDs: []string{peer.ID}, IdempotencyKey: "outbound",
		Kind: collaboration.EventWorkRequest, Origin: collaboration.OriginPeer, Body: "Check the result.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Publish(t.Context(), collaboration.PublishRequest{
		SenderID: peer.ID, RecipientIDs: []string{root.ID}, IdempotencyKey: "accept",
		RequestID: outbound.Event.RequestID, RequestRevision: 1, Kind: collaboration.EventRequestDisposition,
		Origin: collaboration.OriginPeer, Body: "Accepted.", References: []collaboration.Reference{{Kind: "disposition", ID: "accepted"}},
	}); err != nil {
		t.Fatal(err)
	}
	page, err := store.Page(t.Context(), collaboration.PageQuery{RecipientID: root.ID, Limit: 64})
	if err != nil || len(page.Events) != 35 {
		t.Fatalf("queued events=%d err=%v", len(page.Events), err)
	}
	if journal {
		if _, err := s.db.Exec(`CREATE TRIGGER reject_stop_evidence BEFORE INSERT ON immutable_message_identities
			WHEN NEW.internal_id='` + page.Events[0].ID + `' BEGIN SELECT RAISE(ABORT, 'storage unavailable'); END`); err != nil {
			t.Fatal(err)
		}
		if _, err := store.Publish(t.Context(), collaboration.PublishRequest{
			SenderID: "human", Origin: collaboration.OriginHuman, Kind: collaboration.EventLifecycleControl,
			IdempotencyKey: "stop-question", RecipientIDs: []string{root.ID}, RunID: runID, Body: "Stop.",
			References: []collaboration.Reference{{Kind: "control", ID: "cancel", Revision: int(version)}},
		}); err != nil {
			t.Fatal(err)
		}
	} else if ok, run := s.CancelOrchestrator(root.ID, generation); !ok || run.ID != runID || run.Version != version {
		t.Fatalf("Stop did not target the question: %+v", run)
	}
	waitControlJourneyTurn(t, sender, root, "cancelled")
	if journal {
		// New work arriving during retry must neither run ahead of the old
		// evidence nor become part of the passive prefix.
		publish(collaboration.EventPeerNote, "fresh")
		time.Sleep(650 * time.Millisecond)
		var version int
		if err := s.db.QueryRow(`SELECT version FROM collaboration_deliveries WHERE event_id=?`, page.Events[0].ID).Scan(&version); err != nil {
			t.Fatal(err)
		}
		if version < 3 || version > 7 || len(server.Requests()) != 1 {
			t.Fatalf("failed admission was skipped, spun or woke the agent: version=%d calls=%d", version, len(server.Requests()))
		}
		if _, err := s.db.Exec(`DROP TRIGGER reject_stop_evidence`); err != nil {
			t.Fatal(err)
		}
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if got := len(server.Requests()); !journal && got != 1 {
			t.Fatalf("Stop restarted the provider for a queued result: %d calls", got)
		}
		state, _, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
		if err != nil {
			t.Fatal(err)
		}
		counts := make(map[string]int)
		for _, m := range state.Messages {
			counts[m.InternalID]++
		}
		missing := 0
		for _, e := range page.Events {
			if e.ID == request.ID {
				if counts[e.ID] != 0 {
					t.Fatal("Stop revived a superseded request")
				}
				continue
			}
			if counts[e.ID] != 1 {
				missing++
			}
		}
		if missing == 0 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d results not retained exactly once", missing)
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !journal {
		publish(collaboration.EventPeerNote, "fresh")
	}
	waitControlJourneyTurn(t, sender, root, "completed")
	if got := len(server.Requests()); got != 2 {
		t.Fatalf("fresh input should wake once: calls=%d", got)
	}
	close(release)
	release = nil
	for {
		e := waitEvent(t, sender, "collaboration_message").data.(collaboration.Event)
		if e.Command != nil && e.Command.TaskID != "" {
			if e.RunID != runID || e.Command.Status != "completed" {
				t.Fatalf("late job lost its launch identity or was killed: %+v", e)
			}
			break
		}
	}
	for _, kind := range []collaboration.EventKind{collaboration.EventReportPublished, collaboration.EventRunOutcome} {
		event, err := store.Publish(t.Context(), collaboration.PublishRequest{
			SenderID: peer.ID, RecipientIDs: []string{root.ID}, IdempotencyKey: "late-" + string(kind),
			Origin: collaboration.OriginRuntime, Kind: kind, Body: "late evidence", RunID: child.RunID,
		})
		if err != nil {
			t.Fatal(err)
		}
		waitControlJourneyAdmission(t, sender, root.ID, event.Event.ID)
	}
	if got := len(server.Requests()); got != 2 || root.TurnActive() || s.AgentTurnGeneration(root.ID) != generation+1 {
		t.Fatalf("late evidence created a turn: calls=%d", got)
	}
	// Reuse the task key outside the cancelled run. A normal idle job still wakes.
	done := make(chan struct{})
	close(done)
	start(done)
	waitControlJourneyTurn(t, sender, root, "completed")
	if got := len(server.Requests()); got != 3 {
		t.Fatalf("independent job should wake once: calls=%d", got)
	}
}
