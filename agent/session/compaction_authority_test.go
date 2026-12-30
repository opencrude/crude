package session

import (
	"context"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	"crude/internal/logger"
	"crude/internal/providersim"
	"crude/types/conversation"
	recoverytypes "crude/types/recovery"
	"crude/workspace/commandrun"
)

// compactableSession is an idle session with durable context and a scripted
// extraction connection.
func compactableSession(t *testing.T) (*Session, *atomic.Int32) {
	t.Helper()
	var extractions atomic.Int32
	server := providersim.New(t)
	server.Respond(func(providersim.Request) providersim.Turn {
		extractions.Add(1)
		return providersim.Text("<<<intent>>>\n- keep the request\n<<<work>>>\n- evidence retained\n<<<state>>>\n- clean\n<<<continuation>>>\n- None").WithoutUsage()
	})
	history := denseToolHistory()
	lg, err := logger.New(logger.Options{HomeDir: t.TempDir(), SessionID: "authority"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lg.Close() })
	db := sessiondb.OpenAndMigrateAt(t.TempDir())
	t.Cleanup(func() { _ = db.Close() })
	if err := sessiondb.CreateSessionRow(db, "authority"); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.SaveContextState(db, "authority", "authority", sessiondb.ContextState{
		AgentID: "authority", Generation: 1, Reason: "turn_complete", Messages: history,
	}); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig()
	profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
	profile.Categories[CategoryDefault] = CategoryConfig{AccountID: "account", Model: "authority-main-model"}
	profile.Categories[CategoryErrand] = CategoryConfig{AccountID: "account", Model: "authority-errand-model"}
	cfg.Agents.Profiles[cfg.Agents.ActiveProfile] = profile
	provider.SetModelContext("authority-main-model", 200_000)
	provider.SetModelContext("authority-errand-model", 200_000)
	account := cfg.Accounts["account"]
	connection := account.Connection
	connection.ProviderURL = server.BaseURL(providersim.Chat)
	account.Connection = connection
	cfg.Accounts["account"] = account
	return &Session{
		logger: lg, msgs: append([]provider.ChatMessage(nil), history...),
		activeContext: append([]provider.ChatMessage(nil), history...), contextGeneration: 1,
		cfg: cfg, sessionID: "authority", db: db,
	}, &extractions
}

// The reported failure: a running background command (or a child, or a
// finishing history snapshot) made the session look busy, and the core
// refused the human's /compact. None of them owns the context.
func TestHumanCompactionIsNotBlockedByWorkThatOnlyLooksBusy(t *testing.T) {
	s, extractions := compactableSession(t)
	manager := commandrun.New()
	defer manager.CloseAndWait()
	s.asyncMgr = manager
	if _, err := manager.Start("long-build", promotionHelperCommand("sleep"), t.TempDir(), 0); err != nil {
		t.Fatal(err)
	}
	s.historyFinalizers.Add(1)
	defer s.historyFinalizers.Add(-1)
	if !s.IsTurnActive() {
		t.Fatal("fixture does not reproduce the busy-looking session")
	}
	result := s.HandleCompact()
	if result.Error != "" || result.Cancelled || extractions.Load() != 1 || len(s.activeContext) >= len(s.msgs) {
		t.Fatalf("compact result=%+v extractions=%d active=%d", result, extractions.Load(), len(s.activeContext))
	}
	if running := manager.List(); len(running) != 1 || running[0].Status != commandrun.AsyncRunning {
		t.Fatalf("compaction disturbed the background command: %+v", running)
	}
}

// A finishing turn still holds the gate (its epilogue). The request is
// admitted at once, waits for the gate, and then compacts; new turns cannot
// start in between.
func TestHumanCompactionWaitsForFinishingTurnInsteadOfRefusing(t *testing.T) {
	s, extractions := compactableSession(t)
	s.turnGate.RLock()
	prepared, early := s.PrepareCompaction(s.sessionID)
	if early.Error != "" || prepared.Run == nil {
		s.turnGate.RUnlock()
		t.Fatalf("finishing turn refused /compact: %+v", early)
	}
	done := make(chan conversation.CompactResultMsg, 1)
	go func() { done <- prepared.Run() }()
	select {
	case <-done:
		s.turnGate.RUnlock()
		t.Fatal("compaction overlapped the turn that still owns the context")
	case <-time.After(100 * time.Millisecond):
	}
	if !s.compactionActive(s.sessionID) || !s.shouldQueueInput(s.sessionID) {
		s.turnGate.RUnlock()
		t.Fatal("waiting compaction did not hold admission for new input")
	}
	s.turnGate.RUnlock()
	select {
	case result := <-done:
		if result.Error != "" || result.Cancelled || extractions.Load() != 1 || len(s.activeContext) >= len(s.msgs) {
			t.Fatalf("compaction after the wait=%+v extractions=%d", result, extractions.Load())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("compaction did not start after the turn released the gate")
	}
}

func TestStopCancelsCompactionWaitingForTurnGate(t *testing.T) {
	s, extractions := compactableSession(t)
	s.turnGate.RLock()
	defer s.turnGate.RUnlock()
	prepared, early := s.PrepareCompaction(s.sessionID)
	if prepared.Run == nil {
		t.Fatalf("prepare=%+v", early)
	}
	done := make(chan bool, 1)
	go func() { done <- prepared.Run().Cancelled }()
	time.Sleep(20 * time.Millisecond)
	if !s.CancelCompaction(s.sessionID) {
		t.Fatal("waiting compaction did not accept Stop")
	}
	select {
	case cancelled := <-done:
		if !cancelled {
			t.Fatal("Stop did not report cancellation")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop could not interrupt the gate wait")
	}
	if extractions.Load() != 0 || s.compactionActive("") {
		t.Fatal("cancelled compaction ran or kept admission")
	}
	records := s.CompactionRecords(s.sessionID)
	if len(records) != 1 || records[0].State != sessiondb.CompactionCancelled {
		t.Fatalf("cancelled wait left no visible outcome: %+v", records)
	}
}

// A running turn accepts the request instead of refusing it. Repeats report
// the request already accepted, the run takes it exactly once, and a turn
// that has sealed its end sends later requests to the exclusive path.
func TestActiveTurnAcceptsHumanCompactionOnce(t *testing.T) {
	s, _ := compactableSession(t)
	o := NewOrchestrator(s.sessionID, s)
	s.orchestrators = map[string]*Orchestrator{s.sessionID: o}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.turnGeneration, o.turnCancel = 7, cancel

	prepared, first := s.PrepareCompaction(s.sessionID)
	if prepared.Run != nil || first.Error != "" || first.OperationID == "" || first.Desc != compactionRequestedText {
		t.Fatalf("active turn result=%+v", first)
	}
	if s.compactionActive("") {
		t.Fatal("an accepted in-turn request must not queue steering input")
	}
	if _, again := s.PrepareCompaction(s.sessionID); again.OperationID != first.OperationID || again.Desc != compactionPendingText {
		t.Fatalf("repeat result=%+v", again)
	}
	if o.takeCompactionRequest(6, false) != "" {
		t.Fatal("another turn generation took the request")
	}
	if got := o.takeCompactionRequest(7, false); got != first.OperationID || o.takeCompactionRequest(7, false) != "" {
		t.Fatalf("take=%q want exactly once %q", got, first.OperationID)
	}
	o.finishCompactionRequest(6, first.OperationID)
	o.finishCompactionRequest(7, "another-operation")
	if op, repeat := s.PrepareCompaction(s.sessionID); op.Run != nil || repeat.OperationID != "" || repeat.Desc != compactionRunningText {
		t.Fatalf("repeat during extraction = %+v", repeat)
	}
	o.finishCompactionRequest(7, first.OperationID)
	if o.sealCompactionRequests(7).id != "" {
		t.Fatal("consumed request was handed off again")
	}
	prepared, late := s.PrepareCompaction(s.sessionID)
	if prepared.Run == nil || late.Error != "" {
		t.Fatalf("request after the turn sealed its end=%+v", late)
	}
	s.releaseUnstartedCompaction(prepared.OperationID)
}

func TestStopCannotAdmitAnotherManualCompaction(t *testing.T) {
	for _, taken := range []bool{false, true} {
		s, _ := compactableSession(t)
		o := NewOrchestrator(s.sessionID, s)
		s.orchestrators = map[string]*Orchestrator{s.sessionID: o}
		_, cancel := context.WithCancel(t.Context())
		o.turnGeneration, o.turnCancel = 1, cancel
		_, first := s.PrepareCompaction(o.ID)
		if first.OperationID == "" || taken && o.takeCompactionRequest(1, false) != first.OperationID {
			t.Fatalf("first request = %+v", first)
		}
		o.CancelTurn()
		if op, again := s.PrepareCompaction(o.ID); op.Run != nil || taken && again.Desc != compactionRunningText || !taken && again.OperationID != first.OperationID {
			t.Fatalf("repeat during Stop (taken=%v) = %+v", taken, again)
		}
		handoff := o.sealCompactionRequests(1).id
		if taken && handoff != "" || !taken && handoff != first.OperationID {
			t.Fatalf("handoff (taken=%v) = %q", taken, handoff)
		}
		if op, _ := s.PrepareCompaction(o.ID); op.Run != nil || o.sealCompactionRequests(1).id != "" {
			t.Fatal("repeat raced the turn-end handoff")
		}
		o.endTurn(1)
	}
}

func compactableContext() []provider.ChatMessage {
	return []provider.ChatMessage{provider.NewTextMessage("user", "request")}
}

func TestCompactProgramUsesLiveCommandAndKeepsLocalHistory(t *testing.T) {
	s, writes := compactableSession(t)
	o := NewOrchestrator(s.sessionID, s)
	s.orchestrators = map[string]*Orchestrator{o.ID: o}
	account := s.cfg.Accounts["account"]
	account.Connection.APIStandard = provider.AgentProtocolID
	s.cfg.Accounts[account.ID] = account
	if prepared, answer := s.PrepareControlledCompaction(collaboration.Agent{ID: o.ID}); prepared.Run != nil || answer.Error != noProgramCompact {
		t.Fatalf("unsupported program: %+v", answer)
	}
	human, early := s.PrepareCompaction(o.ID)
	if human.Run == nil || human.Started["writer"] == "agent_program" {
		t.Fatalf("the agent command replaced the person's /compact: %+v", early)
	}
	s.releaseUnstartedCompaction(human.OperationID)
	var calls int
	c := &turnloop.ProgramCompactor{AccountID: account.ID, Available: func() bool { return true }, Run: func(context.Context) error { calls++; return nil }}
	o.programCompact.Store(c)
	count, revision, generation := len(s.activeContext), s.contextRevision, s.contextGeneration
	prepared, answer := s.PrepareControlledCompaction(collaboration.Agent{ID: o.ID})
	if prepared.Run == nil {
		t.Fatal(answer)
	}
	if result := prepared.Run(); result.Error != "" || result.Cancelled || calls != 1 || writes.Load() != 0 || len(s.activeContext) != count || s.contextRevision != revision || s.contextGeneration != generation {
		t.Fatalf("program command replaced local history: %+v", result)
	}
	if records := s.CompactionRecords(o.ID); len(records) != 1 || records[0].State != sessiondb.CompactionCompleted {
		t.Fatalf("program command not settled: %+v", records)
	}
}

func TestCompactControlFreshCheckpointCountsOnlyNewWork(t *testing.T) {
	checkpoint := provider.NewTextMessage("user", "checkpoint")
	checkpoint.Origin = provider.OriginCheckpoint
	note := provider.NewTextMessage("user", "<agent_note>own text</agent_note>")
	note.Origin, note.Visibility = provider.OriginCheckpointNote, provider.VisibilityContextOnly
	history := []provider.ChatMessage{checkpoint, note, provider.NewTextMessage("user", strings.Repeat("retained question ", 10000)), provider.NewTextMessage("assistant", "Checking.")}
	if !checkpointIsFresh(history) {
		t.Fatal("retained request counted as new work")
	}
	if checkpointIsFresh(append(history, provider.NewTextMessage("tool", strings.Repeat("new evidence ", 15000)))) {
		t.Fatal("substantial new work cannot compact")
	}
	if checkpointIsFresh(append(history, provider.NewTextMessage("user", strings.Repeat("new instructions ", 10000)))) {
		t.Fatal("new input after the checkpoint was treated as retained text")
	}
}

func TestCompactControlCannotCrossRunDuringAdmission(t *testing.T) {
	s, _ := compactableSession(t)
	o := NewOrchestrator(s.sessionID, s)
	s.orchestrators = map[string]*Orchestrator{o.ID: o}
	account := s.cfg.Accounts["account"]
	account.Connection.APIStandard = provider.AgentProtocolID
	s.cfg.Accounts[account.ID] = account
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.turnCancel, o.RunID = cancel, "selected"
	o.programCompact.Store(&turnloop.ProgramCompactor{AccountID: account.ID, Available: func() bool {
		o.setCollaborationRun(collaboration.Run{ID: "next"})
		return true
	}, Run: func(context.Context) error { return nil }})
	prepared, answer := s.PrepareControlledCompaction(collaboration.Agent{ID: o.ID, CurrentRunID: "selected"})
	if answer.Error == "" || prepared.Run != nil || o.compactionRequest.id != "" {
		t.Fatalf("another run accepted the previous run's request: %+v", answer)
	}
}

func TestSelfNoteBelongsToOneRecovery(t *testing.T) {
	s, _ := compactableSession(t)
	o := NewOrchestrator(s.sessionID, s)
	s.orchestrators = map[string]*Orchestrator{o.ID: o}
	_, cancel := context.WithCancel(t.Context())
	defer cancel()
	o.turnGeneration, o.turnCancel, o.RunID = 7, cancel, "active"
	s.recoverySlots = map[string]*recoverySlot{o.ID: {id: "same", generation: 7, wake: make(chan struct{}, 1)}}
	target := collaboration.Agent{ID: o.ID, CurrentRunID: o.RunID}
	p, r := s.RequestSelfCompaction(t.Context(), target, "original")
	if p.Decision != "queued" || r.OperationID == "" {
		t.Fatal(p.Decision, r.Error)
	}
	if p2, _ := s.RequestSelfCompaction(t.Context(), target, "replacement"); p2.Decision != "already_requested" {
		t.Fatal(p2.Decision)
	}
	if req, err := resumeCompactionNote(t.Context(), s.db, o.ID, "different"); err != nil || req.id != "" {
		t.Fatal("wrong incident", err)
	}
	req, err := resumeCompactionNote(t.Context(), s.db, o.ID, "same")
	if err != nil || req.id == r.OperationID || req.take() == "" || req.noteFor(req.id) != "original" || req.take() != "" {
		t.Fatal("recovery lost or repeated the first note", err)
	}
	if err := sessiondb.SaveCompactionRecord(s.db, sessiondb.CompactionRecord{OperationID: req.id, SessionID: s.sessionID, AgentID: o.ID, State: sessiondb.CompactionCancelled, Trigger: "requested", Role: "root"}); err != nil {
		t.Fatal(err)
	}
	if again, err := resumeCompactionNote(t.Context(), s.db, o.ID, "same"); err != nil || again.id != "" {
		t.Fatal("cancelled note recovered", err)
	}
}

// A real reopen rebinds the interrupted root to a new runtime ID. No
// provider runs until Continue; the next checkpoint consumes the note.
func TestInterruptedSelfNoteSurvivesRootRebind(t *testing.T) {
	j := newEpochJourney(t)
	j.finish(t, j.start(t, "keep this task"), strings.Repeat("existing evidence ", 3000))
	oldID := "before-restart"
	checkpoint := sessiondb.RecoveryCheckpoint{Status: recoverytypes.Status{ID: "note-incident", AgentID: oldID, Generation: 7, StartedAt: time.Now()},
		InputAdmitted: true, PendingInput: provider.UserInput{Text: "keep this task", InternalID: j.msgs[0].InternalID},
		Archive: j.msgs, ActiveContext: j.activeContext, ContextOwnerID: j.sessionID, ContextRevision: j.contextRevision, ContextGeneration: j.contextGeneration, ContextReason: j.contextReason}
	if err := sessiondb.SaveRecoveryCheckpoint(j.db, j.sessionID, checkpoint); err != nil {
		t.Fatal(err)
	}
	n := sessiondb.CompactionNote{OwnerID: j.sessionID, IncidentID: checkpoint.Status.ID, OperationID: "before", Text: "only on the resumed checkpoint"}
	if err := sessiondb.SaveCompactionNote(t.Context(), j.db, n); err != nil {
		t.Fatal(err)
	}
	if err := sessiondb.SaveCompactionRecord(j.db, sessiondb.CompactionRecord{OperationID: n.OperationID, SessionID: j.sessionID, AgentID: oldID, State: sessiondb.CompactionExtracting, Trigger: "requested", Role: "root"}); err != nil {
		t.Fatal(err)
	}
	j.reopen(t)
	status := j.pendingRecoveries[j.owner.ID].Status
	if status.ID != n.IncidentID || j.owner.ID == oldID {
		t.Fatal("wrong incident after reopen", status)
	}
	if err := j.RetryRecoveryFor(j.owner.ID, status.ID, status.Generation); err != nil {
		t.Fatal(err)
	}
	next := j.next(t)
	if len(next.Messages) < 3 || next.Messages[2].ContentString() != "<agent_note>"+n.Text+"</agent_note>" {
		t.Error("the resumed request lost its note")
	}
	j.finish(t, next, "finished")
	if pending, err := sessiondb.LoadCompactionNote(t.Context(), j.db, n.OwnerID, n.IncidentID); err != nil || pending.Text != "" {
		t.Fatal("committed checkpoint left pending note", err)
	}
}
