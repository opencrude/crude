package session

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/attachment"
	"crude/types/conversation"
)

func prepareQueueBatch(t *testing.T, j *epochJourney, size int, withRefs bool) (PreparedCompaction, []*InputAdmissionIntent) {
	t.Helper()
	op, early := j.PrepareCompaction(j.owner.ID)
	if op.Run == nil {
		t.Fatalf("prepare compaction: %+v", early)
	}
	intents := make([]*InputAdmissionIntent, size)
	for i := range intents {
		input := provider.PlainInput(fmt.Sprintf("Check [File] %d", i))
		if withRefs {
			input.ReferenceIDs = []string{"ref"}
			input.AttachmentSpans = []attachment.Target{{Start: 6, End: 12, ReferenceID: "ref", Label: "[File]"}}
		}
		intent, err := j.PrepareInputAdmission(j.owner.ID, input, uint64(i+1))
		if err != nil {
			t.Fatal(err)
		}
		intents[i] = intent
	}
	return op, intents
}

func commitQueueBatch(t *testing.T, j *epochJourney, intents []*InputAdmissionIntent) {
	t.Helper()
	for _, intent := range intents {
		if got := j.CommitInputAdmission(t.Context(), intent); got.Status != InputAdmissionQueued {
			t.Fatalf("queue: %+v", got)
		}
	}
}

func TestCompactionQueueStopRollbackAndRetry(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	op, batch := prepareQueueBatch(t, j, 4, true)
	commitQueueBatch(t, j, batch[:3])
	// Fail the last write, after the operation and cancelled rows were written.
	if _, err := j.db.Exec(`CREATE TRIGGER reject_stop BEFORE UPDATE ON session_runtime_state
		WHEN NEW.key='queued_inputs' BEGIN SELECT RAISE(FAIL,'read only'); END`); err != nil {
		t.Fatal(err)
	}
	if !j.CancelCompactionOperation(j.owner.ID, op.OperationID) {
		t.Fatal("Stop refused")
	}
	if result := op.Run(); result.Cancelled || !strings.Contains(result.Error, "/compact") {
		t.Fatalf("false acknowledgement or missing retry: %+v", result)
	}
	if got := j.CommitInputAdmission(t.Context(), batch[3]); got.Status != InputAdmissionRejected {
		t.Fatalf("late send escaped Stop: %+v", got)
	}
	if _, err := j.db.Exec(`DROP TRIGGER reject_stop`); err != nil {
		t.Fatal(err)
	}
	j.reopen(t)
	j.AdmitQueuedInputs(j.owner.ID)
	if len(j.QueuedInputs()) != 3 || len(j.StatusRows()) != 0 || j.owner.TurnActive() {
		t.Fatal("rollback lost, executed or partially cancelled waiting messages")
	}
	if result := j.HandleCompact(); !result.Cancelled || result.Error != "" {
		t.Fatalf("could not retry cancellation: %+v", result)
	}
	j.reopen(t)
	rows := j.StatusRows()
	if len(rows) != 3 || len(j.QueuedInputs()) != 0 {
		t.Fatalf("after retry: rows=%d queued=%d", len(rows), len(j.QueuedInputs()))
	}
	for i, row := range rows {
		if row.ID != batch[i].InputID || row.Phase != conversation.InputCancelled || row.Input == nil ||
			row.Input.Text != fmt.Sprintf("Check [File] %d", i) || len(row.Input.Attachments) != 1 || row.Input.Attachments[0].ReferenceID != "ref" {
			t.Fatalf("cancelled input %d lost display evidence: %+v", i, row)
		}
	}
}

func TestCompactionQueueFailureWaitsForSuccessfulRetry(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	op, batch := prepareQueueBatch(t, j, 2, false)
	commitQueueBatch(t, j, batch)
	if _, err := j.db.Exec(`CREATE TRIGGER reject_checkpoint BEFORE UPDATE ON context_compactions
		WHEN NEW.state='completed' BEGIN SELECT RAISE(FAIL,'cannot save'); END`); err != nil {
		t.Fatal(err)
	}
	if result := op.Run(); result.Cancelled || !strings.Contains(result.Error, "/compact") {
		t.Fatalf("checkpoint failure: %+v", result)
	}
	if _, err := j.db.Exec(`DROP TRIGGER reject_checkpoint`); err != nil {
		t.Fatal(err)
	}
	j.reopen(t)
	j.AdmitQueuedInputs(j.owner.ID)
	if len(j.QueuedInputs()) != 2 || j.owner.TurnActive() {
		t.Fatal("failed compaction released the queue")
	}
	if result := j.HandleCompact(); result.After == 0 || result.Error != "" {
		t.Fatalf("retry: %+v", result)
	}
	for i := range batch {
		call := j.next(t)
		if !slices.ContainsFunc(call.Messages, func(m provider.ChatMessage) bool {
			return strings.Contains(m.ContentString(), fmt.Sprintf("Check [File] %d", i))
		}) || len(j.QueuedInputs()) != len(batch)-i-1 {
			t.Fatalf("retry skipped or reordered prompt %d", i)
		}
		if i+1 == len(batch) {
			j.finish(t, call, "Checked.")
		} else {
			// Done can be followed immediately by the next reservation.
			// Do not require an observable idle interval between turns.
			call.answer("Checked.")
			waitEvent(t, j.sender, "done")
		}
	}
}

func TestCompactionQueueStopBeforeWorkerThenClose(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	op, batch := prepareQueueBatch(t, j, 3, false)
	commitQueueBatch(t, j, batch)
	if !j.CancelCompactionOperation(j.owner.ID, op.OperationID) {
		t.Fatal("Stop refused")
	}
	j.reopen(t)
	if len(j.QueuedInputs()) != 0 || len(j.StatusRows()) != len(batch) {
		t.Fatal("closing before the worker started undid an accepted Stop")
	}
	if !op.Run().Cancelled {
		t.Fatal("retired worker restarted extraction")
	}
}

func TestCompactionQueueStopRacesCommits(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	op, batch := prepareQueueBatch(t, j, 16, false)
	commitQueueBatch(t, j, batch[:2])
	start := make(chan struct{})
	results := make(chan InputAdmissionResult, len(batch))
	for _, intent := range batch[2:] {
		go func() {
			<-start
			results <- j.CommitInputAdmission(t.Context(), intent)
		}()
	}
	close(start)
	if !j.CancelCompactionOperation(j.owner.ID, op.OperationID) || !op.Run().Cancelled {
		t.Fatal("Stop did not settle")
	}
	accepted := map[string]bool{batch[0].InputID: true, batch[1].InputID: true}
	for range batch[2:] {
		got := <-results
		switch got.Status {
		case InputAdmissionQueued:
			accepted[got.Receipt.InputID] = true
		case InputAdmissionRejected:
			if got.Receipt.InputID != "" || got.ErrorKind != InputAdmissionPreLocalRejection {
				t.Fatalf("uncommitted draft got a receipt or storage fault: %+v", got)
			}
		default:
			t.Fatalf("a racing send started work: %+v", got)
		}
	}
	for _, row := range j.StatusRows() {
		if !accepted[row.ID] || row.Phase != conversation.InputCancelled {
			t.Fatalf("duplicate or unacknowledged cancellation: %+v", row)
		}
		delete(accepted, row.ID)
	}
	if len(accepted) != 0 || len(j.QueuedInputs()) != 0 || j.owner.TurnActive() {
		t.Fatalf("unsettled sends after Stop: %v", accepted)
	}
}

// Exercise the two sides of the actual publication, without a timing sleep.
type stopAtCompactionEvent struct {
	*mockEventSender
	when string
	stop func()
}

func (s *stopAtCompactionEvent) SendAgentEventWithID(kind string, data any, id string) {
	if kind == s.when {
		s.stop()
	}
	s.mockEventSender.SendAgentEventWithID(kind, data, id)
}

func TestCompactionQueueStopCommitBoundary(t *testing.T) {
	for _, when := range []string{"context_compaction_committing", "context_compacted"} {
		t.Run(when, func(t *testing.T) {
			s, calls := compactableSession(t)
			o := NewOrchestrator(s.sessionID, s)
			s.orchestrators = map[string]*Orchestrator{o.ID: o}
			var offered, accepted bool
			op, _ := s.PrepareCompaction(o.ID)
			o.sender = &stopAtCompactionEvent{newMockEventSender(), when, func() {
				offered = true
				accepted = s.CancelCompactionOperation(o.ID, op.OperationID)
			}}
			result := op.Run()
			wantStop := when == "context_compaction_committing"
			if !offered || accepted != wantStop || result.Cancelled != wantStop || result.Error != "" || calls.Load() != 1 {
				t.Fatalf("offered=%t accepted=%t result=%+v requests=%d", offered, accepted, result, calls.Load())
			}
			state, found, err := sessiondb.LoadContextState(s.db, s.sessionID, s.sessionID)
			if err != nil || !found || (state.Generation == 1) != wantStop {
				t.Fatalf("wrong durable generation %d after Stop: %v", state.Generation, err)
			}
		})
	}
}

// FuzzCompactionQueue compares the real owner and SQLite state to a small
// ordered model. Split preparation from commit; keep old tickets across
// replacements. A cancelled worker alone is not a user's Stop.
func FuzzCompactionQueue(f *testing.F) {
	for _, seed := range [][]byte{
		{0, 0, 0, 1, 1, 1, 2, 3}, {0, 1, 0, 2, 3, 1, 0, 1, 5, 6},
		{0, 1, 3, 0, 1, 4, 2, 2, 3, 4}, {0, 2, 1, 3, 6}, {0, 1, 6, 5, 3, 4},
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, actions []byte) {
		s, err := NewWithSessionDir("queue-fuzz", testConfig(), t.TempDir(), t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		o, err := s.NewOrchestrator(newMockEventSender())
		if err != nil {
			t.Fatal(err)
		}
		if err := sessiondb.SaveContextState(s.db, s.sessionID, s.sessionID, sessiondb.ContextState{
			AgentID: s.sessionID, Generation: 1, Reason: "turn_complete", Messages: compactableContext(),
		}); err != nil {
			t.Fatal(err)
		}
		type ticket struct {
			intent *InputAdmissionIntent
			valid  bool
			result InputAdmissionStatus
		}
		var tickets []*ticket
		var waiting, cancelled []string
		op, _ := s.PrepareCompaction(o.ID)
		var prior PreparedCompaction
		stopped := false
		for step, action := range actions[:min(24, len(actions))] {
			switch action % 7 {
			case 0:
				intent, err := s.PrepareInputAdmission(o.ID, provider.PlainInput("same text"), uint64(step))
				if stopped != (err != nil) || !stopped && intent == nil {
					t.Fatalf("prepare during stop=%v: %v", stopped, err)
				}
				if intent != nil {
					tickets = append(tickets, &ticket{intent: intent, valid: true})
				}
			case 1, 6:
				if len(tickets) == 0 {
					continue
				}
				item := tickets[int(action/7)%len(tickets)]
				if action%7 == 1 {
					for _, candidate := range tickets {
						if candidate.result == "" {
							item = candidate
							break
						}
					}
				}
				if item.result == "" {
					item.result = InputAdmissionRejected
					if item.valid {
						item.result = InputAdmissionQueued
						waiting = append(waiting, item.intent.InputID)
					}
				}
				if got := s.CommitInputAdmission(t.Context(), item.intent); got.Status != item.result {
					t.Fatalf("step %d: got %+v, want %s", step, got, item.result)
				}
			case 2:
				if s.CancelCompactionOperation(o.ID, op.OperationID) == stopped {
					t.Fatalf("step %d: Stop acceptance changed", step)
				}
				stopped = true
				for _, item := range tickets {
					item.valid = false
				}
			case 3:
				if !stopped {
					op.Cancel()
				}
				if result := op.Run(); !result.Cancelled || result.Error != "" {
					t.Fatalf("step %d: %+v", step, result)
				}
				if stopped {
					cancelled = append(cancelled, waiting...)
					waiting = nil
				}
				prior, stopped = op, false
				op, _ = s.PrepareCompaction(o.ID)
				if op.Run == nil {
					t.Fatal("replacement refused")
				}
			case 4:
				if s.CancelCompactionOperation(o.ID, prior.OperationID) || s.CancelCompactionOperation("other", op.OperationID) {
					t.Fatal("stale or foreign Stop accepted")
				}
				if prior.Run != nil && !prior.Run().Cancelled {
					t.Fatal("retired worker ran twice")
				}
			case 5:
				s.AdmitQueuedInputs(o.ID)
			}
			raw, err := sessiondb.LoadRuntimeState(t.Context(), s.db, queuedInputsStateKey)
			var disk []QueuedInput
			if err != nil || len(raw) != 0 && json.Unmarshal(raw, &disk) != nil {
				t.Fatalf("invalid queue: %s (%v)", raw, err)
			}
			live, rows := s.QueuedInputs(), s.StatusRows()
			if len(live) != len(waiting) || len(disk) != len(waiting) || len(rows) != len(cancelled) || o.TurnActive() {
				t.Fatalf("step %d: waiting live/disk/want=%d/%d/%d cancelled=%d/%d active=%v", step,
					len(live), len(disk), len(waiting), len(rows), len(cancelled), o.TurnActive())
			}
			for i, id := range waiting {
				if live[i].Input.InternalID != id || disk[i].Input.InternalID != id {
					t.Fatalf("step %d: wrong queued identity %d", step, i)
				}
			}
			for i, id := range cancelled {
				if rows[i].ID != id || rows[i].Phase != conversation.InputCancelled {
					t.Fatalf("step %d: wrong cancelled identity %d", step, i)
				}
			}
		}
	})
}
