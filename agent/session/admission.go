package session

import (
	"context"
	"errors"
	"sync"
	"time"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/agent/turnloop"
	recoverytypes "crude/types/recovery"
	"crude/types/usertext"
)

// ErrInputSessionUnavailable means there is no open session to receive the message.
const ErrInputSessionUnavailable = usertext.InputError("Open the session before you send a message.")

type InputAdmissionStatus string

const (
	InputAdmissionAccepted            InputAdmissionStatus = "accepted"
	InputAdmissionRejected            InputAdmissionStatus = "rejected"
	InputAdmissionPreservationPending InputAdmissionStatus = "preservation_pending"
	// InputAdmissionSteered binds the input to a durable event on one live run.
	// Context admission follows at a safe boundary; the journal receipt owns
	// acceptance in the meantime.
	InputAdmissionSteered InputAdmissionStatus = "steered"
)

type InputAdmissionErrorKind string

const (
	InputAdmissionPreLocalRejection InputAdmissionErrorKind = "pre_local_rejection"
	InputAdmissionStorageFailure    InputAdmissionErrorKind = "storage"
	InputAdmissionDispatchFailure   InputAdmissionErrorKind = "dispatch"
)

// ErrInputOwnerBusy refuses input while the turn before it ends: that turn takes
// no more input, and the next one cannot start yet. The same input goes in a
// moment later.
var ErrInputOwnerBusy = errors.New("input owner is busy or has unfinished work")

type InputAdmissionReceipt struct {
	SessionID       string
	AgentID         string
	InputID         string
	ContextRevision uint64
	TurnGeneration  uint64
	OwnerEpoch      uint64
	DraftRevision   uint64
	AcceptedAt      time.Time
	EventID         string
	RunID           string
}

type InputAdmissionResult struct {
	Status    InputAdmissionStatus
	Receipt   InputAdmissionReceipt
	ErrorKind InputAdmissionErrorKind
	Err       error
}

func (r InputAdmissionResult) Accepted() bool { return r.Status == InputAdmissionAccepted }

// InputAdmissionIntent is an immutable, owner-fenced reservation prepared on
// the caller thread without persistence or provider work. Commit is serialized
// and idempotent on the intent itself.
type InputAdmissionIntent struct {
	SessionID      string
	AgentID        string
	InputID        string
	DraftRevision  uint64
	TurnGeneration uint64
	OwnerEpoch     uint64

	session      *Session
	orchestrator *Orchestrator
	request      turnRequest
	// queued marks input bound for the durable queue rather than a turn.
	queued     bool
	dequeue    bool
	queueEpoch uint64
	// A continuation rechecks explicit mentions before settling the old run.
	mentionsChecked bool
	// continued names the exact parked root incident that this human message
	// settles before it is admitted as the next turn.
	continued      *recoverytypes.Status
	continuedInput provider.UserInput
	draft          provider.UserInput
	mu             sync.Mutex
	committed      bool
	result         InputAdmissionResult
}

// MatchesTurnGeneration checks the exact turn reserved for an accepted input.
// Continuing a parked run reserves that turn during Commit, not Prepare.
func (i *InputAdmissionIntent) MatchesTurnGeneration(generation uint64) bool {
	if i == nil || generation == 0 {
		return false
	}
	if i.continued == nil {
		return generation == i.TurnGeneration
	}
	i.mu.Lock()
	defer i.mu.Unlock()
	return i.committed && generation == i.result.Receipt.TurnGeneration
}

// PrepareInputAdmission reserves the exact owner generation synchronously but
// performs no database, filesystem, provider, reference, or command I/O. Input
// for a compacting owner, or behind already queued input, is marked for the
// durable queue instead; Commit persists it.
func (s *Session) PrepareInputAdmission(orchestratorID string, input provider.UserInput, draftRevision uint64) (*InputAdmissionIntent, error) {
	return s.prepareInputAdmission(orchestratorID, input, draftRevision, false)
}

// A settlement uses the durable queue even when idle so its input and review
// state can commit together before a turn can capture its mode.
func (s *Session) prepareInputAdmission(orchestratorID string, input provider.UserInput, draftRevision uint64, forceQueue bool) (*InputAdmissionIntent, error) {
	if s == nil {
		return nil, errors.New("session is unavailable")
	}
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	if s.closing.Load() != 0 {
		return nil, errors.New("session is closing")
	}
	if err := s.ValidateHistoryAdmission(); err != nil {
		return nil, err
	}
	input = s.bindInputExecution(input)
	s.compactionMu.Lock()
	epoch, stopping := s.queueEpoch, s.compactionStopping
	compacting := s.compactionCancel != nil && s.compactionAgent == orchestratorID
	s.compactionMu.Unlock()
	if stopping {
		return nil, errQueueStopped
	}
	// If Stop settles while the rest of preparation runs, this intent
	// must still pass the original queue epoch check, not become a turn.
	queue := forceQueue || compacting || s.shouldQueueInput(orchestratorID)
	if input.EffectiveOrigin() == provider.OriginHuman && (forceQueue || !queue) {
		// A new message is the user's answer to a parked failure: it continues
		// the conversation. Commit settles that exact incident, then reserves
		// the turn; Prepare stays free of I/O.
		if status, parkedInput, parked := s.parkedRecoveryForHuman(orchestratorID); parked {
			if forceQueue {
				return nil, PlanReviewError("The agent has unfinished work. Continue or stop it first.")
			}
			s.orchMu.Lock()
			orchestrator := s.orchestrators[orchestratorID]
			s.orchMu.Unlock()
			if orchestrator == nil || orchestrator.closing.Load() {
				return nil, errors.New("input owner is unavailable")
			}
			input = cloneUserInput(input)
			if input.InternalID == "" {
				input.InternalID = newMessageID()
			}
			intent := &InputAdmissionIntent{SessionID: s.sessionID, AgentID: orchestratorID, InputID: input.InternalID,
				DraftRevision: draftRevision, OwnerEpoch: orchestrator.RuntimeEpoch, session: s, orchestrator: orchestrator,
				continued: &status, continuedInput: parkedInput, draft: input}
			s.registerInputAdmission(intent)
			return intent, nil
		}
	}
	if queue {
		s.orchMu.Lock()
		orchestrator := s.orchestrators[orchestratorID]
		s.orchMu.Unlock()
		if orchestrator == nil || orchestrator.closing.Load() || s.closing.Load() != 0 {
			return nil, errQueueOwnerUnavailable
		}
		if forceQueue && (orchestrator.TurnActive() || s.shouldQueueInput(orchestratorID)) {
			return nil, PlanReviewError("The agent has work in progress. Wait for it to finish, then try again.")
		}
		input = cloneUserInput(input)
		if input.InternalID == "" {
			input.InternalID = newMessageID()
		}
		intent := &InputAdmissionIntent{SessionID: s.sessionID, AgentID: orchestratorID, InputID: input.InternalID,
			DraftRevision: draftRevision, OwnerEpoch: orchestrator.RuntimeEpoch, session: s, orchestrator: orchestrator,
			request: turnRequest{input: input}, queued: true, queueEpoch: epoch}
		s.registerInputAdmission(intent)
		return intent, nil
	}
	return s.prepareReservedAdmissionLocked(orchestratorID, input, draftRevision)
}

// prepareReservedAdmission reserves a turn generation for immediate admission.
func (s *Session) prepareReservedAdmission(orchestratorID string, input provider.UserInput, draftRevision uint64) (*InputAdmissionIntent, error) {
	if s == nil {
		return nil, errors.New("session is unavailable")
	}
	s.admissionMu.Lock()
	defer s.admissionMu.Unlock()
	return s.prepareReservedAdmissionLocked(orchestratorID, input, draftRevision)
}

func (s *Session) prepareReservedAdmissionLocked(orchestratorID string, input provider.UserInput, draftRevision uint64) (*InputAdmissionIntent, error) {
	if s.closing.Load() != 0 {
		return nil, errors.New("session is closing")
	}
	if err := s.ValidateHistoryAdmission(); err != nil {
		return nil, err
	}
	s.orchMu.Lock()
	orchestrator := s.orchestrators[orchestratorID]
	s.orchMu.Unlock()
	if orchestrator == nil || orchestrator.closing.Load() {
		return nil, errors.New("input owner is unavailable")
	}
	input = cloneUserInput(input)
	if input.InternalID == "" {
		input.InternalID = newMessageID()
	}
	request, reserved := orchestrator.reserveTurn(input, nil, nil)
	if !reserved {
		return nil, ErrInputOwnerBusy
	}
	s.msgsMu.Lock()
	request.sessionTurn = s.turnNumber + 1
	s.msgsMu.Unlock()
	intent := &InputAdmissionIntent{
		SessionID: s.sessionID, AgentID: orchestratorID, InputID: input.InternalID,
		DraftRevision: draftRevision, TurnGeneration: request.generation, OwnerEpoch: orchestrator.RuntimeEpoch,
		session: s, orchestrator: orchestrator, request: request,
	}
	s.registerInputAdmission(intent)
	return intent, nil
}

func (s *Session) registerInputAdmission(intent *InputAdmissionIntent) {
	if s.pendingAdmissions == nil {
		s.pendingAdmissions = make(map[*InputAdmissionIntent]struct{})
	}
	s.pendingAdmissions[intent] = struct{}{}
}

func (s *Session) finishInputAdmission(intent *InputAdmissionIntent) {
	s.admissionMu.Lock()
	delete(s.pendingAdmissions, intent)
	s.admissionMu.Unlock()
}

// CommitInputAdmission durably accepts one prepared immutable input before it
// is queued for execution. It is intended to run in an off-UI command. Stop may
// cancel the reserved generation before/during this call; the local commit still
// succeeds exactly once and returns preservation_pending without starting work.
func (s *Session) CommitInputAdmission(ctx context.Context, intent *InputAdmissionIntent) InputAdmissionResult {
	if intent != nil && intent.continued != nil && intent.session == s && s != nil {
		return s.commitContinuedInput(ctx, intent)
	}
	if intent != nil && intent.queued && intent.session == s && s != nil {
		intent.mu.Lock()
		defer intent.mu.Unlock()
		if intent.committed {
			return intent.result
		}
		if intent.orchestrator == nil || intent.SessionID != s.sessionID || intent.AgentID != intent.orchestrator.ID ||
			intent.InputID == "" || intent.InputID != intent.request.input.InternalID || intent.OwnerEpoch != intent.orchestrator.RuntimeEpoch {
			return InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: errors.New("queued input admission intent is invalid")}
		}
		defer s.finishInputAdmission(intent)
		input := intent.request.input
		if err := s.checkMentions(ctx, intent.AgentID, input); err != nil {
			intent.committed = true
			intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: err}
			return intent.result
		}
		unlock, err := s.lockInputExecution(intent.request.input)
		if err != nil {
			intent.committed = true
			intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: err}
			return intent.result
		}
		defer unlock()
		if err := s.invalidateGoalHandover("New queued human input was accepted."); err != nil {
			return InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionStorageFailure, Err: err}
		}
		receipt, err := s.queueInput(intent, input, nil)
		intent.committed = true
		if err != nil {
			kind := InputAdmissionStorageFailure
			if _, ok := errors.AsType[usertext.InputError](err); ok {
				kind = InputAdmissionPreLocalRejection
			}
			intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: kind, Err: err}
			return intent.result
		}
		receipt.OwnerEpoch = intent.OwnerEpoch
		intent.result = InputAdmissionResult{Status: InputAdmissionQueued, Receipt: receipt}
		return intent.result
	}
	if s == nil || intent == nil || intent.session != s || intent.orchestrator == nil ||
		intent.SessionID != s.sessionID || intent.AgentID != intent.orchestrator.ID ||
		intent.InputID == "" || intent.TurnGeneration == 0 {
		return InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: errors.New("input admission intent is invalid")}
	}
	intent.mu.Lock()
	defer intent.mu.Unlock()
	if intent.committed {
		return intent.result
	}
	defer s.finishInputAdmission(intent)
	// Reserve the next-turn policy before the filesystem mutation lock
	// (settling a plan also takes settings before that lock). The recovery
	// envelope publishes it with the accepted input and its original revision.
	// Starting this already-admitted turn must not publish the context again.
	if ctx == nil {
		ctx = context.Background()
	}
	input := cloneUserInput(intent.request.input)
	if !intent.dequeue && !intent.mentionsChecked {
		if err := s.checkMentions(ctx, intent.AgentID, input); err != nil {
			intent.orchestrator.endTurn(intent.TurnGeneration)
			intent.committed = true
			intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: err}
			return intent.result
		}
	}
	// Do not let a fast follow-up overtake an accepted message from Stop.
	// This is the persistence worker, never the shell's reservation path.
	if o := intent.orchestrator; o.passiveThrough.Load() != 0 {
		if err := s.admitPassiveCollaboration(o, o.sender); err != nil {
			o.endTurn(intent.TurnGeneration)
			intent.committed = true
			intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionStorageFailure, Err: err}
			return intent.result
		}
	}
	sourceID := ""
	if input.ControlTarget != nil {
		sourceID = input.ControlTarget.ExecutionID
	}
	cycle, releasePolicy, err := s.capturePlanInvestigationTurn(context.WithoutCancel(ctx), nil, sourceID, input.InternalID)
	if err != nil {
		intent.orchestrator.endTurn(intent.TurnGeneration)
		intent.committed = true
		intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionStorageFailure, Err: err}
		return intent.result
	}
	defer releasePolicy()
	unlock, executionErr := s.lockInputExecution(intent.request.input)
	if executionErr != nil {
		intent.orchestrator.endTurn(intent.TurnGeneration)
		intent.committed = true
		intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionPreLocalRejection, Err: executionErr}
		return intent.result
	}
	defer unlock()
	if err := s.invalidateGoalHandover("New human input was accepted."); err != nil {
		intent.orchestrator.endTurn(intent.TurnGeneration)
		return InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionStorageFailure, Err: err}
	}
	// Context cancellation stops execution, not ownership of an already
	// prepared local send. Persistence uses the session lifetime below.
	orchestrator, request := intent.orchestrator, intent.request
	request.input = input
	var cfg *Config
	if s.runtimeProfile != nil {
		cfg = s.runtimeProfile.EffectiveConfig(intent.AgentID)
	}
	s.applyMemoryForTurn()
	request.memoryPrepared = true
	// Use the same retained suffix as steering. Never hold the conversation
	// lock across memory, attachment or mention I/O.
	s.msgsMu.Lock()
	retained := append([]provider.ChatMessage(nil), s.activeContext...)
	s.msgsMu.Unlock()
	prepared, _ := s.prepareInput(context.WithoutCancel(ctx), input, cfg, orchestrator, retained...)
	message := prepared.Message
	message.InternalID = input.InternalID
	message.DisplayContent = input.DisplayContent()
	createdAt := time.Now()
	meta := canonicalizeDisplayMeta(message, sessiondb.DisplayMeta{DisplayRole: "user", DisplayContent: message.DisplayContent, ReferenceLabels: prepared.ReferenceLabels, Attachments: prepared.Attachments, TurnGeneration: request.generation}, "", 0, createdAt)
	s.msgsMu.Lock()
	turn := request.sessionTurn
	deltas := []sessiondb.ContextMessageDelta{contextDelta(message, meta, turn, createdAt, intent.AgentID)}
	for _, enrichment := range prepared.Enrichment {
		meta := canonicalizeDisplayMeta(enrichment, sessiondb.DisplayMeta{DisplayRole: "hidden_runtime_context", ContextOnly: true}, "", 0, createdAt)
		deltas = append(deltas, contextDelta(enrichment, meta, turn, createdAt, intent.AgentID))
	}
	checkpoint := sessiondb.RecoveryCheckpoint{
		Status:       turnloop.NewSupervisor(intent.AgentID, request.generation, nil).CheckpointStatus(),
		PendingInput: cloneUserInput(input), InputAdmitted: true, PlanningCycle: &cycle,
		Archive:       append([]provider.ChatMessage(nil), s.msgs...),
		ActiveContext: append([]provider.ChatMessage(nil), s.activeContext...),
	}
	if s.archive.tailOnly {
		prefix := s.archive.head
		checkpoint.ArchivePrefix = &prefix
	}
	for _, delta := range deltas {
		checkpoint.Archive = append(checkpoint.Archive, delta.Message)
		checkpoint.ActiveContext = append(checkpoint.ActiveContext, delta.Message)
	}
	state, err := s.publishQueuedInput(intent, sessiondb.ContextPublication{RuntimeAgentID: intent.AgentID, Recovery: &checkpoint, Mutation: sessiondb.ContextMutation{Append: deltas}})
	if err == nil {
		s.turnNumber = max(s.turnNumber, turn)
		for _, delta := range deltas {
			s.msgs = append(s.msgs, delta.Message)
			s.msgTurns = append(s.msgTurns, delta.Turn)
			s.displayMetas = append(s.displayMetas, delta.Meta)
			s.createdAts = append(s.createdAts, delta.CreatedAt)
		}
	}
	s.msgsMu.Unlock()
	if err != nil {
		orchestrator.endTurn(request.generation)
		intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: InputAdmissionStorageFailure, Err: err}
		intent.committed = true
		return intent.result
	}
	notifyAttachmentIssues(s.orchestratorSender(intent.AgentID), intent.AgentID, prepared.AttachmentIssues)
	receipt := InputAdmissionReceipt{SessionID: s.sessionID, AgentID: intent.AgentID, InputID: input.InternalID, ContextRevision: state.Revision, TurnGeneration: request.generation, OwnerEpoch: intent.OwnerEpoch, DraftRevision: intent.DraftRevision, AcceptedAt: createdAt}
	checkpoint.ContextOwnerID, checkpoint.ContextRevision, checkpoint.ContextGeneration, checkpoint.ContextReason = s.sessionID, state.Revision, state.Generation, state.Reason
	checkpoint.ActiveContext = append([]provider.ChatMessage(nil), state.Messages...)
	request.recovery = &checkpoint
	if intent.dequeue {
		// Publish settlement before provider work can stream or finish. The
		// exact row stays chronological even with another pending prompt behind it.
		if sender := s.orchestratorSender(intent.AgentID); sender != nil {
			data := map[string]any{"input_id": intent.InputID}
			if len(meta.Snapshots) == 1 {
				data["message"] = meta.Snapshots[0]
			}
			sender.SendAgentEventWithID("queued_input_admitted", data, intent.AgentID)
		}
	}
	if !orchestrator.enqueueReserved(request) {
		orchestrator.endTurn(request.generation)
		intent.result = InputAdmissionResult{Status: InputAdmissionPreservationPending, Receipt: receipt, ErrorKind: InputAdmissionDispatchFailure, Err: errors.New("input was saved to context but execution is unavailable")}
		intent.committed = true
		return intent.result
	}
	intent.result = InputAdmissionResult{Status: InputAdmissionAccepted, Receipt: receipt}
	intent.committed = true
	return intent.result
}

// commitContinuedInput settles the exact parked incident the intent captured,
// then admits the message through the ordinary reserved path. A stale intent
// (Retry, Stop or another shell settled the incident first) is rejected and
// the draft is kept; a settled incident with a failed admission stays settled
// and truthful, so the user can simply send again.
func (s *Session) commitContinuedInput(ctx context.Context, intent *InputAdmissionIntent) InputAdmissionResult {
	intent.mu.Lock()
	defer intent.mu.Unlock()
	if intent.committed {
		return intent.result
	}
	defer s.finishInputAdmission(intent)
	reject := func(kind InputAdmissionErrorKind, err error) InputAdmissionResult {
		intent.committed = true
		intent.result = InputAdmissionResult{Status: InputAdmissionRejected, ErrorKind: kind, Err: err}
		return intent.result
	}
	if intent.orchestrator == nil || intent.SessionID != s.sessionID || intent.AgentID != intent.orchestrator.ID ||
		intent.InputID == "" || intent.InputID != intent.draft.InternalID || intent.OwnerEpoch != intent.orchestrator.RuntimeEpoch {
		return reject(InputAdmissionPreLocalRejection, errors.New("input admission intent is invalid"))
	}
	if err := s.checkMentions(ctx, intent.AgentID, intent.draft); err != nil {
		return reject(InputAdmissionPreLocalRejection, err)
	}
	s.lifecycleMu.Lock()
	err := s.continueRecoveryForHuman(intent.AgentID, intent.continued.ID, intent.continued.Generation)
	s.lifecycleMu.Unlock()
	if err != nil {
		return reject(InputAdmissionPreLocalRejection, err)
	}
	// A parked loop iteration ends like a stopped one; the user took over.
	s.loopTurnEnd(intent.continuedInput, true, false, false, "")
	reserved, err := s.prepareReservedAdmission(intent.AgentID, intent.draft, intent.DraftRevision)
	if err != nil {
		return reject(InputAdmissionPreLocalRejection, err)
	}
	reserved.mentionsChecked = true
	intent.result = s.CommitInputAdmission(ctx, reserved)
	intent.committed = true
	return intent.result
}
