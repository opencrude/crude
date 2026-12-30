package turnloop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	rand2 "math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/conversation"
)

// externalStart is the state at which a run goes to an agent program: the
// start of a run, or a request boundary of a native run whose connection the
// person changed to an agent.
type externalStart struct {
	messages     []provider.ChatMessage
	archive      []provider.ChatMessage // nil: build it as Run does
	systemPrompt string
	runtime      <-chan RuntimeMessage
	stopID       string
	shownText    bool
	// prepared reports that a native run already gave this context the
	// project guidance and the run's continuity facts.
	prepared bool
}

// externalInput is input that a turn gave to the agent.
type externalInput struct {
	runtime  RuntimeMessage
	messages []provider.ChatMessage
}

// externalRun is the state that the turns of one external run share. The
// agent reports on its own goroutines, so mu guards every change. A turn that
// holds its own lock may take mu, never the reverse.
type externalRun struct {
	agent   *Agent
	prompts *promptLane
	// serial runs Crude's own tools that can ask or change files one after
	// another, as a native tool batch does.
	serial chan struct{}
	// arrived tells the runner that input waits.
	arrived chan struct{}

	mu      sync.Mutex
	msgs    []provider.ChatMessage
	archive []provider.ChatMessage
	tools   []provider.ToolDef
	input   []RuntimeMessage
	// alone reports input that the agent reads only as a prompt of its own.
	alone func(provider.ChatMessage) bool
	// joins reports that the agent takes input during a turn.
	joins    bool
	saveErr  error
	inputErr error
	// noticesHeld reports notices that the agent has and the transcript not
	// yet.
	noticesHeld atomic.Bool

	guidanceMu sync.Mutex
	// toolsMu is read-locked while a tool of Crude runs, because the run of a
	// tool reads the list that a refresh replaces.
	toolsMu sync.RWMutex
	// recalls are the memory choices that still run beside the agent.
	recalls sync.WaitGroup
}

// append adds messages to the context and saves it, as each step of a native
// run does.
func (r *externalRun) append(messages ...provider.ChatMessage) {
	if len(messages) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range messages {
		if messages[i].InternalID == "" {
			messages[i].InternalID = provider.NewMessageID()
		}
	}
	r.msgs = append(r.msgs, messages...)
	r.archive = append(r.archive, messages...)
	r.publishLocked()
	if a := r.agent; r.saveErr == nil && a.Checkpoint != nil {
		r.saveErr = a.Checkpoint(append([]provider.ChatMessage(nil), r.archive...), append([]provider.ChatMessage(nil), r.msgs...))
	}
}

func (r *externalRun) publishLocked() {
	r.agent.lastActiveContext = append([]provider.ChatMessage(nil), r.msgs...)
	r.agent.lastArchive = append([]provider.ChatMessage(nil), r.archive...)
}

func (r *externalRun) messages() []provider.ChatMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]provider.ChatMessage(nil), r.msgs...)
}

func (r *externalRun) archiveMessages() []provider.ChatMessage {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]provider.ChatMessage(nil), r.archive...)
}

func (r *externalRun) toolDefs() []provider.ToolDef {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.tools
}

func (r *externalRun) setTools(defs []tools.ToolDef) {
	r.mu.Lock()
	r.tools = toolDefsToProviderDefs(defs)
	r.mu.Unlock()
}

func (r *externalRun) saveFailure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.saveErr
}

// queue adds input that waits for the agent. A fact that needs no answer goes
// with other input, at the next tool boundary or with the next prompt: an
// agent that gets it while it writes its answer would answer a second time.
func (r *externalRun) queue(message RuntimeMessage) {
	r.mu.Lock()
	r.input = append(r.input, message)
	r.mu.Unlock()
	if !message.passive {
		r.signal()
	}
}

// factJoins reports whether an agent that takes input during its turn can get
// a fact that waits.
func (r *externalRun) factJoins() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.joins && len(r.input) > 0 && !r.aloneLocked(r.input[0])
}

func (r *externalRun) nextInput() (RuntimeMessage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.nextInputLocked()
}

func (r *externalRun) nextInputLocked() (RuntimeMessage, bool) {
	if len(r.input) == 0 {
		return RuntimeMessage{}, false
	}
	next := r.input[0]
	r.input = r.input[1:]
	return next, true
}

func (r *externalRun) aloneLocked(message RuntimeMessage) bool {
	return r.alone != nil && r.alone(message.Message)
}

// joiningInput returns the next input that can join a prompt. Input that
// needs a prompt of its own stays, and so does all that came after it.
func (r *externalRun) joiningInput() (RuntimeMessage, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.input) > 0 && r.aloneLocked(r.input[0]) {
		return RuntimeMessage{}, false
	}
	return r.nextInputLocked()
}

// standsAlone reports whether a message needs a prompt of its own.
func (r *externalRun) standsAlone(message RuntimeMessage) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.aloneLocked(message)
}

func (r *externalRun) returnInput(message RuntimeMessage) {
	r.mu.Lock()
	r.input = append([]RuntimeMessage{message}, r.input...)
	r.mu.Unlock()
	r.signal()
}

// signal tells the runner that input waits.
func (r *externalRun) signal() {
	select {
	case r.arrived <- struct{}{}:
	default:
	}
}

// waiting reports whether input waits that needs an answer and can join the
// work of the agent.
func (r *externalRun) waiting() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, message := range r.input {
		if r.aloneLocked(message) {
			return false
		}
		if !message.passive {
			return true
		}
	}
	return false
}

// admit puts one input message into the context.
func (r *externalRun) admit(ctx context.Context, runtime RuntimeMessage) error {
	msgs := r.messages()
	staged, prepareErr := runtime.staged(ctx, msgs)
	if err := r.commitInput(externalInput{runtime: runtime, messages: staged}); err != nil {
		return err
	}
	if prepareErr != nil {
		if runtime.Release != nil {
			runtime.Release("human steering preparation failed")
		}
		r.agent.setRunFailure(prepareErr, rootprompt.RecoveryInterrupted, RecoveryFailurePrepareInput)
		return prepareErr
	}
	return nil
}

func (r *externalRun) commitInput(input externalInput) error {
	prospective := append(r.messages(), input.messages...)
	if input.runtime.Admit != nil {
		if err := input.runtime.Admit(prospective); err != nil {
			if input.runtime.Release != nil {
				input.runtime.Release("context admission failed")
			}
			r.agent.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			return err
		}
	}
	r.append(input.messages...)
	return nil
}

// InputWaits tells the runner that the person, another agent or Crude wrote
// something for the agent while it works. An agent that takes input during a
// turn gets it at once with TakeInput.
func (t *ExternalTurn) InputWaits() <-chan struct{} {
	if t.run == nil {
		return nil
	}
	return t.run.arrived
}

// RouteChanged returns a channel that closes when the person chose another
// model or account for this agent. A runner that waits for someone else to
// begin work then ends its turn, so that the choice applies at once.
func (t *ExternalTurn) RouteChanged() <-chan struct{} {
	a := t.Agent
	if a == nil || a.RequestBoundary == nil {
		return nil
	}
	if a.RetryRouteChanged == nil && a.RequestBoundary() {
		changed := make(chan struct{})
		close(changed)
		return changed
	}
	return a.RetryRouteChanged
}

// InputAlone tells the turn loop which input the agent reads only as a prompt
// of its own, such as a slash command. That input waits until the agent ended
// its work, and nothing else goes into its prompt.
func (t *ExternalTurn) InputAlone(alone func(provider.ChatMessage) bool) {
	if t.run == nil {
		return
	}
	t.run.mu.Lock()
	t.run.alone = alone
	t.run.mu.Unlock()
}

// InputJoins tells the turn loop that the agent takes input during a turn.
func (t *ExternalTurn) InputJoins() {
	if t.run != nil {
		t.run.mu.Lock()
		t.run.joins = true
		t.run.mu.Unlock()
	}
}

// AtBoundary tells the runner that the agent's tool calls ended while input
// waits. An agent that takes no input during a turn is stopped here and gets
// the input as its next prompt: no work is lost at this point.
func (t *ExternalTurn) AtBoundary() <-chan struct{} { return t.boundary }

func (t *ExternalTurn) toolBoundary() {
	if t.run == nil {
		return
	}
	if t.run.factJoins() {
		t.run.signal()
	}
	if !t.run.waiting() {
		return
	}
	select {
	case t.boundary <- struct{}{}:
	default:
	}
}

// TakeInput returns the input that waits for the agent and can join its work,
// oldest first. The runner must give it to the agent. The transcript shows it after the tool
// calls and the message that the agent works on now, where the agent reads
// it.
func (t *ExternalTurn) TakeInput(ctx context.Context) []provider.ChatMessage {
	if t.run == nil {
		return nil
	}
	t.taking.Lock()
	defer t.taking.Unlock()
	var taken []provider.ChatMessage
	for {
		runtime, ok := t.run.joiningInput()
		if !ok {
			return taken
		}
		current := t.run.messages()
		t.mu.Lock()
		for _, input := range t.held {
			current = append(current, input.messages...)
		}
		t.mu.Unlock()
		staged, err := runtime.staged(ctx, current)
		if err != nil {
			// The end of the turn admits it and reports the problem.
			t.run.returnInput(runtime)
			return taken
		}
		t.mu.Lock()
		if t.closed {
			t.mu.Unlock()
			t.run.returnInput(runtime)
			return taken
		}
		t.held = append(t.held, externalInput{runtime: runtime, messages: staged})
		if !t.openLocked() && t.text.Len() == 0 && t.thinking.Len() == 0 {
			t.placeHeldLocked()
		}
		t.mu.Unlock()
		taken = append(taken, staged...)
	}
}

// TakeNotices returns messages of other agents and facts of Crude that came
// during the turn. The runner gives them to the agent with the result of a
// tool, as each request of a native run holds them.
func (t *ExternalTurn) TakeNotices() []provider.ChatMessage {
	a := t.Agent
	if t.run == nil || a == nil || a.PrepareRuntimeNotices == nil {
		return nil
	}
	t.taking.Lock()
	defer t.taking.Unlock()
	if t.run.noticesHeld.Load() {
		// The transcript does not have the last ones yet, so they would come
		// a second time.
		return nil
	}
	notices := a.PrepareRuntimeNotices(t.run.messages())
	if len(notices) == 0 {
		return nil
	}
	admit := func(prospective []provider.ChatMessage) error {
		defer t.run.noticesHeld.Store(false)
		if a.CommitRuntimeNotices != nil {
			if err := a.CommitRuntimeNotices(prospective); err != nil {
				return fmt.Errorf("runtime notice context admission failed: %w", err)
			}
		}
		if a.RuntimeNoticesAccepted != nil {
			a.RuntimeNoticesAccepted()
		}
		return nil
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.run.noticesHeld.Store(true)
	t.held = append(t.held, externalInput{runtime: RuntimeMessage{Admit: admit}, messages: notices})
	if !t.openLocked() && t.text.Len() == 0 && t.thinking.Len() == 0 {
		t.placeHeldLocked()
	}
	return notices
}

// StartPrompt ends the work of the current prompt before the runner gives
// the agent the next one in the same turn: open calls end as cancelled, and
// input that the agent has goes into the transcript here.
func (t *ExternalTurn) StartPrompt() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.closeToolsLocked()
	t.flushToolsLocked()
	t.flushTextLocked()
	t.settleLocked()
	t.placeHeldLocked()
	t.textSeen, t.thoughtSeen = false, false
	t.requestID = externalRequestID()
}

// placeHeldLocked puts the input that the agent already has into the
// transcript after all that the agent did before it.
func (t *ExternalTurn) placeHeldLocked() {
	if len(t.held) == 0 || t.run == nil {
		return
	}
	t.flushToolsLocked()
	t.flushTextLocked()
	t.settleLocked()
	if len(t.out) > 0 {
		return // a call still runs; its end places the input
	}
	held := t.held
	t.held = nil
	for _, input := range held {
		if err := t.run.commitInput(input); err != nil {
			t.run.mu.Lock()
			t.run.inputErr = err
			t.run.mu.Unlock()
		}
	}
	// The next text is a new message, after the input.
	t.textSeen, t.thoughtSeen = false, false
	t.requestID = externalRequestID()
}

func externalRequestID() string { return fmt.Sprintf("req-%016x", rand2.Uint64()) }

// Note tells the agent why Crude stopped an action, as soon as the agent can
// take input: an agent that ended its turn over it goes on with the reason.
func (t *ExternalTurn) Note(text string) {
	if t.run != nil && strings.TrimSpace(text) != "" {
		t.run.queue(RuntimeMessage{Message: runtimeContextMessage(text)})
	}
}

func runtimeContextMessage(text string) provider.ChatMessage {
	message := provider.NewTextMessage("user", text)
	message.InternalID = provider.NewMessageID()
	message.Origin, message.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
	return message
}

// observePaths reads the project guidance of folders that the agent starts to
// work in and gives the agent what is new, as a native run does.
func (t *ExternalTurn) observePaths(ctx context.Context, paths []string) {
	if t.run == nil || len(paths) == 0 {
		return
	}
	a := t.Agent
	t.run.guidanceMu.Lock()
	defer t.run.guidanceMu.Unlock()
	if a.guidance == nil {
		return
	}
	changed, err := a.guidance.loadPaths(ctx, paths)
	a.guidance.warnOnce(t.emit)
	if !changed || err != nil {
		return
	}
	if rendered, err := a.refreshProjectGuidance(ctx, t.basePrompt); err == nil && rendered != "" {
		t.run.queue(RuntimeMessage{Message: runtimeContextMessage(rootprompt.GuidanceProjectionUpdate(rendered)), passive: true})
	}
}

// runExternal is Run for an agent with an ExternalRunner.
func (a *Agent) runExternal(
	ctx context.Context,
	start externalStart,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
	sessionID string,
) []provider.ChatMessage {
	systemPrompt, runtimeCh, stopID := start.systemPrompt, start.runtime, start.stopID
	if !start.prepared {
		prompt, err := a.loadProjectGuidance(ctx, systemPrompt)
		if err != nil {
			a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureGuidance)
			a.emitError(emit, fmt.Errorf("cannot start project work before reading complete guidance: %w", err))
			return a.ArchiveContext()
		}
		systemPrompt = prompt
		a.guidance.warnOnce(emit)
	}
	runCtx, endRun := context.WithCancel(ctx)
	run := &externalRun{
		agent: a, prompts: newPromptLane(blockResolveCh), serial: make(chan struct{}, 1), arrived: make(chan struct{}, 1),
		msgs: append([]provider.ChatMessage(nil), start.messages...), archive: start.archive,
	}
	if run.archive == nil {
		run.archive = []provider.ChatMessage{{Role: "system", Content: provider.TextContent(systemPrompt)}}
		if a.ContextArchive != nil {
			run.archive = append(run.archive, a.ContextArchive...)
		} else if a.ReviewArchive == nil {
			run.archive = append(run.archive, start.messages...)
		}
	}
	run.publishLocked()
	defer func() {
		endRun()
		run.recalls.Wait()
	}()
	stopped := false
	returnMessages := func() []provider.ChatMessage {
		if stopped {
			boundary := provider.NewTextMessage("user", rootprompt.TurnStoppedBoundary())
			boundary.Origin, boundary.Visibility = provider.OriginTurnStopped, provider.VisibilityContextOnly
			boundary.InternalID = stopID
			run.append(boundary)
			stopped = false
		}
		return run.archiveMessages()
	}
	cancelled := func() []provider.ChatMessage {
		stopped = true
		emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
		return returnMessages()
	}
	fail := func(err error, kind RecoveryFailureKind) []provider.ChatMessage {
		if kind != "" {
			a.setRunFailure(err, rootprompt.RecoveryInterrupted, kind)
		}
		a.emitError(emit, err)
		return returnMessages()
	}
	defer func() {
		for {
			runtime, ok := run.nextInput()
			if !ok {
				return
			}
			if runtime.Release != nil {
				runtime.Release("attempt ended before context admission")
			}
		}
	}()
	// drain admits the input that waits, up to a message that needs a prompt
	// of its own. It reports how much of the input needs an answer.
	drain := func() (int, error) {
		if a.FlushRuntimeMessages != nil {
			if err := a.FlushRuntimeMessages(ctx); err != nil {
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				return 0, fmt.Errorf("flush runtime inbox: %w", err)
			}
		}
		count := 0
		for {
			runtime, ok := run.nextInput()
			if !ok && runtimeCh != nil {
				select {
				case received, open := <-runtimeCh:
					if !open {
						runtimeCh = nil
						continue
					}
					runtime, ok = received, true
				default:
				}
			}
			if !ok {
				return count, nil
			}
			alone := run.standsAlone(runtime)
			if alone && count > 0 {
				run.returnInput(runtime)
				return count, nil
			}
			if err := run.admit(ctx, runtime); err != nil {
				return count, err
			}
			if !runtime.passive {
				count++
			}
			if alone {
				if run.waiting() {
					run.signal()
				}
				return count, nil
			}
		}
	}
	if !start.prepared {
		if update := a.pendingGuidanceUpdate; update != "" {
			a.pendingGuidanceUpdate = ""
			run.append(runtimeContextMessage(rootprompt.GuidanceProjectionUpdate(update)))
		}
		if a.WorkDir != "" || a.AsyncMgr != nil || a.SubAgentMgr != nil || a.ContinuationContext != nil {
			continuity, err := a.continuityMessage(ctx, false)
			if err != nil {
				return fail(err, RecoveryFailureStorage)
			}
			run.append(continuity)
		}
	}
	shown := start.shownText
	warnedRecall := false
	lastText := ""
	// drained reports that the end of the last turn took the input of this
	// one. What came later stays for this turn or the next.
	drained := false
	for {
		if ctx.Err() != nil {
			return cancelled()
		}
		if !drained {
			if _, err := drain(); err != nil {
				return fail(err, "")
			}
		}
		if err := a.prepareExternalTurn(runCtx, run, emit, &warnedRecall); err != nil {
			return fail(err, RecoveryFailureStorage)
		}
		if err := run.saveFailure(); err != nil {
			return fail(err, RecoveryFailureStorage)
		}
		if ctx.Err() != nil {
			return cancelled()
		}
		turn := &ExternalTurn{
			Agent: a, SessionID: sessionID, Messages: run.messages(), SystemPrompt: systemPrompt,
			run: run, basePrompt: systemPrompt, boundary: make(chan struct{}, 1),
			requestID: externalRequestID(), started: time.Now(),
		}
		turn.emit = func(event AgentEvent) {
			if event.Type == "done" || event.Type == "error" {
				return
			}
			emit(event)
		}
		emit(AgentEvent{Type: "phase", Data: map[string]any{"name": "waiting"}})
		turnCtx, cancelTurn := context.WithCancel(ctx)
		runtimeDone := make(chan struct{})
		input := runtimeCh
		inputClosed := false
		go func() {
			defer close(runtimeDone)
			for input != nil {
				select {
				case runtime, ok := <-input:
					if !ok {
						inputClosed = true
						return
					}
					run.queue(runtime)
				case <-turnCtx.Done():
					return
				}
			}
		}()
		stop, err := a.externalRunner().RunTurn(turnCtx, turn)
		cancelTurn()
		<-runtimeDone
		if inputClosed {
			runtimeCh = nil
		}
		turn.end()
		saveErr := run.saveFailure()
		// After a failure the agent may not hold the prompt; the next attempt
		// gives it again with what the failed turn showed.
		if held := run.messages(); turn.Recorded != nil && len(held) > 0 && saveErr == nil && (err == nil || ctx.Err() != nil || stop == ExternalCancelled) {
			if err := turn.Recorded(held[len(held)-1].InternalID); err != nil {
				emit(AgentEvent{Type: "agent_session_link_unsaved", Data: map[string]any{"reason": err.Error()}})
			}
		}
		if turn.shownText {
			shown = true
		}
		if text := turn.finalText(); text != "" || turn.wrote {
			lastText = text
		}
		run.mu.Lock()
		inputErr := run.inputErr
		run.mu.Unlock()
		switch {
		case saveErr != nil:
			return fail(saveErr, RecoveryFailureStorage)
		case ctx.Err() != nil || stop == ExternalCancelled:
			return cancelled()
		case inputErr != nil:
			return fail(inputErr, "")
		case err != nil:
			kind := RecoveryFailureTransport
			if external, ok := errors.AsType[*ExternalError](err); ok && external.Kind != "" {
				kind = external.Kind
			}
			return fail(err, kind)
		}
		// Run an advertised command only after the prompt and all its tools
		// have settled. It must not steer or cancel the prompt that requested it.
		if a.CompactionRequest != nil && turn.Compactor.Run != nil {
			if id := a.CompactionRequest(); id != "" {
				data := a.compactionEventData(id, "requested", checkpointRole(a.Depth), 0, 0, 0, 0, 0)
				data["writer"] = "agent_program"
				emit(AgentEvent{Type: "context_compaction_started", Data: data})
				result := maps.Clone(data)
				kind := "context_compacted"
				if err := turn.Compactor.Run(ctx); err != nil {
					kind = "context_compaction_failed"
					result["error"] = err.Error()
					if ctx.Err() != nil {
						kind = "context_compaction_cancelled"
					}
				}
				emit(AgentEvent{Type: kind, Data: result})
				if a.FinishCompactionRequest != nil {
					a.FinishCompactionRequest(id)
				}
				if ctx.Err() != nil {
					return cancelled()
				}
			}
		}
		switch stop {
		case ExternalMaxTokens:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "length"}})
			return returnMessages()
		case ExternalRefusal:
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "content_filter"}})
			return returnMessages()
		}
		if a.RequestBoundary != nil {
			a.RequestBoundary()
		}
		if a.externalRunner() == nil {
			// The person moved this session to a model. The agent finished
			// its turn; queued input starts the next run on the new route.
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "completed"}})
			return returnMessages()
		}
		// Input that arrived while the agent worked starts another prompt,
		// as steering starts another model request in a native run.
		if queued, err := drain(); err != nil {
			return fail(err, "")
		} else if queued > 0 {
			drained = true
			continue
		}
		if a.Depth > 0 && !a.reportPublished {
			if published := a.publishExternalReport(ctx, lastText, emit, blockResolveCh, run.append); !published {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": lastText, "reason": "missing_final_report"}})
				return returnMessages()
			}
		}
		if a.SealRuntimeMessages != nil {
			if err := a.SealRuntimeMessages(ctx); err != nil {
				return fail(err, RecoveryFailureStorage)
			}
			queued, err := drain()
			if err != nil {
				return fail(err, "")
			}
			if queued > 0 {
				if a.ResumeRuntimeMessages != nil {
					a.ResumeRuntimeMessages()
				}
				drained = true
				continue
			}
		}
		content := lastText
		if content == "" && !shown {
			content = "Done."
		}
		emit(AgentEvent{Type: "done", Data: map[string]any{"content": content, "reason": "completed"}})
		return returnMessages()
	}
}

// prepareExternalTurn gives the context what each request of a native run
// gets before it goes out: saved memories for the task, messages of other
// agents, facts of Crude and the tools that the agent may use now.
func (a *Agent) prepareExternalTurn(ctx context.Context, run *externalRun, emit func(AgentEvent), warnedRecall *bool) error {
	if a.RecallMemories != nil {
		messages := run.messages()
		if recall := a.RecallMemories(ctx, messages); recall != nil {
			if notice, settled := a.settleRecall(ctx, recall, emit, warnedRecall); notice != nil {
				run.append(*notice)
			} else if !settled {
				// The agent starts at once. The memories reach it at its next
				// step that takes input, or with the next prompt.
				run.recalls.Go(func() {
					defer recall.discard()
					<-recall.done
					if notice, _ := a.settleRecall(ctx, recall, emit, new(bool)); notice != nil {
						run.queue(RuntimeMessage{Message: *notice, passive: true})
					}
				})
			}
		}
	}
	if a.PrepareRuntimeNotices != nil {
		if notices := a.PrepareRuntimeNotices(run.messages()); len(notices) > 0 {
			if a.CommitRuntimeNotices != nil {
				if err := a.CommitRuntimeNotices(append(run.messages(), notices...)); err != nil {
					return fmt.Errorf("runtime notice context admission failed: %w", err)
				}
			}
			run.append(notices...)
			if a.RuntimeNoticesAccepted != nil && run.saveFailure() == nil {
				a.RuntimeNoticesAccepted()
			}
		}
	}
	if a.PrepareStep != nil {
		defs, notices := a.PrepareStep()
		a.FilteredTools = defs
		run.append(notices...)
	}
	run.setTools(a.FilteredTools)
	return nil
}

// publishExternalReport publishes the agent's last answer as the final report
// of a child run. An agent program does not know Crude's report tool, so the
// turn loop calls it for the agent, through the ordinary tool path.
func (a *Agent) publishExternalReport(
	ctx context.Context,
	answer string,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
	appendWire func(...provider.ChatMessage),
) bool {
	if a.ToolFn == nil {
		return false
	}
	body := strings.TrimSpace(answer)
	if body == "" {
		body = "The agent ended its work without a written answer."
	}
	summary := body
	if line, _, ok := strings.Cut(summary, "\n"); ok {
		summary = line
	}
	if runes := []rune(summary); len(runes) > 200 {
		summary = string(runes[:199]) + "…"
	}
	args := map[string]any{"kind": "final", "summary": summary, "body": body}
	if a.ParentID != "" {
		args["recipient_ids"] = []string{string(a.ParentID)}
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		return false
	}
	call := provider.ToolCall{
		ID: fmt.Sprintf("acp-report-%016x", rand2.Uint64()), Type: "function",
		InternalID: fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64()),
		Function:   provider.FunctionCall{Name: "publish_report", Arguments: string(encoded)},
	}
	announce := provider.NewTextMessage("assistant", "")
	announce.Origin = provider.OriginAssistant
	announce.ToolCalls = []provider.ToolCall{call}
	emit(AgentEvent{Type: "tool_call", Data: map[string]any{
		"internal_id": call.InternalID, "tool_id": call.ID, "name": call.Function.Name, "args": call.Function.Arguments,
	}})
	result := a.executeOneToolCall(ctx, call, emit, blockResolveCh)
	message := provider.NewTextMessage("tool", result.result.Content)
	message.ToolCallID = call.ID
	message.Origin = provider.OriginTool
	message.ToolError = result.toolError
	outcome := result.result.Outcome
	message.ToolOutcome = &outcome
	appendWire(announce, message)
	return a.reportPublished
}
