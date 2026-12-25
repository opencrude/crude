package session

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
)

// A turn that is still open when Crude exits after an earlier resume must not
// make the session unopenable. Resume once rebuilt history from the lossy
// transcript projection, so the next recovery checkpoint dropped provider replay
// facts and conflicted with the immutable identities on the following restart.
func TestResumedSessionReopensAfterInterruptedTurn(t *testing.T) {
	for _, protocol := range provider.ModelAPIProtocols() {
		t.Run(protocol.Info().ID, func(t *testing.T) {
			testInterruptedTurnReopen(t, protocol.Info().ID)
		})
	}
}

// The active context keeps a steering message until a compaction answers it.
// The run that follows a restart must not store that message again after the
// sealed archive: the session could then not be opened after a crash.
func TestSteeringOfEarlierTurnDoesNotBlockReopenAfterCrash(t *testing.T) {
	for _, repeated := range []bool{false, true} {
		t.Run(fmt.Sprintf("repeated=%t", repeated), func(t *testing.T) { testSteeringReopen(t, repeated) })
	}
}

func testSteeringReopen(t *testing.T, repeated bool) {
	wire := providersim.Chat
	gate := providersim.NewGate()
	defer gate.Release()
	server := providersim.New(t)
	answer := providersim.Text("accepted answer")
	server.Script(answer, answer.WithGate(gate))
	home, directory := t.TempDir(), t.TempDir()
	cfg := modelAttributionConfig(server.BaseURL(wire), "steering-reopen")
	submit := func(s *Session, o *Orchestrator, id string) {
		t.Helper()
		intent, err := s.PrepareInputAdmission(o.ID, provider.UserInput{InternalID: id, Text: id}, 1)
		if err != nil {
			t.Fatal(err)
		}
		if result := s.CommitInputAdmission(t.Context(), intent); result.Status != InputAdmissionAccepted {
			t.Fatalf("input was not accepted: %+v", result)
		}
	}
	s, err := NewWithSessionDir("steering-reopen", cfg, home, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	steering := collaborationMessage(collaboration.PendingDelivery{Event: collaboration.Event{ID: "steering", Origin: collaboration.OriginHuman, Kind: collaboration.EventHumanSteering, RunID: "run", Body: "use the other file"}})
	steering.Origin = provider.OriginHumanSteering
	when := time.Now()
	delta := contextDelta(steering, canonicalizeDisplayMeta(steering, sessiondb.DisplayMeta{DisplayRole: "user", DisplayContent: "use the other file"}, "", 0, when), 1, when, "root")
	s.msgsMu.Lock()
	_, err = s.publishRootContext(sessiondb.ContextPublication{Mutation: sessiondb.ContextMutation{Append: []sessiondb.ContextMessageDelta{delta}}})
	s.msgs, s.msgTurns = append(s.msgs, delta.Message), append(s.msgTurns, delta.Turn)
	s.displayMetas, s.createdAts = append(s.displayMetas, delta.Meta), append(s.createdAts, delta.CreatedAt)
	s.msgsMu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	submit(s, o, "first-input")
	waitControlJourneyTurn(t, sender, o, "completed")
	path := s.dbPath
	s.Close()

	resumed, err := ResumeSessionWithDir(path, cfg, home, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	if !resumed.UsesIndexedArchive() {
		t.Fatal("the session did not open from its sealed archive")
	}
	if o, err = resumed.NewOrchestrator(newMockEventSender()); err != nil {
		t.Fatal(err)
	}
	submit(resumed, o, "second-input")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := gate.Wait(ctx); err != nil {
		t.Fatal("interrupted turn request did not arrive")
	}
	checkpoint, open, err := sessiondb.LoadRecoveryCheckpoint(resumed.db, resumed.sessionID, o.ID)
	if err != nil || !open {
		t.Fatalf("interrupted turn has no open recovery checkpoint: open=%v err=%v", open, err)
	}
	isSteering := func(message provider.ChatMessage) bool { return message.InternalID == steering.InternalID }
	if slices.ContainsFunc(checkpoint.Archive, isSteering) {
		t.Error("the run stored a sealed steering message again")
	}
	if !slices.ContainsFunc(checkpoint.ActiveContext, isSteering) {
		t.Error("the model lost the steering message")
	}
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	if _, err := resumed.db.Exec(`VACUUM INTO ?`, crashed); err != nil {
		t.Fatal(err)
	}
	resumed.Close()
	if repeated {
		// A file that an earlier build left behind.
		db, err := sessiondb.OpenAndMigrate(crashed)
		if err != nil {
			t.Fatal(err)
		}
		checkpoint.Archive = append([]provider.ChatMessage{checkpoint.Archive[0], delta.Message}, checkpoint.Archive[1:]...)
		if err := sessiondb.SaveRecoveryCheckpoint(db, resumed.sessionID, checkpoint); err != nil {
			t.Fatal(err)
		}
		_ = db.Close()
	}
	reopened, err := ResumeSessionWithDir(crashed, cfg, home, directory)
	if err != nil {
		t.Fatalf("session could not be opened after a crash: %v", err)
	}
	defer reopened.Close()
	rows, err := sessiondb.LoadMessagesWithMeta(reopened.db)
	if err != nil {
		t.Fatal(err)
	}
	seen := make(map[string]int)
	for _, row := range rows {
		seen[row.Msg.InternalID]++
	}
	for _, id := range []string{steering.InternalID, "first-input", "second-input"} {
		if seen[id] != 1 {
			t.Errorf("%s is in the reopened chat %d times", id, seen[id])
		}
	}
	if slices.ContainsFunc(reopened.msgs, isSteering) || !slices.ContainsFunc(reopened.activeContext, isSteering) {
		t.Error("the reopened session put the steering message in the wrong place")
	}
}

func testInterruptedTurnReopen(t *testing.T, standard string) {
	wire := sessionSimWire(standard)
	gate := providersim.NewGate()
	defer gate.Release()
	server := providersim.New(t)
	answerTurn := providersim.Text("accepted answer")
	server.Script(answerTurn, answerTurn.WithGate(gate), providersim.Text("Recovered."))
	home, directory, project := t.TempDir(), t.TempDir(), t.TempDir()
	guidance := filepath.Join(project, "AGENTS.md")
	if err := os.WriteFile(guidance, []byte("Rules before the interrupted attempt."), 0600); err != nil {
		t.Fatal(err)
	}
	cfg := modelAttributionConfig(server.BaseURL(wire), "resume-interrupted-turn")
	account := cfg.Accounts["account"]
	account.Connection.APIStandard = standard
	cfg.Accounts["account"] = account
	submit := func(s *Session, o *Orchestrator, input provider.UserInput) {
		t.Helper()
		intent, err := s.PrepareInputAdmission(o.ID, input, 1)
		if err != nil {
			t.Fatal(err)
		}
		if result := s.CommitInputAdmission(t.Context(), intent); result.Status != InputAdmissionAccepted {
			t.Fatalf("input was not accepted: %+v", result)
		}
	}

	s, err := NewWithSessionDir("resume-interrupted-turn", cfg, home, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	s.SetWorkDir(project)
	sender := newMockEventSender()
	o, err := s.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	submit(s, o, provider.UserInput{InternalID: "first-input", Text: "first"})
	waitControlJourneyTurn(t, sender, o, "completed")
	path := s.dbPath
	s.Close()

	resumed, err := ResumeSessionWithDir(path, cfg, home, directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(resumed.Close)
	resumed.SetWorkDir(project)
	var answer provider.ChatMessage
	for _, entry := range resumed.MessagesWithMeta() {
		message := entry.Msg
		if message.Role == "assistant" {
			answer = message
		}
	}
	if answer.InternalID == "" || answer.ReplayScope == "" || answer.ReplaySourceModel == "" {
		t.Fatalf("resume rebuilt the accepted answer without its provider replay facts: %+v", answer)
	}
	o, err = resumed.NewOrchestrator(newMockEventSender())
	if err != nil {
		t.Fatal(err)
	}
	submit(resumed, o, provider.UserInput{InternalID: "second-input", Text: "second"})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := gate.Wait(ctx); err != nil {
		t.Fatal("interrupted turn request did not arrive")
	}
	// Capture the committed state while the turn is open, as a crash or forced
	// exit leaves it, then reopen that image.
	crashed := filepath.Join(t.TempDir(), "crashed.db")
	if _, err := resumed.db.Exec(`VACUUM INTO ?`, crashed); err != nil {
		t.Fatal(err)
	}
	if _, open, err := sessiondb.LoadRecoveryCheckpoint(resumed.db, resumed.sessionID, o.ID); err != nil || !open {
		t.Fatalf("interrupted turn has no open recovery checkpoint: open=%v err=%v", open, err)
	}
	resumed.Close()
	if err := os.WriteFile(guidance, []byte("Rules changed after the interrupted attempt."), 0600); err != nil {
		t.Fatal(err)
	}
	reopened, err := ResumeSessionWithDir(crashed, cfg, home, directory)
	if err != nil {
		t.Fatalf("session could not be opened after interrupted turn: %v", err)
	}
	defer reopened.Close()
	reopened.SetWorkDir(project)
	rows, err := sessiondb.LoadMessagesWithMeta(reopened.db)
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, row := range rows {
		ids = append(ids, row.Msg.InternalID)
	}
	if len(ids) < 3 || ids[0] != "first-input" || ids[1] != answer.InternalID || !slices.Contains(ids[2:], "second-input") {
		t.Fatalf("reopened transcript lost accepted history: %v", ids)
	}
	if count := len(server.Requests()); count != 2 {
		t.Fatalf("passive recovery launched another request: %d", count)
	}
	sender = newMockEventSender()
	o, err = reopened.NewOrchestrator(sender)
	if err != nil {
		t.Fatal(err)
	}
	reopened.recoveryMu.Lock()
	status := reopened.pendingRecoveries[o.ID].Status
	reopened.recoveryMu.Unlock()
	if err := reopened.RetryRecoveryFor(o.ID, status.ID, status.Generation); err != nil {
		t.Fatal(err)
	}
	waitControlJourneyTurn(t, sender, o, "completed")
	requests := server.Requests()
	if len(requests) != 3 || requests[2].Prefix.SharedTokens != requests[1].Prefix.InputTokens ||
		!strings.Contains(string(requests[2].Raw), "Rules changed after the interrupted attempt.") {
		t.Fatal("crash recovery replayed or discarded part of the accepted request prefix")
	}
	if wire == providersim.Responses && (requests[2].PreviousResponseID == "" ||
		requests[2].PreviousResponseID != requests[1].PreviousResponseID) {
		t.Fatal("crash recovery lost the last completed response ID")
	}
}
