package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/usertext"
)

// InputAdmissionQueued means the input is retained in the durable queue. It
// runs in order when its owner is ready.
const InputAdmissionQueued InputAdmissionStatus = "queued"

const queuedInputsStateKey = "queued_inputs"

type queueHold string

const (
	queueReady             queueHold = ""
	queueNeedsCompaction   queueHold = "compact"
	queueNeedsCancellation queueHold = "cancel"
)

const (
	errQueueStopped = usertext.InputError("Compaction stopped. Send the message again.")
	errQueueHeld    = usertext.InputError("Messages are waiting. Try /compact again.")
	errQueueCancel  = usertext.InputError("Crude could not cancel the waiting messages. Check storage and use /compact to retry cancellation.")
)

// QueuedInput is one durable human input awaiting admission. The queue
// belongs to the session's root, so it survives orchestrator replacement.
type QueuedInput struct {
	Input         provider.UserInput `json:"input"`
	DraftRevision uint64             `json:"draft_revision"`
	QueuedAt      time.Time          `json:"queued_at"`
}

// QueuedInputs returns the durable queue in admission order.
func (s *Session) QueuedInputs() []QueuedInput {
	if s == nil {
		return nil
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	out := make([]QueuedInput, len(s.queued))
	for i, item := range s.queued {
		out[i] = QueuedInput{Input: cloneUserInput(item.Input), DraftRevision: item.DraftRevision, QueuedAt: item.QueuedAt}
	}
	return out
}

// loadQueuedInputs runs during off-thread creation/resume, never UI admission
// or hydration. Corrupt/unreadable owner state must not be mistaken for empty.
func (s *Session) loadQueuedInputs() error {
	raw, err := sessiondb.LoadRuntimeState(context.Background(), s.db, queuedInputsStateKey)
	if err != nil {
		return err
	}
	var items []QueuedInput
	if len(raw) != 0 {
		if err := json.Unmarshal(raw, &items); err != nil {
			return fmt.Errorf("restore queued input: %w", err)
		}
	}
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		if item.Input.InternalID == "" || seen[item.Input.InternalID] || item.QueuedAt.IsZero() || strings.TrimSpace(item.Input.Text) == "" {
			return errors.New("restore queued input: invalid or duplicate input identity")
		}
		seen[item.Input.InternalID] = true
	}
	saved, err := sessiondb.LoadRuntimeState(context.Background(), s.db, sessiondb.QueueHoldKey)
	if err != nil {
		return err
	}
	hold := queueHold(saved)
	if hold != queueReady && (len(items) == 0 || hold != queueNeedsCompaction && hold != queueNeedsCancellation) {
		return errors.New("restore queued input: invalid queue hold")
	}
	s.queueMu.Lock()
	s.queued = items
	s.queueHold = hold
	s.queueMu.Unlock()
	return nil
}

// holdQueueLocked keeps an unrelated wake (even after reopening) from
// interpreting a failed operation as permission to execute its waiting input.
func (s *Session) holdQueueLocked(hold queueHold) {
	s.queueHold = hold
	if err := sessiondb.SaveRuntimeState(context.Background(), s.db, sessiondb.QueueHoldKey, []byte(hold)); err != nil {
		s.logger.Warn("INPUT", "queue_hold_failed", "error", err.Error())
	}
}

func (s *Session) persistQueuedInputsLocked(items []QueuedInput) error {
	if s.db == nil {
		return errors.New("session database is unavailable")
	}
	raw, err := json.Marshal(items)
	if err != nil {
		return err
	}
	return sessiondb.SaveRuntimeState(context.Background(), s.db, queuedInputsStateKey, raw)
}

// shouldQueueInput reports whether new input must wait: its owner is
// compacting, has sealed its inbox for completion, or earlier input is still
// queued and order must be kept. A sealed execution cannot accept steering;
// its next input belongs to the durable queue, not that terminal snapshot.
func (s *Session) shouldQueueInput(agentID string) bool {
	if s.compactionActive(agentID) {
		return true
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[agentID]
	s.orchMu.Unlock()
	if orchestrator != nil {
		orchestrator.turnMu.Lock()
		sealed := orchestrator.turnCancel != nil && orchestrator.turnSealed && !orchestrator.turnCancelling
		orchestrator.turnMu.Unlock()
		if sealed {
			return true
		}
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	return len(s.queued) != 0
}

// queueInput durably appends one input. Nothing is acknowledged before the
// queue is persisted, so a crash can never lose an acknowledged prompt. A
// commit can publish related runtime state with the same queue record.
func (s *Session) queueInput(intent *InputAdmissionIntent, input provider.UserInput, commit func([]QueuedInput) error) (InputAdmissionReceipt, error) {
	if commit == nil {
		commit = s.persistQueuedInputsLocked
	}
	agentID, draftRevision := intent.AgentID, intent.DraftRevision
	s.queueMu.Lock()
	// Stop only takes compactionMu. Once past this check the queue lock
	// orders a successful write before the worker's cancellation transaction.
	s.compactionMu.Lock()
	stale := s.compactionStopping || intent.queueEpoch != s.queueEpoch
	compacting := s.compactionCancel != nil
	s.compactionMu.Unlock()
	if stale {
		s.queueMu.Unlock()
		return InputAdmissionReceipt{}, errQueueStopped
	}
	switch s.queueHold {
	case queueNeedsCancellation:
		s.queueMu.Unlock()
		return InputAdmissionReceipt{}, errQueueCancel
	case queueNeedsCompaction:
		if !compacting {
			s.queueMu.Unlock()
			return InputAdmissionReceipt{}, errQueueHeld
		}
	}
	for _, prior := range s.queued {
		if prior.Input.InternalID == input.InternalID {
			s.queueMu.Unlock()
			return InputAdmissionReceipt{}, errors.New("duplicate queued input identity")
		}
	}
	item := QueuedInput{Input: cloneUserInput(input), DraftRevision: draftRevision, QueuedAt: time.Now()}
	next := append(append([]QueuedInput(nil), s.queued...), item)
	if err := commit(next); err != nil {
		s.queueMu.Unlock()
		return InputAdmissionReceipt{}, err
	}
	s.queued = next
	s.queueMu.Unlock()
	if sender := s.orchestratorSender(agentID); sender != nil {
		sender.SendAgentEventWithID("input_queued", map[string]any{
			"input_id": input.InternalID, "text": input.Text, "display_text": input.DisplayText,
			"origin": string(input.EffectiveOrigin()),
		}, agentID)
	}
	// Order is preserved, but an idle owner should not wait for a trigger
	// that will never come (for example after a passive resume).
	if !compacting {
		go s.AdmitQueuedInputs(agentID)
	}
	return InputAdmissionReceipt{SessionID: s.sessionID, AgentID: agentID, InputID: input.InternalID,
		DraftRevision: draftRevision, AcceptedAt: item.QueuedAt}, nil
}

// AdmitQueuedInputs admits the head of the queue when its owner is idle and
// not compacting. Each natural turn completion admits the next one.
func (s *Session) AdmitQueuedInputs(agentID string) {
	if s == nil {
		return
	}
	s.queueAdmitMu.Lock()
	defer s.queueAdmitMu.Unlock()
	if s.closing.Load() != 0 || s.compactionActive(agentID) {
		return
	}
	s.queueMu.Lock()
	if len(s.queued) == 0 || s.queueHold != queueReady {
		s.queueMu.Unlock()
		return
	}
	head := s.queued[0]
	s.queueMu.Unlock()

	intent, err := s.prepareReservedAdmission(agentID, head.Input, head.DraftRevision)
	if err != nil {
		// Busy or unfinished work: a later completion or compaction retries.
		return
	}
	intent.dequeue = true
	result := s.CommitInputAdmission(context.Background(), intent)
	if result.Status == InputAdmissionRejected {
		// Commit already rolled the turn reservation back. Do not lose the
		// diagnostic just because this wake has no waiting submitter.
		s.logger.Warn("INPUT", "dequeue_failed", "input_id", intent.InputID, "error", result.Err)
		if sender := s.orchestratorSender(agentID); sender != nil {
			sender.SendAgentEventWithID("queued_input_failed", map[string]any{
				"reason": "Crude could not start a waiting message. Check the session storage and try /compact again.",
			}, agentID)
		}
	}
}

// cancelCompactionQueue runs on the compaction worker, never on the Stop
// caller. Serialize with both admission of a head and persistence of a tail.
func (s *Session) cancelCompactionQueue(record sessiondb.CompactionRecord) ([]sessiondb.StatusRow, error) {
	s.queueAdmitMu.Lock()
	defer s.queueAdmitMu.Unlock()
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if len(s.queued) == 0 {
		return nil, sessiondb.SaveCompactionRecord(s.db, record)
	}
	// Record the user's decision before changing any rows. If the batch
	// rolls back or the process exits, retry cancellation, never execution.
	s.holdQueueLocked(queueNeedsCancellation)
	rows := make([]sessiondb.StatusRow, 0, len(s.queued))
	for _, item := range s.queued {
		input := item.Input
		body := &sessiondb.CancelledInput{Text: input.DisplayContent(), Origin: input.EffectiveOrigin()}
		if attachment.ValidSelection(body.Text, input.AttachmentSpans, input.ReferenceIDs) {
			body.Attachments = input.AttachmentSpans
		}
		rows = append(rows, sessiondb.StatusRow{ID: input.InternalID, Phase: conversation.InputCancelled,
			CreatedAt: statusRowTime(), Input: body})
	}
	empty := sessiondb.RuntimeStateUpdate{Key: queuedInputsStateKey, Value: []byte("[]")}
	if err := sessiondb.CancelCompactionQueue(s.db, record, empty, rows); err != nil {
		return nil, err
	}
	s.queued, s.queueHold = nil, queueReady
	return rows, nil
}

// publishQueuedInput consumes the exact head atomically with its accepted
// context and recovery checkpoint. Failure starts no turn and preserves the
// queue; a crash after commit cannot replay an already-admitted head.
// Caller holds msgsMu; queueMu serializes appends with this transaction.
func (s *Session) publishQueuedInput(intent *InputAdmissionIntent, publication sessiondb.ContextPublication) (sessiondb.ContextState, error) {
	if !intent.dequeue {
		return s.publishRootContext(publication)
	}
	s.queueMu.Lock()
	defer s.queueMu.Unlock()
	if len(s.queued) == 0 || s.queued[0].Input.InternalID != intent.InputID {
		return sessiondb.ContextState{}, errors.New("queued input head changed before admission")
	}
	rest := append([]QueuedInput(nil), s.queued[1:]...)
	raw, err := json.Marshal(rest)
	if err != nil {
		return sessiondb.ContextState{}, err
	}
	publication.RuntimeState = &sessiondb.RuntimeStateUpdate{Key: queuedInputsStateKey, Value: raw}
	state, err := s.publishRootContext(publication)
	if err == nil {
		s.queued = rest
	}
	return state, err
}

func (s *Session) orchestratorSender(agentID string) EventSender {
	s.orchMu.Lock()
	defer s.orchMu.Unlock()
	if o := s.orchestrators[agentID]; o != nil {
		return o.sender
	}
	return nil
}

var errQueueOwnerUnavailable = errors.New("input owner is unavailable")
