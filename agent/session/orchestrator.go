package session

import (
	"context"
	"sync"
	"sync/atomic"

	"crude/agent/collaboration"
	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/types/conversation"
)

type Orchestrator struct {
	ID             string
	session        *Session
	BlockResolveCh chan conversation.BlockResponse
	closing        atomic.Bool
	stopCh         chan struct{}
	sender         EventSender
	RuntimeEpoch   uint64
	RunID          string
	RunVersion     uint64
	// The idle loop drains this journal prefix without starting another run.
	// A negative value fences wake-ups until a failed boundary read succeeds.
	passiveMu       sync.Mutex
	passiveThrough  atomic.Int64
	stoppedChildren map[string]string // child run -> agent, guarded by turnMu

	turnMu         sync.Mutex
	turnGeneration uint64
	turnCancel     context.CancelFunc
	turnCancelling bool
	turnSealed     bool
	// compactionRequest is a human compaction the current turn accepted. The
	// run takes it before its next model request; a turn that ends first hands
	// it to the session's exclusive compaction. compactionSealed closes
	// acceptance at that hand-off, so a later request waits for the gate.
	compactionRequest manualCompaction
	compactionSealed  bool
	// compactionWake is closed while compactionRequest is pending, so the
	// turn's blocking waits end and the next step boundary compacts.
	compactionWake chan struct{}
	// retryWaiting is set while the turn's request waits to retry after a
	// provider failure: from its "retry" event to the next event.
	retryWaiting atomic.Bool
	inputCh      chan turnRequest
}

// manualCompaction belongs to one turn under turnMu. Taking it ends the
// wake-up, not the request: the same ID stays reserved through extraction.
type manualCompaction struct {
	id    string
	taken bool
}

type turnRequest struct {
	sessionTurn    int
	input          provider.UserInput
	ctx            context.Context
	generation     uint64
	deliveries     []collaboration.PendingDelivery
	recovery       *sessiondb.RecoveryCheckpoint
	retry          bool
	memoryPrepared bool
}

func (o *Orchestrator) reserveTurn(input provider.UserInput, deliveries []collaboration.PendingDelivery, recovery *sessiondb.RecoveryCheckpoint) (turnRequest, bool) {
	if o == nil || o.closing.Load() {
		return turnRequest{}, false
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if o.closing.Load() || o.turnCancel != nil || len(deliveries) != 0 && o.passiveThrough.Load() != 0 {
		cancel()
		return turnRequest{}, false
	}
	if o.session != nil {
		if o.session.ValidateHistoryAdmission() != nil {
			cancel()
			return turnRequest{}, false
		}
		o.session.recoveryMu.Lock()
		_, unfinished := o.session.pendingRecoveries[o.ID]
		o.session.recoveryMu.Unlock()
		if unfinished || o.session.compactionActive(o.ID) {
			cancel()
			return turnRequest{}, false
		}
	}
	o.turnGeneration++
	o.turnCancel, o.turnCancelling = cancel, false
	o.turnSealed = false
	o.compactionRequest, o.compactionSealed, o.compactionWake = manualCompaction{}, false, nil
	o.retryWaiting.Store(false)
	return turnRequest{input: input, ctx: ctx, generation: o.turnGeneration, deliveries: append([]collaboration.PendingDelivery(nil), deliveries...), recovery: recovery}, true
}

func (o *Orchestrator) enqueueReserved(request turnRequest) bool {
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if o.closing.Load() || o.session != nil && o.session.closing.Load() != 0 || o.turnGeneration != request.generation || o.turnCancel == nil || o.turnCancelling || request.ctx.Err() != nil {
		return false
	}
	select {
	case o.inputCh <- request:
		return true
	default:
		return false
	}
}

func (o *Orchestrator) submitRecovery(checkpoint sessiondb.RecoveryCheckpoint) bool {
	if o == nil || o.closing.Load() || checkpoint.Status.Generation == 0 {
		return false
	}
	ctx, cancel := context.WithCancel(context.Background())
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if o.closing.Load() || o.turnCancel != nil || checkpoint.Status.Generation < o.turnGeneration {
		cancel()
		return false
	}
	if o.session != nil && o.session.ValidateHistoryAdmission() != nil {
		cancel()
		return false
	}
	o.turnGeneration = checkpoint.Status.Generation
	o.turnCancel = cancel
	o.turnCancelling = false
	o.turnSealed = false
	o.compactionRequest, o.compactionSealed, o.compactionWake = manualCompaction{}, false, nil
	o.retryWaiting.Store(false)
	copy := checkpoint
	request := turnRequest{
		input: cloneUserInput(checkpoint.PendingInput), ctx: ctx,
		generation: checkpoint.Status.Generation, recovery: &copy, retry: true,
	}
	select {
	case o.inputCh <- request:
		return true
	default:
		o.turnCancel = nil
		cancel()
		return false
	}
}

func NewOrchestrator(id string, s *Session) *Orchestrator {
	var generation uint64
	if s != nil {
		generation = s.recoveredTurnGenerations[id]
		s.usageMu.RLock()
		for _, record := range s.usageRecords {
			if record.AgentID == id {
				generation = max(generation, record.TurnGeneration)
			}
		}
		s.usageMu.RUnlock()
	}
	return &Orchestrator{
		ID:             id,
		turnGeneration: generation,
		session:        s,
		BlockResolveCh: make(chan conversation.BlockResponse, 8),
		stopCh:         make(chan struct{}),
		inputCh:        make(chan turnRequest, 1),
	}
}

// SubmitInput creates and registers the turn context before publishing work to
// the session loop. Cancellation is therefore reliable even in the tiny
// admission-to-receive window that channel-only signalling could not cover.
func (o *Orchestrator) SubmitInput(input provider.UserInput) bool {
	if o != nil && o.session != nil {
		input = o.session.bindInputExecution(input)
	}
	return o.submitTurn(input, nil, nil)
}

func (o *Orchestrator) SubmitCollaboration(input provider.UserInput, deliveries []collaboration.PendingDelivery) bool {
	if len(deliveries) == 0 {
		return false
	}
	return o.submitTurn(input, deliveries, nil)
}

func (o *Orchestrator) submitTurn(input provider.UserInput, deliveries []collaboration.PendingDelivery, recovery *sessiondb.RecoveryCheckpoint) bool {
	request, ok := o.reserveTurn(input, deliveries, recovery)
	if !ok {
		return false
	}
	if o.enqueueReserved(request) {
		return true
	}
	o.endTurn(request.generation)
	return false
}

func (o *Orchestrator) endTurn(generation uint64) []string {
	o.turnMu.Lock()
	if generation != o.turnGeneration {
		o.turnMu.Unlock()
		return nil
	}
	if o.turnCancelling && !o.closing.Load() && o.RuntimeEpoch != 0 {
		// Keep the turn slot until the journal cut is installed, but don't
		// hold the admission lock across storage or delay context cancellation.
		o.turnMu.Unlock()
		o.fenceStoppedInbox(generation)
		o.turnMu.Lock()
		if generation != o.turnGeneration {
			o.turnMu.Unlock()
			return nil
		}
	}
	cancel := o.turnCancel
	o.turnCancel = nil
	o.turnCancelling = false
	o.turnSealed = false
	o.compactionRequest, o.compactionSealed, o.compactionWake = manualCompaction{}, false, nil
	o.retryWaiting.Store(false)
	o.RunID = ""
	o.RunVersion = 0
	o.turnMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

// CancelTurn synchronously marks the current generation as cancelling before
// invoking its context cancel function. A later turn can never observe it.
func (o *Orchestrator) CancelTurn() (bool, collaboration.Run) {
	return o.cancelTurnForGeneration(0)
}

// Zero selects the current turn for an ordinary immediate Stop. Recovery
// actions supply their captured generation so a replaced context is never hit.
func (o *Orchestrator) cancelTurnForGeneration(expected uint64) (bool, collaboration.Run) {
	if o == nil {
		return false, collaboration.Run{}
	}
	o.turnMu.Lock()
	if o.turnCancel == nil || expected != 0 && o.turnGeneration != expected {
		o.turnMu.Unlock()
		return false, collaboration.Run{}
	}
	run := collaboration.Run{ID: o.RunID, AgentID: o.ID, RuntimeEpoch: o.RuntimeEpoch, Version: o.RunVersion}
	if o.turnCancelling {
		o.turnMu.Unlock()
		return true, run
	}
	o.turnCancelling = true
	cancel := o.turnCancel
	generation := o.turnGeneration
	o.turnMu.Unlock()
	cancel()
	if runner := o.subAgentRunner(); runner != nil {
		runner.CancelActiveForTurn(generation)
	}
	return true, run
}

func (o *Orchestrator) cancelCollaborationRun(runID string, expectedVersion, appliedVersion uint64) error {
	o.turnMu.Lock()
	if o.RunID != runID || o.RunVersion != expectedVersion || o.turnCancel == nil {
		o.turnMu.Unlock()
		return collaboration.ErrStale
	}
	o.RunVersion = appliedVersion
	o.turnCancelling = true
	cancel, generation := o.turnCancel, o.turnGeneration
	o.turnMu.Unlock()
	cancel()
	if runner := o.subAgentRunner(); runner != nil {
		runner.CancelActiveForTurn(generation)
	}
	return nil
}

// ResolveBlock hands a block response to the waiting turn and reports whether it was accepted.
func (o *Orchestrator) ResolveBlock(response conversation.BlockResponse) bool {
	if o == nil || response.RequestID == "" || o.closing.Load() {
		return false
	}
	select {
	case o.BlockResolveCh <- response:
		return true
	default:
		return false
	}
}

// requestCompaction returns the turn's existing or newly accepted request.
// Only an empty result permits the caller to reserve exclusive work.
func (o *Orchestrator) requestCompaction(operationID string) manualCompaction {
	if o == nil {
		return manualCompaction{}
	}
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	// Stop and the turn-end handoff must not let a repeat bypass this ID.
	if o.compactionRequest.id != "" {
		return o.compactionRequest
	}
	if o.turnCancel == nil || o.turnCancelling || o.compactionSealed || o.closing.Load() {
		return manualCompaction{}
	}
	o.compactionRequest = manualCompaction{id: operationID}
	close(o.compactionWakeLocked())
	return o.compactionRequest
}

// observeRetryWait follows the turn's events: a request that failed and
// waits to retry emits "retry"; its next attempt, or any other progress,
// emits another event first.
func (o *Orchestrator) observeRetryWait(eventType string) {
	o.retryWaiting.Store(eventType == "retry")
}

// waitingToRetry reports whether the turn's request waits to retry.
func (o *Orchestrator) waitingToRetry() bool {
	return o != nil && o.retryWaiting.Load()
}

// compactionPending is closed while the current turn holds a human compaction
// request it has not taken yet.
func (o *Orchestrator) compactionPending() <-chan struct{} {
	if o == nil {
		return nil
	}
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	return o.compactionWakeLocked()
}

func (o *Orchestrator) compactionWakeLocked() chan struct{} {
	if o.compactionWake == nil {
		o.compactionWake = make(chan struct{})
	}
	return o.compactionWake
}

// takeCompactionRequest starts a pending request once, at a step boundary.
func (o *Orchestrator) takeCompactionRequest(generation uint64) string {
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if generation != o.turnGeneration || o.turnCancelling || o.compactionSealed ||
		o.compactionRequest.id == "" || o.compactionRequest.taken {
		return ""
	}
	o.compactionRequest.taken = true
	o.compactionWake = nil
	return o.compactionRequest.id
}

func (o *Orchestrator) finishCompactionRequest(generation uint64, id string) {
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if generation == o.turnGeneration && o.compactionRequest.taken && o.compactionRequest.id == id {
		o.compactionRequest = manualCompaction{}
	}
}

// sealCompactionRequests closes acceptance as the turn ends and returns the
// request it did not take.
func (o *Orchestrator) sealCompactionRequests(generation uint64) string {
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	if generation != o.turnGeneration || o.compactionSealed {
		return ""
	}
	o.compactionSealed = true
	if o.compactionRequest.taken {
		return ""
	}
	// Keep the pending ID visible to repeats until the exclusive operation
	// is registered and endTurn releases this turn.
	o.compactionWake = nil
	return o.compactionRequest.id
}

func (o *Orchestrator) TurnActive() bool {
	if o == nil {
		return false
	}
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	return o.turnCancel != nil
}

func (o *Orchestrator) setCollaborationRun(run collaboration.Run) {
	o.turnMu.Lock()
	o.RunID, o.RunVersion = run.ID, run.Version
	o.turnMu.Unlock()
}

func (o *Orchestrator) collaborationRunIdentity() (string, uint64) {
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	return o.RunID, o.RunVersion
}

// AgentTurnGeneration includes interrupted and unbilled turns and is restored from
// durable runtime state. Usage request counts are not the session turn clock.
func (s *Session) AgentTurnGeneration(id string) uint64 {
	if s == nil {
		return 0
	}
	s.orchMu.Lock()
	o := s.orchestrators[id]
	s.orchMu.Unlock()
	if o == nil {
		return s.recoveredTurnGenerations[id]
	}
	o.turnMu.Lock()
	defer o.turnMu.Unlock()
	return o.turnGeneration
}

func (o *Orchestrator) subAgentRunner() *SubAgentRunner {
	if o == nil || o.session == nil {
		return nil
	}
	return o.session.SubAgentRunner()
}
