package session

import (
	"strings"
	"testing"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
	recoverytypes "crude/types/recovery"
)

// waitEvent drains the journey's events until want matches. A model request
// first fails the test: the event must come before the next request.
func (j *epochJourney) waitEvent(t *testing.T, what string, allowDone bool, want func(agentEvent) bool) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case event := <-j.sender.ch:
			if want(event) {
				return
			}
			if event.typ == "done" && !allowDone {
				t.Fatalf("the turn ended before %s: %+v", what, event.data)
			}
		case call := <-j.calls:
			t.Fatalf("a model request (%d messages) came before %s", len(call.Messages), what)
		case <-deadline:
			t.Fatalf("no %s within 10s", what)
		}
	}
}

func seedCompactableTurn(t *testing.T, j *epochJourney) {
	t.Helper()
	j.finish(t, j.start(t, "Inspect the evidence."), strings.Repeat("Historical evidence. ", 1800))
}

func compactedEvent(event agentEvent) bool { return event.typ == "context_compacted" }

// Fail before the extractor even starts. Recovery keeps the turn alive, so
// resetting admission only at turn end would strand this user's next /compact.
func TestManualCompactionCanRetryAfterPreparationFailure(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	call := j.start(t, "Finish the review.")
	if _, err := j.db.Exec(`CREATE TRIGGER reject_source BEFORE INSERT ON context_compactions
		WHEN NEW.state='preparing' BEGIN SELECT RAISE(FAIL,'cannot save'); END`); err != nil {
		t.Fatal(err)
	}
	_, first := j.PrepareCompaction(j.owner.ID)
	call.tool("list_directory", `{"path":"."}`)
	j.waitEvent(t, "the preparation failure", false, func(event agentEvent) bool {
		data, _ := event.data.(map[string]any)
		return event.typ == "context_compaction_failed" && data["request_id"] == first.OperationID
	})
	j.waitEvent(t, "storage recovery", false, func(event agentEvent) bool {
		status, ok := event.data.(recoverytypes.Status)
		return event.typ == "recovery" && ok && status.State == recoverytypes.NeedsAttention
	})
	if _, err := j.db.Exec(`DROP TRIGGER reject_source`); err != nil {
		t.Fatal(err)
	}
	op, retry := j.PrepareCompaction(j.owner.ID)
	if op.Run != nil || retry.OperationID == "" || retry.OperationID == first.OperationID {
		t.Fatalf("new /compact during recovery = %+v", retry)
	}
	j.waitEvent(t, "the replacement checkpoint", false, compactedEvent)
	j.finish(t, j.next(t), "Reviewed.")
	records := j.CompactionRecords(j.owner.ID)
	if len(records) != 2 || records[0].OperationID != first.OperationID || records[0].State != sessiondb.CompactionFailed ||
		!strings.Contains(records[0].Error, "cannot save") || records[1].OperationID != retry.OperationID || records[1].State != sessiondb.CompactionCompleted {
		t.Fatalf("compaction history = %+v", records)
	}
}

func TestManualCompactionCanRetryAfterStopDuringExtraction(t *testing.T) {
	j := newEpochJourneyWith(t, func(cfg *Config) {
		// Route extraction through the same controlled requests as the main model.
		profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
		role := profile.Categories[CategoryErrand]
		role.Model = "held-extractor"
		profile.Categories[CategoryErrand] = role
	})
	seedCompactableTurn(t, j)
	call := j.start(t, "Finish the review.")
	_, first := j.PrepareCompaction(j.owner.ID)
	call.tool("list_directory", `{"path":"."}`)
	extraction := j.next(t)
	if extraction.Model != "held-extractor" {
		t.Fatalf("expected extraction, got %q", extraction.Model)
	}
	if stopped, _ := j.CancelOrchestrator(j.owner.ID, 0); !stopped {
		t.Fatal("Stop missed the running compaction")
	}
	extraction.answer("This response must not be used.")
	j.waitEvent(t, "the cancelled checkpoint", false, func(event agentEvent) bool {
		return event.typ == "context_compaction_cancelled"
	})
	waitTransitionTurn(t, j.sender, j.owner)
	op, result := j.PrepareCompaction(j.owner.ID)
	if op.Run == nil || op.OperationID == first.OperationID {
		t.Fatalf("new /compact after Stop = %+v", result)
	}
	j.releaseUnstartedCompaction(op.OperationID)
	records := j.CompactionRecords(j.owner.ID)
	if len(records) != 1 || records[0].OperationID != first.OperationID || records[0].State != sessiondb.CompactionCancelled {
		t.Fatalf("Stop replayed or lost the request: %+v", records)
	}
}

// The reported failure: the provider kept failing and Crude waited to retry.
// A /compact typed then said "after the current step", but the step was the
// wait, so nothing happened until the provider recovered. A retry wait is a
// step boundary: the compaction starts at once and the failed request follows
// it, for a request's own retries and for the run's recovery countdown.
func TestCompactionDuringRetryWaitStartsNow(t *testing.T) {
	for _, tc := range []struct {
		name     string
		attempts int
		waiting  func(agentEvent) bool
	}{
		{"request retry", 3, func(event agentEvent) bool { return event.typ == "retry" }},
		{"run recovery", 1, func(event agentEvent) bool {
			status, ok := event.data.(recoverytypes.Status)
			return event.typ == "recovery" && ok && status.State == recoverytypes.Recovering && !status.RetryAt.IsZero()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j := newEpochJourneyWith(t, func(cfg *Config) {
				account := cfg.Accounts["account"]
				account.Connection.Dialer = &provider.DialSettings{MaxAttempts: tc.attempts}
				cfg.Accounts["account"] = account
			})
			seedCompactableTurn(t, j)
			call := j.start(t, "Finish the review.")
			// The provider asks for a four-minute pause: far longer than the test.
			call.reply <- providersim.HTTPError(providersim.Overload).WithRetryHint(providersim.RetryAfterSeconds(240))
			j.waitEvent(t, "the retry wait", false, tc.waiting)

			prepared, result := j.PrepareCompaction(j.owner.ID)
			if prepared.Run != nil || result.Error != "" || result.OperationID == "" || result.Desc != compactionRetryingText {
				t.Fatalf("/compact during the retry wait = %+v", result)
			}
			j.waitEvent(t, "the compaction", false, compactedEvent)
			retried := j.next(t)
			var sent strings.Builder
			for _, message := range retried.Messages {
				sent.WriteString(message.ContentString())
			}
			if !strings.Contains(sent.String(), "Reviewed earlier evidence") {
				t.Fatal("the request sent after the compaction does not carry the checkpoint")
			}
			j.finish(t, retried, "Reviewed.")
			records := j.CompactionRecords(j.owner.ID)
			if len(records) != 1 || records[0].OperationID != result.OperationID || records[0].State != sessiondb.CompactionCompleted {
				t.Fatalf("compaction records = %+v", records)
			}
		})
	}
}

// Stop ends the turn, not the /compact the user typed during it: the request
// still compacts the context. Like any Stop, it starts no queued input.
func TestStopKeepsTheRequestedCompaction(t *testing.T) {
	j := newEpochJourney(t)
	seedCompactableTurn(t, j)
	j.start(t, "Finish the review.") // the request stays in flight
	prepared, result := j.PrepareCompaction(j.owner.ID)
	if prepared.Run != nil || result.OperationID == "" || result.Desc != compactionRequestedText {
		t.Fatalf("/compact during a running step = %+v", result)
	}
	// A follow-up waits in the queue (as it does behind a sealed turn).
	followUp := provider.PlainInput("Queued follow-up.")
	followUp.InternalID = "queued-follow-up"
	if _, err := j.queueInput(&InputAdmissionIntent{AgentID: j.owner.ID, DraftRevision: 1}, followUp, nil); err != nil {
		t.Fatal(err)
	}
	// The shell's Stop: cancel any exclusive compaction, then the turn.
	j.CancelCompaction(j.owner.ID)
	j.CancelOrchestrator(j.owner.ID, 0)
	j.waitEvent(t, "the compaction after Stop", true, compactedEvent)
	records := j.CompactionRecords(j.owner.ID)
	if len(records) != 1 || records[0].OperationID != result.OperationID || records[0].State != sessiondb.CompactionCompleted {
		t.Fatalf("Stop dropped the requested compaction: %+v", records)
	}
	select {
	case call := <-j.calls:
		t.Fatalf("the compaction after Stop started queued work (%d messages)", len(call.Messages))
	case <-time.After(300 * time.Millisecond):
	}
	if queue := j.QueuedInputs(); len(queue) != 1 || queue[0].Input.InternalID != followUp.InternalID {
		t.Fatalf("queued input after Stop = %+v", queue)
	}
}
