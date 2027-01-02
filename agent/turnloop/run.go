package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	rand2 "math/rand/v2"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/retry"
	"crude/types/accounting"
	"crude/types/attachment"
	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/setting"
	"crude/types/toolresult"
)

type RuntimeMessage struct {
	Message provider.ChatMessage
	// Prepare returns immutable, hidden enrichment. An error never permits the
	// original to be sent without that data; Admit may still preserve the input.
	Prepare func(context.Context, []provider.ChatMessage) ([]provider.ChatMessage, error)
	Admit   func([]provider.ChatMessage) error
	Release func(string)
	// passive is a fact for the context that needs no answer by itself.
	passive bool
}

func (runtime RuntimeMessage) staged(ctx context.Context, current []provider.ChatMessage) ([]provider.ChatMessage, error) {
	if runtime.Prepare != nil && runtime.Admit == nil {
		return nil, errors.New("runtime input preparation has no durable admission owner")
	}
	messages := []provider.ChatMessage{runtime.Message}
	var err error
	if runtime.Prepare != nil {
		var enrichment []provider.ChatMessage
		enrichment, err = runtime.Prepare(ctx, current)
		messages = append(messages, enrichment...)
	}
	seen := make(map[string]bool, len(current)+len(messages))
	for _, message := range current {
		if message.InternalID != "" {
			seen[message.InternalID] = true
		}
	}
	delta := messages[:0]
	for _, message := range messages {
		if message.InternalID != "" && seen[message.InternalID] {
			continue
		}
		delta = append(delta, message)
		if message.InternalID != "" {
			seen[message.InternalID] = true
		}
	}
	return delta, err
}

func (a *Agent) Run(
	ctx context.Context,
	sessionMessages []provider.ChatMessage,
	systemPrompt string,
	emit func(AgentEvent),
	blockResolveCh <-chan conversation.BlockResponse,
	sessionID string,
	runtimeCh <-chan RuntimeMessage,
) []provider.ChatMessage {
	if ctx == nil {
		ctx = context.Background()
	}
	if emit == nil {
		emit = func(AgentEvent) {}
	}
	l := a.logger
	a.runSessionID = sessionID
	defer func() { a.runSessionID = "" }()
	a.runFailure = nil
	a.runFailureKind = ""
	a.runRecoveryKind = ""
	a.checkpointRoute = &checkpointRoute{}
	defer func() { a.checkpointRoute = nil }()
	a.lastActiveContext = append([]provider.ChatMessage(nil), sessionMessages...)
	a.lastArchive = append([]provider.ChatMessage(nil), a.ContextArchive...)
	if a.ContextArchive == nil && a.ReviewArchive == nil {
		a.lastArchive = append([]provider.ChatMessage(nil), sessionMessages...)
	}
	if ctx.Err() != nil && runtimeCh != nil {
		for {
			select {
			case runtime, ok := <-runtimeCh:
				if !ok {
					runtimeCh = nil
					continue
				}
				staged, prepareErr := runtime.staged(ctx, sessionMessages)
				prospective := append(append([]provider.ChatMessage(nil), sessionMessages...), staged...)
				if runtime.Admit != nil {
					if err := runtime.Admit(prospective); err != nil {
						if runtime.Release != nil {
							runtime.Release("context admission failed")
						}
						continue
					}
				}
				sessionMessages = append(sessionMessages, staged...)
				a.lastActiveContext = append([]provider.ChatMessage(nil), sessionMessages...)
				a.lastArchive = append(a.lastArchive, staged...)
				if prepareErr != nil && runtime.Release != nil {
					runtime.Release("human steering preparation failed")
				}
			default:
				return append([]provider.ChatMessage(nil), a.lastArchive...)
			}
		}
	}
	if !a.preserveReportState {
		a.reportPublished = false
	}
	var emitActive atomic.Bool
	emitActive.Store(true)
	origEmit := emit
	stopID := fmt.Sprintf("turn-stopped:%016x", rand2.Uint64())
	stopped := false
	var emitMu sync.Mutex
	defer func() {
		emitMu.Lock()
		emitActive.Store(false)
		emitMu.Unlock()
	}()
	emit = func(evt AgentEvent) {
		if !emitActive.Load() {
			return
		}
		emitMu.Lock()
		defer emitMu.Unlock()
		if !emitActive.Load() {
			return
		}
		if evt.Type == "done" || evt.Type == "error" {
			if data, ok := evt.Data.(map[string]any); ok && data["reason"] == "cancelled" {
				data["internal_id"] = stopID
				stopped = true
			}
			emitActive.Store(false)
		}
		origEmit(evt)
	}
	if a.Provider == nil {
		a.setRunFailure(fmt.Errorf("agent provider is nil"), rootprompt.RecoveryInterrupted, RecoveryFailureConfiguration)
		a.emitError(emit, fmt.Errorf("agent provider is nil"))
		return a.ArchiveContext()
	}
	if a.externalRunner() != nil {
		return a.runExternal(ctx, externalStart{
			messages: sessionMessages, systemPrompt: systemPrompt,
			runtime: runtimeCh, stopID: stopID,
		}, emit, blockResolveCh, sessionID)
	}
	var guidanceErr error
	systemPrompt, guidanceErr = a.loadProjectGuidance(ctx, systemPrompt)
	if guidanceErr != nil {
		a.setRunFailure(guidanceErr, rootprompt.RecoveryInterrupted, RecoveryFailureGuidance)
		a.emitError(emit, fmt.Errorf("cannot start project work before reading complete guidance: %w", guidanceErr))
		return a.ArchiveContext()
	}
	a.guidance.warnOnce(emit)

	a.configureModelTools()
	allTools := toolDefsToProviderDefs(a.FilteredTools)
	if a.FilteredTools == nil {
		allTools = allToolDefs()
	}

	l.Debug("AGENT", "run_enter", "msgs", len(sessionMessages), "tools", len(allTools), "session_id", sessionID)

	// shownText records assistant text the user already saw in this run, so
	// an empty final response does not add a placeholder answer.
	shownText := false
	msgs := []provider.ChatMessage{
		{Role: "system", Content: provider.TextContent(systemPrompt), CacheControl: &provider.CacheControl{Type: "ephemeral"}},
	}
	systemHash := sha256.Sum256([]byte(systemPrompt))
	l.Debug("CACHE", "prefix", "position", 0, "len", len(systemPrompt), "sha256", fmt.Sprintf("%x", systemHash[:8]), "protocol", a.Provider.ProtocolID())
	msgs = append(msgs, sessionMessages...)
	frozen := []provider.ChatMessage{msgs[0]}
	frozen = append(frozen, a.FrozenPrefix...)
	prefix, prefixErr := newPrefixVerifier(frozen)
	if prefixErr != nil {
		a.setRunFailure(prefixErr, rootprompt.RecoveryInterrupted, RecoveryFailureUnknown)
		a.emitError(emit, fmt.Errorf("initialize context prefix verifier: %w", prefixErr))
		return append([]provider.ChatMessage(nil), msgs...)
	}
	archiveMsgs := []provider.ChatMessage{msgs[0]}
	if a.ContextArchive != nil {
		archiveMsgs = append(archiveMsgs, a.ContextArchive...)
	} else if a.ReviewArchive == nil {
		archiveMsgs = append(archiveMsgs, sessionMessages...)
	}
	var checkpointErr error
	appendWire := func(messages ...provider.ChatMessage) {
		for i := range messages {
			if messages[i].InternalID == "" {
				messages[i].InternalID = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
			}
		}
		msgs = append(msgs, messages...)
		archiveMsgs = append(archiveMsgs, messages...)
		a.lastActiveContext = append([]provider.ChatMessage(nil), msgs[1:]...)
		a.lastArchive = append([]provider.ChatMessage(nil), archiveMsgs...)
		if checkpointErr == nil && a.Checkpoint != nil {
			checkpointErr = a.Checkpoint(
				append([]provider.ChatMessage(nil), archiveMsgs...),
				append([]provider.ChatMessage(nil), msgs[1:]...),
			)
		}
	}
	returnMessages := func() []provider.ChatMessage {
		if stopped {
			boundary := provider.NewTextMessage("user", rootprompt.TurnStoppedBoundary())
			boundary.Origin, boundary.Visibility = provider.OriginTurnStopped, provider.VisibilityContextOnly
			boundary.InternalID = stopID
			appendWire(boundary)
			stopped = false
		}
		a.lastActiveContext = append([]provider.ChatMessage(nil), msgs[1:]...)
		a.lastArchive = append([]provider.ChatMessage(nil), archiveMsgs...)
		return append([]provider.ChatMessage(nil), archiveMsgs...)
	}
	if update := a.pendingGuidanceUpdate; update != "" {
		// Guidance changed since this context's epoch began. The system prompt
		// keeps the epoch's text, so the provider cache stays valid, and the
		// current guidance arrives as runtime context, as mid-run changes do.
		a.pendingGuidanceUpdate = ""
		guidance := provider.NewTextMessage("user", rootprompt.GuidanceProjectionUpdate(update))
		guidance.Origin, guidance.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
		appendWire(guidance)
	}
	if a.WorkDir != "" || a.AsyncMgr != nil || a.SubAgentMgr != nil || a.ContinuationContext != nil {
		continuity, err := a.continuityMessage(ctx, false)
		if err != nil {
			a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			a.emitError(emit, err)
			return returnMessages()
		}
		appendWire(continuity)
	}

	var warnedRecall bool
	var recall *MemoryRecall
	defer func() { recall.discard() }()
	var steps []StepRecord
	var totalPromptTokens, totalCompletionTokens int
	var lastPromptTokens int
	contextUsage := a.contextBaseline

	ctxWindow := a.Provider.ContextWindow(a.Model)
	l.Debug("CTX", "window", "model", a.Model, "ctx_window", ctxWindow, "compaction_percent", a.ContextCompactionPercent, "compaction_adaptive", a.ContextCompactionPercent == 0)

	stopConditions := []stopCondition{
		func(steps []StepRecord) bool {
			return hasRepeatedToolCalls(steps, loopDetectWindow, loopDetectRepeats)
		},
	}

	runtimeInput := runtimeCh
	continuations := 0
	finalReportReminders := 0
	interruptionRecoveries := 0
	overflowRecoveries := 0
	continuationWarningSent := false
	mediaNotices := make(map[string]bool)
	reportMedia := func(reason string) {
		if !mediaNotices[reason] {
			mediaNotices[reason] = true
			emit(AgentEvent{Type: "attachment_excluded", Data: map[string]any{"reason": reason}})
		}
	}
	var codexVideo provider.CodexVideo
	overflowPressure := false
	var switchRoute string
	var switchChoice setting.ModelSwitchMode
	postCompaction := 0
	slot := a.Precompaction
	if slot == nil {
		slot = NewPrecompactionSlot(ctx, emit)
		defer slot.Close()
	}
	planner := slot.plannerFor(a.PriorCheckpointTokens)
	// A restored meter supersedes the slot's estimate. Without a report,
	// consecutive locally estimated turns still have comparable sizes.
	if contextUsage.inputTokens > 0 {
		planner.previous = contextUsage.inputTokens
	}
	providerName := a.providerDisplayName()

	var bufferedRuntime []RuntimeMessage
	admitRuntime := func(runtime RuntimeMessage) error {
		recall.discard()
		recall = nil
		staged, prepareErr := runtime.staged(ctx, msgs)
		prospective := append(append([]provider.ChatMessage(nil), msgs...), staged...)
		if runtime.Admit != nil {
			if err := runtime.Admit(prospective); err != nil {
				if runtime.Release != nil {
					runtime.Release("context admission failed")
				}
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				return err
			}
		}
		if len(staged) > 0 {
			appendWire(staged...)
		}
		if prepareErr != nil {
			if runtime.Release != nil {
				runtime.Release("human steering preparation failed")
			}
			a.setRunFailure(prepareErr, rootprompt.RecoveryInterrupted, RecoveryFailurePrepareInput)
			return prepareErr
		}
		return nil
	}
	admitBufferedRuntime := func() error {
		for len(bufferedRuntime) > 0 {
			runtime := bufferedRuntime[0]
			bufferedRuntime = bufferedRuntime[1:]
			if err := admitRuntime(runtime); err != nil {
				return err
			}
		}
		return nil
	}
	defer func() {
		for _, runtime := range bufferedRuntime {
			if runtime.Release != nil {
				runtime.Release("attempt ended before context admission")
			}
		}
	}()
	// A manual request belongs to this attempt until settlement, not just
	// until the next step takes it. An early return can enter recovery without
	// ending the turn, so release any unfinished claim on the way out too.
	var requested string
	finishRequest := func() {
		if requested != "" && a.FinishCompactionRequest != nil {
			a.FinishCompactionRequest(requested)
		}
		requested = ""
	}
	defer finishRequest()
	// A storage or cancellation boundary can interrupt a mixed response before
	// all tool effects settle. Never leave its announced checkpoint active.
	var abandonThreshold func()
	defer func() {
		if abandonThreshold != nil {
			abandonThreshold()
		}
	}()
steps:
	for step := 0; ; step++ {
		if ctx.Err() != nil {
			_ = admitBufferedRuntime()
			l.Warn("CANCEL", "context_cancelled", "step", step, "reason", ctx.Err().Error())
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
			return returnMessages()
		}
		if checkpointErr != nil {
			a.setRunFailure(checkpointErr, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			a.emitError(emit, fmt.Errorf("persist safe run checkpoint: %w", checkpointErr))
			return returnMessages()
		}

		if previous := combinedCompactionKey(a.Provider, a.Model); a.RequestBoundary != nil && a.RequestBoundary() {
			if combinedCompactionKey(a.Provider, a.Model) != previous {
				// Another route measures, caches and prices differently: the
				// old route's occupancy, cache share and spend do not carry.
				switchRoute, switchChoice = "", ""
				contextUsage.reset()
				a.servingCacheRatio = 0
				planner.routeChanged()
			}
			providerName = a.providerDisplayName()
			l.Info("AGENT", "connection_changed", "step", step, "model", a.Model, "provider", providerName, "effort", a.Provider.ThinkingEffort())
			if a.externalRunner() != nil {
				// The person moved this run to an agent program. It goes on
				// from the same context, as the next request would.
				if err := admitBufferedRuntime(); err != nil {
					a.emitError(emit, err)
					return returnMessages()
				}
				return a.runExternal(ctx, externalStart{
					messages:     append([]provider.ChatMessage(nil), msgs[1:]...),
					archive:      append([]provider.ChatMessage(nil), archiveMsgs...),
					systemPrompt: systemPrompt, runtime: runtimeInput, stopID: stopID,
					shownText: shownText, prepared: true,
				}, emit, blockResolveCh, sessionID)
			}
		}
		drainRuntime := func() (int, error) {
			if a.FlushRuntimeMessages != nil {
				if err := a.FlushRuntimeMessages(ctx); err != nil {
					a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
					return 0, fmt.Errorf("flush runtime inbox: %w", err)
				}
			}
			consumed := 0
			admit := func(runtime RuntimeMessage) error {
				if err := admitRuntime(runtime); err != nil {
					l.Warn("RUNTIME", "message_admission_failed", "step", step, "error", err.Error())
					return err
				}
				l.Info("RUNTIME", "human_steering_admitted", "step", step, "message_id", runtime.Message.InternalID)
				consumed++
				return nil
			}
			for len(bufferedRuntime) > 0 {
				runtime := bufferedRuntime[0]
				bufferedRuntime = bufferedRuntime[1:]
				if err := admit(runtime); err != nil {
					return consumed, err
				}
			}
			for {
				select {
				case runtime, ok := <-runtimeInput:
					if !ok {
						runtimeInput = nil
						return consumed, nil
					}
					if err := admit(runtime); err != nil {
						return consumed, err
					}
				default:
					return consumed, nil
				}
			}
		}
		_, err := drainRuntime()
		if err != nil {
			a.emitError(emit, err)
			return returnMessages()
		}
		if a.RefreshConversation != nil {
			current, refreshErr := a.RefreshConversation(msgs[1:])
			if refreshErr != nil {
				a.setRunFailure(refreshErr, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				a.emitError(emit, fmt.Errorf("read committed conversation: %w", refreshErr))
				return returnMessages()
			}
			if len(current) != len(msgs)-1 {
				msgs = append(msgs[:1], current...)
				a.lastActiveContext = append([]provider.ChatMessage(nil), current...)
			}
		}
		if recall == nil && a.RecallMemories != nil {
			recall = a.RecallMemories(ctx, msgs[1:])
		}
		if recall != nil {
			if notice, settled := a.settleRecall(ctx, recall, emit, &warnedRecall); settled {
				recall = nil
				if notice != nil {
					appendWire(*notice)
				}
			}
		}
		var runtimeNoticeIDs []string
		var runtimeNotices []provider.ChatMessage
		if a.PrepareRuntimeNotices != nil {
			runtimeNotices = a.PrepareRuntimeNotices(msgs[1:])
		}
		runtimeNoticesAccepted := false
		if len(runtimeNotices) > 0 && a.CommitRuntimeNotices != nil {
			// Admission owns these facts and receipts. Never checkpoint a reserved
			// notice first and then remove that committed message if admission fails.
			prospective := append(append([]provider.ChatMessage(nil), msgs...), runtimeNotices...)
			if err := a.CommitRuntimeNotices(prospective); err != nil {
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
				a.emitError(emit, fmt.Errorf("runtime notice context admission failed: %w", err))
				return returnMessages()
			}
			runtimeNoticesAccepted = true
		}
		if len(runtimeNotices) > 0 {
			appendWire(runtimeNotices...)
		}
		for _, notice := range runtimeNotices {
			runtimeNoticeIDs = append(runtimeNoticeIDs, notice.InternalID)
		}
		if len(runtimeNotices) > 0 && a.Checkpoint != nil && checkpointErr == nil {
			runtimeNoticesAccepted = true
		}
		if runtimeNoticesAccepted && a.RuntimeNoticesAccepted != nil {
			a.RuntimeNoticesAccepted()
		}
		// Admit runtime deliveries before sampling request tools. A completed
		// capability job must not be announced alongside the tool catalog from
		// before its activation. Later deliveries belong to the next boundary.
		if a.PrepareStep != nil {
			var notices []provider.ChatMessage
			a.FilteredTools, notices = a.PrepareStep()
			a.configureModelTools()
			allTools = toolDefsToProviderDefs(a.FilteredTools)
			for _, notice := range notices {
				appendWire(notice)
			}
		}
		if a.Depth > 0 && !a.reportPublished && findToolDef("publish_report", a.FilteredTools) == nil {
			err := fmt.Errorf("required child report tool publish_report is unavailable; repair the effective tool configuration")
			a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureConfiguration)
			a.emitError(emit, err)
			return returnMessages()
		}

		if checkpointErr != nil {
			a.setRunFailure(checkpointErr, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			a.emitError(emit, fmt.Errorf("persist admitted runtime boundary: %w", checkpointErr))
			return returnMessages()
		}
		clearUnsentRuntimeNotices := func() {
			if runtimeNoticesAccepted || len(runtimeNoticeIDs) == 0 {
				return
			}
			msgs = removeMessagesByInternalID(msgs, runtimeNoticeIDs)
			archiveMsgs = removeMessagesByInternalID(archiveMsgs, runtimeNoticeIDs)
		}
		if a.LiveSettings != nil && a.applyLiveSettings(a.LiveSettings()) {
			// An extraction or retry delay computed under a different user policy
			// cannot govern the next request. No provider prefix is changed here.
			if job := slot.current(); job != nil {
				slot.discard(job)
			}
			planner.clearDeferral()
			compactionModel := ""
			if a.CompactionProvider != nil {
				compactionModel = a.CompactionProvider.Model
			}
			l.Info("CTX", "live_settings_changed", "step", step, "compaction_percent", a.ContextCompactionPercent,
				"retention_tokens", a.CompactionRetentionTokens, "max_output", a.MaxOutputTokens, "compaction_model", compactionModel)
		}
		if err := prefix.check(msgs); err != nil {
			clearUnsentRuntimeNotices()
			a.setRunFailure(err, rootprompt.RecoveryUncertain, RecoveryFailureUnknown)
			a.emitError(emit, fmt.Errorf("refusing mutated context before provider request: %w", err))
			return returnMessages()
		}
		var requestID string
		var requestRate provider.RequestRate
		var requestMsgs []provider.ChatMessage
		var requestProjection int
		var completion completionResult
		var turnReceived, boundarySent, restartUpload bool
		var finishBoundary func() bool
		requestEmit := func(event AgentEvent) {
			if data, ok := event.Data.(map[string]any); ok && strings.HasPrefix(event.Type, "tool_") && data["request_id"] == nil {
				data["request_id"] = requestID
			}
			emit(event)
		}
		sendStep := func(sendCtx context.Context, boundary provider.ClientOption) (completionResult, error) {
			// A local turn counter is not a durable request identity: it can restart
			// after resume or agent recreation. Revisions reuse this ID; new calls do not.
			requestID = fmt.Sprintf("%016x%016x", rand2.Uint64(), rand2.Uint64())
			requestRate = a.Provider.DispatchRate(a.Model)
			emit(AgentEvent{Type: "phase", Data: map[string]any{
				"name": "preparing", "progress": 0, "provider": providerName,
				"request_id": requestID, "turn_generation": a.TurnGeneration,
			}})

			requestMsgs = msgs
			requestProjection = contextUsage.projected(requestMsgs, allTools, a.Model)
			// A keep-context or automatic-off request skips evaluation. Its
			// provider correction still belongs to this exact projection.
			planner.previous = requestProjection

			prevPreviewKeys := make(map[string]string)
			requestCtx, cancelRequest := context.WithCancelCause(sendCtx)
			uploadController := newRuntimeUploadController(cancelRequest)
			// A paid threshold request cannot restart for steering. Queue the
			// input for admission after this exact request instead.
			if boundary != nil {
				uploadController.cancel = nil
			}
			// A threshold request has its own checkpoint/replay policy.
			var routeWake <-chan struct{}
			if boundary == nil {
				routeWake = a.RetryRouteChanged
			}
			watchRuntime := runtimeInput != nil
			watchStop := make(chan struct{})
			watchDone := make(chan bool, 1)
			if watchRuntime {
				input := runtimeInput
				go func() {
					inputClosed := false
					defer func() { watchDone <- inputClosed }()
					for {
						select {
						case <-watchStop:
							return
						case runtime, ok := <-input:
							if !ok {
								inputClosed = true
								return
							}
							uploadController.Queue(runtime)
						}
					}
				}()
			}
			// Upload notifications may arrive on a transport goroutine after the
			// first streamed output. They must not resurrect a provider-wait row.
			beginOutput := uploadController.OutputStarted
			toolDelta := a.makeStreamingDeltaCallback(requestEmit, prevPreviewKeys)
			var textObserved, thoughtObserved bool

			var videoApp *provider.CodexVideo
			if a.canOfferCodexVideo(blockResolveCh) {
				videoApp = &codexVideo
			}
			completion, err := a.completeStreamWithOptions(requestCtx, requestMsgs, allTools,
				func(token string) {
					beginOutput()
					event := AgentEvent{Type: "stream_token", Data: token}
					if !textObserved && strings.TrimSpace(token) != "" {
						event.ResponseMessageID = requestID
						textObserved = true
					}
					emit(event)
				},
				func(text reasoning.Delta) {
					beginOutput()
					event := AgentEvent{Type: "thinking", Data: text}
					if !thoughtObserved && text.Kind != reasoning.Encrypted && strings.TrimSpace(text.Text) != "" {
						event.ResponseMessageID = requestID
						thoughtObserved = true
					}
					emit(event)
				},
				func(internalID, id, name string) {
					beginOutput()
					requestEmit(AgentEvent{Type: "tool_call_streaming", Data: map[string]any{
						"internal_id": internalID,
						"tool_id":     id,
						"name":        name,
						"preview":     tools.FormatPreview(name, ExtractPreview(id, name, "", a.logger).Params),
					}})
				},
				func(internalID, id, name, args string) { beginOutput(); toolDelta(internalID, id, name, args) },
				func(attempt int, backoffSeconds float64, reason string) {
					limit := a.Provider.DialSettings().MaxAttempts
					if a.MaxRetries > 0 {
						limit = a.MaxRetries
					}
					if limit <= 0 {
						limit = provider.DefaultMaxAttempts
					}
					emit(AgentEvent{Type: "retry", Data: map[string]any{
						"attempt": attempt, "backoff": backoffSeconds, "limit": limit, "reason": reason,
						"request_id": requestID, "turn_generation": a.TurnGeneration,
					}})
				},
				func() {
					uploadController.Accepted()
					if err := prefix.accept(requestMsgs); err != nil {
						l.Error("CACHE", "prefix_accept_failed", "error", err.Error())
					}
					if !runtimeNoticesAccepted && len(runtimeNoticeIDs) > 0 && a.RuntimeNoticesAccepted != nil {
						a.RuntimeNoticesAccepted()
						runtimeNoticesAccepted = true
					}
				},
				func(uploaded, total int64) {
					outputStarted, restarting := uploadController.Progress(uploaded, total)
					if outputStarted || restarting {
						return
					}
					percent := 0
					if total > 0 {
						percent = int(uploaded * 100 / total)
					}
					if percent >= 100 {
						emit(AgentEvent{Type: "phase", Data: map[string]any{
							"name": "waiting_provider", "provider": providerName,
							"uploaded_bytes": uploaded, "total_bytes": total,
							"request_id": requestID, "turn_generation": a.TurnGeneration,
						}})
						return
					}
					emit(AgentEvent{Type: "phase", Data: map[string]any{
						"name": "preparing", "progress": percent, "provider": providerName,
						"uploaded_bytes": uploaded, "total_bytes": total,
						"request_id": requestID, "turn_generation": a.TurnGeneration,
					}})
				},
				completionRequestOptions{boundary: boundary, inputTokens: requestProjection, retryInterrupt: a.compactionWake(boundary), retryRouteChanged: routeWake, conversationID: sessionID, codexVideo: videoApp,
					textEnded: func() { emit(AgentEvent{Type: "stream_text_end"}) }},
			)
			if watchRuntime {
				close(watchStop)
				if <-watchDone {
					runtimeInput = nil
				}
			}
			bufferedRuntime = append(bufferedRuntime, uploadController.TakeQueued()...)
			restartUpload = uploadController.RestartRequested() &&
				errors.Is(context.Cause(requestCtx), errRuntimeUploadRestart)
			cancelRequest(nil)
			return completion, err
		}
		ctxWindow = a.Provider.ContextWindow(a.Model)
		// A human /compact accepted during this run is honoured here, before
		// the next request, whatever the automatic policy says.
		if a.CompactionRequest != nil {
			requested = a.CompactionRequest()
		}
		handoff := NeedsHandoff(msgs[1:], a.Provider, a.Model)
		keepContext := false
		if handoff && requested == "" && a.ModelSwitchContext != nil {
			route := combinedCompactionKey(a.Provider, a.Model)
			mode := a.ModelSwitchContext().OrDefault()
			if switchRoute == route {
				mode = switchChoice
			}
			if mode == setting.ModelSwitchAsk {
				choice := a.askModelSwitch(ctx, emit, blockResolveCh)
				clearUnsentRuntimeNotices()
				if ctx.Err() != nil {
					continue steps // settle through the ordinary Stop path
				}
				if choice == setting.ModelSwitchAsk {
					a.setRunFailure(errHandoffPaused, rootprompt.RecoveryInterrupted, RecoveryFailureCompaction)
					a.emitError(emit, errHandoffPaused)
					return returnMessages()
				}
				switchRoute, switchChoice = route, choice
				// Recheck the latest route and runtime input before doing I/O.
				// If the route changed while the question was open, its answer
				// cannot authorize the replacement.
				step--
				continue steps
			}
			keepContext = mode == setting.ModelSwitchKeep
			handoff = !keepContext
		}
		if keepContext {
			if job := slot.current(); job != nil {
				slot.discard(job)
			}
			hardLimit := a.contextInputLimit(ctxWindow)
			if ctxWindow > 0 && contextUsage.projected(msgs, allTools, a.Model) >= hardLimit {
				clearUnsentRuntimeNotices()
				a.setRunFailure(errHandoffContextTooLarge, rootprompt.RecoveryInterrupted, RecoveryFailureCompaction)
				a.emitError(emit, errHandoffContextTooLarge)
				return returnMessages()
			}
		}
		if handoff && (ctxWindow <= 0 || a.CompactionProvider == nil || a.CompactionConfigError != nil) {
			clearUnsentRuntimeNotices()
			cause := errHandoffNeedsErrand
			if ctxWindow <= 0 {
				cause = errHandoffWindowUnknown
			}
			data := compactionEventData(requested, CompactionTriggerHandoff, checkpointRole(a.Depth), 0, 0, 0, 0, ctxWindow)
			data["error"] = cause.Error()
			emit(AgentEvent{Type: "context_compaction_failed", Data: data})
			a.setRunFailure(cause, rootprompt.RecoveryInterrupted, RecoveryFailureCompaction)
			a.emitError(emit, fmt.Errorf("model change paused; original context kept: %w", cause))
			return returnMessages()
		}
		if requested != "" && ctxWindow <= 0 {
			data := compactionEventData(requested, "requested", checkpointRole(a.Depth), 0, 0, 0, 0, ctxWindow)
			data["error"] = "the model's context window is unknown, so its context cannot be compacted"
			emit(AgentEvent{Type: "context_compaction_failed", Data: data})
			finishRequest()
		}
		if !keepContext && (a.ContextCompactionPercent != CompactionOff || requested != "" || handoff) && ctxWindow > 0 {
			activeTokens := contextUsage.projected(msgs, allTools, a.Model)
			hardLimit := a.contextInputLimit(ctxWindow)
			fixed := estimateCanonicalRequest(msgs[:1], allTools, a.Model)
			role := checkpointRole(a.Depth)
			plan := planner.evaluate(a, activeTokens, fixed, hardLimit, ctxWindow, overflowPressure)
			// A failed or insufficient attempt defers the next one while the
			// context still fits: cheap or unstable compaction models never stop
			// a run that can still make requests, and deferred attempts coalesce
			// into one after real growth, also past an explicit percentage. Only
			// capacity overrides a deferral.
			deferred := planner.deferred(msgs, activeTokens) && activeTokens < hardLimit && !overflowPressure
			if deferred && requested == "" {
				plan.swap, plan.force = false, false
			}
			trigger := "automatic"
			if requested != "" {
				plan.force, plan.reason, trigger = true, "requested with /compact", "requested"
			}
			if handoff {
				// A model change compacts the complete source for the new route,
				// whatever the automatic policy and whether or not it shrinks.
				plan.force, plan.reason, trigger = true, "another model wrote this context", CompactionTriggerHandoff
			}
			l.Debug("COMPACT", "plan", "active", activeTokens, "hard_limit", hardLimit, "prepare", plan.prepare, "swap", plan.swap, "force", plan.force,
				"excess", planner.excess, "units", planner.units, "checkpoint", planner.checkpoint, "growth", planner.maxGrowth,
				"meter_input", contextUsage.inputTokens, "meter_messages", contextUsage.requestMessages, "messages", len(msgs))
			postCompaction = fixed + planner.checkpointEstimate()
			checkpointTarget := max(1, hardLimit-planner.maxGrowth)
			if overflowPressure {
				checkpointTarget = max(1, min(hardLimit, activeTokens/2))
			}
			compactionConnection, compactionModel := a.Provider, a.Model
			if a.CompactionProvider != nil {
				compactionConnection, compactionModel = a.CompactionProvider, a.CompactionProvider.Model
			}
			// A connection that refused concurrent requests cannot prepare in
			// the background beside the agent's own requests.
			// Native compaction needs the exact boundary source on the main
			// connection; Errand cannot prepare it ahead. A /compact, or a
			// context the main model does not hold in cache, takes the
			// portable path.
			nativePlanned := a.Provider.NativeCompactionPlanned(a.Model) && (requested == "" || a.ManualFollowsWriter) && !handoff && ProviderCompactionWorthwhile(a.Provider, a.Model, msgs)
			serial := nativePlanned || a.NoPreparation || provider.SerializesWith(compactionConnection, a.Provider)
			deferCompaction := func(at int) bool {
				if overflowPressure || activeTokens >= hardLimit {
					return false
				}
				planner.deferUntil(msgs, at+max(planner.maxGrowth, ctxWindow/50, 1))
				return true
			}
			var decision accounting.CompactionAudit
			// Commit only a summary of the complete source. A changed prefix
			// makes old tool rounds cold even on a previously warm connection.
			adopt := func(outcome compactOutcome, requestID, trigger string) (bool, error) {
				compacted := append([]provider.ChatMessage(nil), outcome.Messages...)
				if len(compacted) > 0 && compacted[len(compacted)-1].Origin == provider.OriginRuntimeContext {
					continuity, err := a.continuityMessage(ctx, true)
					if err != nil {
						return false, err
					}
					compacted[len(compacted)-1] = continuity
				}
				// Guidance admitted during the run lived in messages the
				// checkpoint replaces; the system message carries the current
				// complete guidance instead of the run's initial render.
				system := msgs[0]
				checkpointGuidance := a.guidance.checkpointEpoch()
				if a.CheckpointBasePrompt != nil {
					base := a.CheckpointBasePrompt()
					system.Content = provider.TextContent(base)
					if checkpointGuidance != nil && checkpointGuidance.basePrompt != base {
						rendered, err := a.renderProjectGuidance(ctx, checkpointGuidance.set, base)
						if err != nil {
							return false, err
						}
						checkpointGuidance.basePrompt, checkpointGuidance.rendered = base, rendered
						checkpointGuidance.initialPrompt = base + "\n\n" + rendered
					}
				}
				if checkpointGuidance != nil {
					system.Content = provider.TextContent(checkpointGuidance.initialPrompt)
				}
				next := append([]provider.ChatMessage{system}, compacted...)
				audit := checkpointAudit(decision, system, compacted, allTools, a.Model)
				after := audit.Total()
				// A handoff checkpoint must fit the new route, not shrink a
				// small source: its purpose is the route change.
				if after >= hardLimit || after >= activeTokens && trigger != CompactionTriggerHandoff {
					return false, fmt.Errorf("checkpoint with recent context does not reduce the next request enough (%d -> %d of %d tokens)", activeTokens, after, hardLimit)
				}
				stageCount := len(rootprompt.CompactionStages())
				commitData := compactionEventData(requestID, trigger, role, stageCount, stageCount, activeTokens, after, ctxWindow)
				commitData["account_id"], commitData["provider_id"], commitData["model_id"], commitData["writer"] = outcome.AccountID, outcome.ProviderID, outcome.ModelID, outcome.Writer
				emit(AgentEvent{Type: "context_compaction_committing", Data: maps.Clone(commitData)})
				evidence := auditJSON(audit)
				committedAt := time.Now()
				if a.CommitCompaction != nil {
					if err := a.CommitCompaction(CompactionCommit{
						Audit:    evidence,
						Messages: compacted, Guidance: checkpointGuidance.epoch(a.WorkDir), CommittedAt: committedAt, BeforeTokens: activeTokens, AfterTokens: after,
						ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
						AccountID: outcome.AccountID, ProviderID: outcome.ProviderID, ModelID: outcome.ModelID, Writer: outcome.Writer,
					}); err != nil {
						commitData["error"] = CompactionErrorText(err)
						emit(AgentEvent{Type: "context_compaction_failed", Data: commitData})
						return false, &compactionStorageError{err}
					}
				}
				msgs = next
				a.guidance, systemPrompt = checkpointGuidance, system.ContentString()
				if !runtimeNoticesAccepted && len(runtimeNoticeIDs) > 0 && a.RuntimeNoticesAccepted != nil {
					a.RuntimeNoticesAccepted()
					runtimeNoticesAccepted = true
				}
				overflowPressure = false
				planner.clearDeferral()
				if after+max(planner.maxGrowth, 1) >= planner.retrigger(a, hardLimit, ctxWindow) {
					// The checkpoint cannot absorb one more step below the
					// boundary that asked for it; compacting again next step
					// would reclaim almost nothing, so the next attempt waits.
					planner.deferUntil(msgs, after+max(planner.maxGrowth, ctxWindow/50, 1))
				}
				commitData["committed_at"] = committedAt.UnixNano()
				commitData["audit"] = evidence
				emit(AgentEvent{Type: "context_compacted", Data: commitData})
				contextUsage.reset()
				prefix.reset()
				checkpointTokens := after - audit.SystemTokens - audit.ToolTokens
				planner.learn(a, outcome.SourceTokens, checkpointTokens, after, outcome.Usage, outcome.ModelID == a.Model && outcome.AccountID == a.Provider.AccountID)
				l.Info("COMPACT", trigger, "reason", plan.reason, "active_before", activeTokens, "active_after", after, "operation_id", requestID, "writer", outcome.Writer, "audit", evidence)
				return true, nil
			}
			stopOnCompaction := func(err error) {
				clearUnsentRuntimeNotices()
				if storage, ok := errors.AsType[*compactionStorageError](err); ok {
					a.setRunFailure(storage.err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
					a.emitError(emit, fmt.Errorf("context compaction commit failed; original context kept: %w", storage.err))
					return
				}
				a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureCompaction)
				a.emitError(emit, fmt.Errorf("context compaction failed; original context kept: %w", err))
			}

			job := slot.current()
			mainRoute := combinedCompactionKey(a.Provider, a.Model)
			if job != nil && handoff {
				// Errand prepared this checkpoint from the same source for
				// the previous route. It can serve the new route when it fits:
				// no second extraction of the same history.
				mainRoute = job.mainRoute
			}
			if job != nil && !job.matches(msgs, mainRoute, combinedCompactionKey(compactionConnection, compactionModel)) {
				// The context no longer starts with what the job summarized
				// (another checkpoint or a model switch replaced it).
				slot.discard(job)
				job = nil
			}
			if job != nil && (overflowPressure || requested != "" || nativePlanned) {
				// Manual requests own their operation ID; overflow starts from the exact source.
				slot.discard(job)
				job = nil
			}
			// finishing is the boundary announced while the run waits for the
			// background job; it must settle even when the job is not adopted.
			var finishing map[string]any
			if job != nil && plan.force && !job.ready() {
				finishing = compactionEventData(job.requestID, "background", role, 0, 0, activeTokens, 0, ctxWindow)
				finishing["stage_label"] = "Finishing the checkpoint prepared in the background"
				emit(AgentEvent{Type: "context_compaction_started", Data: finishing})
				if err := job.wait(ctx); err != nil {
					clearUnsentRuntimeNotices()
					emit(AgentEvent{Type: "context_compaction_cancelled", Data: finishing})
					emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
					return returnMessages()
				}
			}
			if job != nil && job.ready() && job.err == nil && !deferred && !plan.swap && !plan.force {
				remaining := 0
				if job.cut < len(msgs) {
					remaining = job.outcome.AfterTokens + max(0, activeTokens-job.sourceTokens)
				}
				if planner.adoptPrepared(a, activeTokens, remaining, postCompaction, hardLimit) {
					plan.swap, plan.reason = true, "a prepared checkpoint now costs less than carrying the older context"
				}
			}
			var prepared *precompactionJob
			if job != nil && job.ready() && (plan.swap || plan.force) {
				slot.discard(job)
				if job.err == nil && handoff && job.outcome.AfterTokens+max(0, activeTokens-job.sourceTokens) >= hardLimit {
					// Sized for the previous route's window; the new route
					// needs a smaller checkpoint of the complete source.
					l.Info("COMPACT", "prepared_checkpoint_too_large_for_new_route", "after", job.outcome.AfterTokens, "hard_limit", hardLimit)
				} else if job.err == nil {
					prepared = job
					if !handoff {
						trigger = "background"
					}
				} else if finishing != nil {
					failed := maps.Clone(finishing)
					failed["deferred"] = true
					failed["error"] = CompactionErrorText(job.err) + "; compacting now"
					emit(AgentEvent{Type: "context_compaction_failed", Data: failed})
				}
				job = nil
			}
			if prepared == nil && job == nil && plan.prepare && !plan.force && !serial && !deferred {
				slot.start(a, msgs, allTools, checkpointTarget, ctxWindow, activeTokens)
			}
			if prepared != nil || plan.force || serial && plan.swap {
				// A threshold request may complete an ordinary round before
				// adoption. Keep the decision separate from its final source.
				decision = accounting.CompactionAudit{
					Reason: plan.reason, ConfiguredPercent: a.ContextCompactionPercent,
					DecisionTokens: activeTokens, InputLimit: hardLimit,
					PeakGrowth: planner.maxGrowth, PeakCorrection: planner.peakCorrection,
				}
				requestID := requested
				if prepared != nil {
					requestID = prepared.requestID
				}
				if requestID == "" {
					requestID = fmt.Sprintf("%016x%016x", rand2.Uint64(), rand2.Uint64())
				}
				compactor := a.backgroundCompactor(ctxWindow, checkpointTarget)
				prepare := func() error {
					if a.PrepareCompaction != nil {
						if err := a.PrepareCompaction(CompactionSource{
							Audit:    auditJSON(decision),
							Messages: append([]provider.ChatMessage(nil), msgs[1:]...), BeforeTokens: activeTokens,
							ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
							AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model,
						}); err != nil {
							if requested != "" {
								// The waiting row already exists, even before extraction starts.
								data := compactionEventData(requestID, trigger, role, 0, 0, activeTokens, 0, ctxWindow)
								data["error"] = CompactionErrorText(err)
								emit(AgentEvent{Type: "context_compaction_failed", Data: data})
							}
							return &compactionStorageError{fmt.Errorf("persist compaction source: %w", err)}
						}
					}
					return nil
				}
				if e := prepare(); e != nil {
					stopOnCompaction(e)
					return returnMessages()
				}
				if !overflowPressure && activeTokens < hardLimit && prepared == nil && !handoff {
					compactor.boundaryTurn = func(callCtx context.Context, option provider.ClientOption) (provider.BoundaryReply, error) {
						boundarySent = true
						completion, err = sendStep(callCtx, option)
						ordinary := completion.Content != "" || len(completion.ToolCalls) > 0 || completion.ReasoningContent != ""
						for _, item := range completion.ProviderItems {
							if item.Type != "compaction" && item.Type != "configuration_update" {
								ordinary = true
							}
						}
						return provider.BoundaryReply{Items: completion.ProviderItems, Ordinary: ordinary, Usage: completion.Usage, CheckpointUsage: completion.checkpointUsage}, err
					}
				}

				source := msgs[1:]
				var outcome compactOutcome
				var compactErr error
				if prepared != nil && prepared.cut == len(msgs) {
					outcome = prepared.outcome
					emit(AgentEvent{Type: "context_compaction_started", Data: compactionEventData(requestID, trigger, role, 0, 0, activeTokens, 0, ctxWindow)})
				} else {
					if prepared != nil {
						// The snapshot covered whole tool rounds. Feed its checkpoint
						// and subsequent complete rounds to the extractor, never to
						// the main model. Use the original msgs for retention/commit.
						source = append([]provider.ChatMessage{prepared.outcome.Messages[0]}, msgs[prepared.cut:]...)
					}
					outcome, compactErr = compactor.compactSource(ctx, msgs, source, allTools, requestID, activeTokens, trigger, emit)
					if prepared != nil {
						outcome.Usage = outcome.Usage.Add(prepared.outcome.Usage)
					}
				}
				atCapacity := overflowPressure || activeTokens >= hardLimit
				sameWriter := provider.SameConnection(a.CompactionProvider, a.Provider)
				var local extractionFailure
				if compactErr != nil && ctx.Err() == nil && atCapacity && !handoff && (compactionModelUnavailable(compactErr) || errors.As(compactErr, &local)) &&
					a.Provider.CompactionMethod() != provider.CompactionProviderOnly && a.CompactionProvider != nil &&
					(!sameWriter || a.CompactionProvider.Model != a.Model && provider.RejectedAccount(compactErr) == nil) {
					// Last resort: the next request cannot be sent and the
					// configured compaction connection is unavailable or could
					// not write a checkpoint within its adapted limits. The
					// agent's own connection writes this one checkpoint.
					l.Warn("COMPACT", "compaction_model_fallback", "error", compactErr.Error())
					outcome, compactErr = a.compactorFor(true, ctxWindow, checkpointTarget).compactSource(ctx, msgs, source, allTools, requestID, activeTokens, trigger, emit)
				}
				// Use the same install, failure and deferral path before or after
				// ordinary work. Never resend an unconfirmed threshold generation
				// merely because its portable fallback also failed.
				settle := func(outcome compactOutcome, compactErr error, mayContinue bool) (adopted, keepRunning bool) {
					defer finishRequest()
					if compactErr == nil {
						adopted, err := adopt(outcome, requestID, trigger)
						if adopted {
							return true, true
						}
						compactErr = err
					}
					var storage *compactionStorageError
					data := compactionEventData(requestID, trigger, role, outcome.StageIndex, outcome.Completed, activeTokens, 0, ctxWindow)
					data["account_id"], data["provider_id"], data["model_id"], data["writer"] = outcome.AccountID, outcome.ProviderID, outcome.ModelID, outcome.Writer
					data["stage_label"], data["retry"], data["error"] = outcome.StageName, outcome.RetryAttempt, CompactionErrorText(compactErr)
					if ctx.Err() != nil {
						clearUnsentRuntimeNotices()
						emit(AgentEvent{Type: "context_compaction_cancelled", Data: data})
						emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
						return false, false
					}
					var native *nativeCheckpointError
					blocked := errors.As(compactErr, &native) && provider.RejectedAccount(native) != nil
					if mayContinue && !blocked && !errors.As(compactErr, &storage) && deferCompaction(activeTokens) {
						data["deferred"] = true
						reason := CompactionErrorText(compactErr) + "\nCrude continued with the full context."
						if trigger != "requested" {
							reason += " Crude will try again when the context grows."
						}
						data["error"] = reason
						emit(AgentEvent{Type: "context_compaction_failed", Data: data})
						l.Warn("COMPACT", "automatic_deferred", "active", activeTokens, "retry_at", planner.deferredUntil, "hard_limit", hardLimit, "error", compactErr.Error())
					} else {
						if !errors.As(compactErr, &storage) {
							emit(AgentEvent{Type: "context_compaction_failed", Data: data})
						}
						stopOnCompaction(compactErr)
						return false, false
					}
					return false, true
				}
				if outcome.turn {
					turnReceived = true
					if outcome.receipt != nil && err == nil {
						// Only a completed ordinary round can enter the replacement. Its
						// assistant output and any actual tool effects are published first.
						abandonThreshold = func() {
							data := compactionEventData(requestID, trigger, role, 0, 0, activeTokens, 0, ctxWindow)
							event := "context_compaction_failed"
							data["error"] = "The turn stopped before the checkpoint was ready."
							if ctx.Err() != nil {
								event = "context_compaction_cancelled"
							}
							emit(AgentEvent{Type: event, Data: data})
						}
						finishBoundary = func() bool {

							activeTokens = contextUsage.projected(msgs, allTools, a.Model)
							if e := prepare(); e != nil {
								stopOnCompaction(e)
								return false
							}
							abandonThreshold = nil
							compactor.boundaryTurn = nil
							compactor.thresholdReceipt = outcome.receipt
							final, e := compactor.compactSource(ctx, msgs, msgs[1:], allTools, requestID, activeTokens, trigger, emit)
							_, keepRunning := settle(final, e, true)
							return keepRunning
						}
					} else {
						data := compactionEventData(requestID, trigger, role, 0, 0, activeTokens, 0, ctxWindow)
						data["deferred"] = deferCompaction(activeTokens)
						data["error"] = "The provider returned a reply instead of a checkpoint. Crude kept the reply."
						emit(AgentEvent{Type: "context_compaction_failed", Data: data})
						finishRequest()
					}
				} else if adopted, keepRunning := settle(outcome, compactErr, !boundarySent && !handoff); !keepRunning {
					return returnMessages()
				} else if adopted {
					continue steps
				}
			}
		}

		if !turnReceived {
			completion, err = sendStep(ctx, nil)
		}
		if ctx.Err() == nil && !completion.hasOutput() && errors.Is(err, provider.ErrRetryWaitInterrupted) {
			// A route change or manual compaction ended a cooldown. No attempt
			// is in flight. Re-enter the normal boundary before sending again.
			clearUnsentRuntimeNotices()
			l.Info("AGENT", "retry_wait_interrupted", "step", step)
			continue
		}
		if restartUpload && ctx.Err() == nil && errors.Is(err, context.Canceled) {
			if !completion.hasOutput() {
				clearUnsentRuntimeNotices()
				queued, drainErr := drainRuntime()
				if drainErr != nil {
					a.emitError(emit, drainErr)
					return returnMessages()
				}
				l.Info("RUNTIME", "restart_upload_for_human_steering", "step", step, "queued", queued,
					"threshold_percent", runtimeUploadRestartPercent)
				continue
			}
			// Output won the narrow race with cancellation. Preserve it as an
			// accepted partial response and continue from that exact prefix;
			// never replay stochastic output merely to coalesce human steering.
			err = &apiCallError{
				Message: "stream interrupted after partial response while coalescing human steering",
				Partial: true,
				Cause:   io.ErrUnexpectedEOF,
			}
		}
		if err != nil {
			if !keepContext && ctx.Err() == nil && !completion.hasOutput() && (provider.IsContextWindowExceeded(err) || errors.Is(err, provider.ErrCheckpointReplayNeedsCompaction)) &&
				a.ContextCompactionPercent != CompactionOff && overflowRecoveries < compactionStageRecoveries {
				overflowRecoveries++
				overflowPressure = true
				clearUnsentRuntimeNotices()
				l.Warn("COMPACT", "provider_context_recovery", "attempt", overflowRecoveries, "error", err.Error())
				continue
			}
			runtimeErr := admitBufferedRuntime()
			clearUnsentRuntimeNotices()
			outcome := accounting.Failed
			if completion.hasOutput() || ctx.Err() != nil {
				outcome = accounting.Interrupted
			}
			if completion.Usage.PromptTokens > 0 || completion.Usage.CompletionTokens > 0 ||
				completion.Usage.PromptTokensCached > 0 || completion.Usage.PromptTokensWritten > 0 {
				turnCost, costKnown, costSource := requestRate.Cost(
					completion.Usage.PromptTokens,
					completion.Usage.CompletionTokens,
					completion.Usage.PromptTokensCached,
					completion.Usage.PromptTokensWritten,
					completion.Usage.ServiceTier,
				)
				emit(AgentEvent{Type: "usage", Data: map[string]any{
					"request_outcome":     string(outcome),
					"prompt":              completion.Usage.PromptTokens,
					"completion":          completion.Usage.CompletionTokens,
					"prompt_cached":       completion.Usage.PromptTokensCached,
					"prompt_written":      completion.Usage.PromptTokensWritten,
					"cache_read_known":    completion.Usage.CacheReadKnown,
					"cache_write_known":   completion.Usage.CacheWriteKnown,
					"reasoning":           completion.Usage.ReasoningTokens,
					"reasoning_known":     completion.Usage.ReasoningKnown,
					"reasoning_in_output": completion.Usage.ReasoningInOutput,
					"context_window":      ctxWindow,
					"cost":                turnCost,
					"cost_known":          costKnown,
					"cost_source":         costSource,
					"model":               a.Model,
					"provider":            a.Provider.ID,
					"account_id":          a.Provider.AccountID,
					"request_id":          requestID,
					"request_kind":        "normal",
					"turn_generation":     a.TurnGeneration,
					"reported_at":         time.Now().UnixNano(),
					"estimated":           false,
					"cost_upper_bound":    a.Provider.ProtocolID() == "ollama" && !completion.Usage.CacheReadKnown,
					"partial_or_retry":    true,
				}})
			}
			if completion.hasOutput() {
				partialMessage := provider.ChatMessage{
					InternalID:        requestID,
					Role:              "assistant",
					Content:           provider.TextContent(completion.Content),
					ReasoningContent:  completion.ReasoningContent,
					Reasoning:         completion.ReasoningContent,
					ReasoningDuration: completion.ReasoningDuration,
					ReasoningDisplay:  completion.ReasoningDisplay,
					ProviderItems:     completion.ProviderItems,
					ReplayScope:       completion.ReplayScope,
					ReplayPrefixHash:  completion.ReplayPrefixHash,
					ReplaySourceModel: completion.ReplaySourceModel,
					ReplayAccount:     completion.ReplayAccount,
				}
				if len(completion.ToolCalls) > 0 {
					// A stalled tool-call frame has no valid replay contract. No tool
					// has executed yet, so preserve only ordinary visible content and
					// let the next request re-evaluate the operation from scratch.
					// The user already read a reply whose text is whole. Keep it, so
					// the model does not send it again and a reopened chat shows it.
					partialMessage.Content = provider.TextContent(a.withShownReplies(completion.Content, completion.ToolCalls))
					partialMessage.ProviderItems = nil
					partialMessage.ToolCalls = nil
				}
				if partialMessage.ContentString() != "" || partialMessage.ReasoningContent != "" || len(partialMessage.ProviderItems) > 0 {
					appendWire(partialMessage)
				}
			}
			var apiErr *apiCallError
			if errors.As(err, &apiErr) && apiErr.IsCancellation() {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
				return returnMessages()
			}
			if runtimeErr != nil {
				a.emitError(emit, runtimeErr)
				return returnMessages()
			}
			if keepContext && ctx.Err() == nil && !completion.hasOutput() && provider.IsContextWindowExceeded(err) {
				a.setRunFailure(errHandoffContextTooLarge, rootprompt.RecoveryInterrupted, RecoveryFailureCompaction)
				a.emitError(emit, errHandoffContextTooLarge)
				return returnMessages()
			}
			if !a.preserveReportState && apiErr != nil && apiErr.Partial && provider.Retryable(err) &&
				ctx.Err() == nil && completion.hasOutput() &&
				interruptionRecoveries < 3 {
				interruptionRecoveries++
				recovery := rootprompt.ContinuePreviousResponse()
				reason := "partial_response"
				if len(completion.ToolCalls) > 0 {
					recovery = rootprompt.RecoverPartialToolCall()
					reason = "partial_tool_call"
					for _, call := range completion.ToolCalls {
						emit(AgentEvent{Type: "tool_result", Data: map[string]any{
							"tool_id": call.ID, "internal_id": call.InternalID,
							"name": call.Function.Name, "error": "true", "interrupted": true,
							"outcome": toolresult.Outcome{State: toolresult.NotRun, CallID: call.InternalID, Summary: "The provider stream stopped before execution."},
							"result":  "Provider stream interrupted before execution; this partial call was discarded and will be re-evaluated.",
						}})
					}
				}
				a.setRunFailure(err, rootprompt.RecoveryKind(reason), RecoveryFailureTransport)
				l.Warn("AGENT", "auto_continue_interrupted_stream", "continuation", interruptionRecoveries, "reason", reason, "error", err.Error())
				delay := retry.Exponential(interruptionRecoveries, time.Second, retry.MaxCooldown)
				emit(AgentEvent{Type: "retry", Data: map[string]any{
					"attempt": interruptionRecoveries, "limit": 4,
					"backoff": delay.Seconds(),
					"reason":  "Connection interrupted; continuing from saved work",
				}})
				continuation := provider.NewTextMessage("user", rootprompt.RuntimeContinuation(reason, recovery))
				continuation.Origin = provider.OriginContinuation
				continuation.Visibility = provider.VisibilityContextOnly
				appendWire(continuation)
				if waitErr := retry.WaitInterruptible(ctx, delay, a.RetryRouteChanged, nil); waitErr != nil && !errors.Is(waitErr, retry.ErrInterrupted) {
					emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
					return returnMessages()
				}
				continue
			}
			kind := rootprompt.RecoveryTransport
			if completion.hasOutput() {
				kind = rootprompt.RecoveryPartialResponse
				if len(completion.ToolCalls) > 0 {
					kind = rootprompt.RecoveryPartialTool
				}
			}
			a.setRunFailure(err, kind)
			if _, ok := errors.AsType[*streamPanicError](err); ok {
				a.setRunFailure(err, rootprompt.RecoveryUncertain, RecoveryFailurePanic)
			}
			a.emitError(emit, err)
			return returnMessages()
		}
		if settled := a.observeReasoningVisibility(&completion); settled != reasoning.Unknown {
			emit(AgentEvent{Type: "reasoning_classified", Data: settled})
		}
		if completion.nativeReplayRecovered {
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": "The provider rejected its saved checkpoint. Crude continued with the portable summary."}})
		}
		if completion.videoOmitted {
			switch {
			case completion.videoDelivery.Unavailable:
				reportMedia("Crude could not send video frames. Check the recording and choose a model that accepts images.")
			case completion.videoDelivery.PreviewOnly:
				reportMedia("Crude sent a preview instead of the full video.")
			case completion.videoDelivery.LocalReads && completion.videoDelivery.Codex == nil:
				reportMedia("Crude can send timed frames from the local video instead of the full recording.")
			}
		}
		if completion.audioOmitted {
			reportMedia("Crude kept the audio but did not send it. Choose a model that accepts audio.")
		}
		if completion.imagesOmitted {
			reportMedia("Crude kept the images but did not send them. Choose a model that accepts images.")
		}
		if completion.pdfOmitted {
			reportMedia("Crude kept the PDF but did not send it. Choose a model that accepts PDFs.")
		}
		if !continuationWarningSent && (completion.ResponseContinuationReason == "response_not_stored" || completion.ResponseContinuationReason == "response_id_missing") {
			continuationWarningSent = true
			emit(AgentEvent{Type: "response_continuation_unavailable", Data: map[string]any{"reason": completion.ResponseContinuationReason}})
		}

		interruptionRecoveries = 0
		overflowRecoveries = 0
		promptTokens := completion.Usage.PromptTokens
		completionTokens := completion.Usage.CompletionTokens
		promptTokensCached := completion.Usage.PromptTokensCached
		promptTokensWritten := completion.Usage.PromptTokensWritten
		contextPromptTokens := completion.LastPromptTokens

		estimated := false
		if promptTokens == 0 && completion.checkpointUsage == nil {
			promptTokens = estimateCanonicalRequest(requestMsgs, allTools, a.Model)
			estimated = true
		}
		if contextPromptTokens == 0 {
			contextPromptTokens = estimateCanonicalRequest(requestMsgs, allTools, a.Model)
			// No provider input measurement to compare with the projection.
			requestProjection = 0
		}
		if completionTokens == 0 {
			completionTokens = provider.EstimateTokens(
				completion.Content+completion.ReasoningContent, a.Model,
			)
			for _, call := range completion.ToolCalls {
				completionTokens += provider.EstimateTokens(
					call.Function.Name+call.Function.Arguments, a.Model,
				)
			}
			estimated = estimated || completionTokens > 0
		}
		totalPromptTokens += promptTokens
		totalCompletionTokens += completionTokens
		lastPromptTokens = contextPromptTokens
		contextUsage.observe(contextPromptTokens, completionTokens, len(requestMsgs), estimateCanonicalRequest(requestMsgs[:1], allTools, a.Model))
		a.checkpointRoute.clear(a.Provider) // A completed serving request proves that the route works again.
		planner.observe(a, completion.Usage, contextPromptTokens, postCompaction)

		turnCost, costKnown, costSource := requestRate.Cost(promptTokens, completionTokens, promptTokensCached, promptTokensWritten, completion.Usage.ServiceTier)
		emit(AgentEvent{Type: "usage", Data: map[string]any{
			"request_outcome":     string(accounting.Succeeded),
			"prompt":              promptTokens,
			"completion":          completionTokens,
			"prompt_cached":       promptTokensCached,
			"prompt_written":      promptTokensWritten,
			"cache_read_known":    completion.Usage.CacheReadKnown,
			"cache_write_known":   completion.Usage.CacheWriteKnown,
			"reasoning":           completion.Usage.ReasoningTokens,
			"reasoning_known":     completion.Usage.ReasoningKnown,
			"reasoning_in_output": completion.Usage.ReasoningInOutput,
			"context_prompt":      contextPromptTokens,
			"context_projected":   requestProjection,
			"context_window":      ctxWindow,
			"cost":                turnCost,
			"cost_known":          costKnown,
			"cost_source":         costSource,
			"model":               a.Model,
			"provider":            a.Provider.ID,
			"account_id":          a.Provider.AccountID,
			"request_id":          requestID,
			"request_kind":        "normal",
			"turn_generation":     a.TurnGeneration,
			"reported_at":         time.Now().UnixNano(),
			"estimated":           estimated,
			"cost_upper_bound":    a.Provider.ProtocolID() == "ollama" && !completion.Usage.CacheReadKnown,
		}})

		accumulatedText := completion.Content
		shownText = shownText || strings.TrimSpace(accumulatedText) != ""
		toolCalls := completion.ToolCalls
		finishReason := completion.FinishReason

		a.logger.Info("LLM", "step_done", "text_len", len(accumulatedText), "tool_calls", len(toolCalls), "finish_reason", finishReason, "cumulative_prompt_tokens", totalPromptTokens, "ctx_window", ctxWindow)

		hasToolCalls := len(toolCalls) > 0
		if hasToolCalls && isTruncatedFinishReason(finishReason) {
			truncatedErr := fmt.Errorf(
				"provider truncated a tool call response (%s); tools were not executed",
				finishReason,
			)
			partialMessage := provider.ChatMessage{
				InternalID:        requestID,
				Role:              "assistant",
				Content:           provider.TextContent(accumulatedText),
				ReasoningDuration: completion.ReasoningDuration,
				ReasoningDisplay:  completion.ReasoningDisplay,
			}
			if partialMessage.ContentString() != "" {
				appendWire(partialMessage)
			}
			for _, call := range toolCalls {
				emit(AgentEvent{Type: "tool_result", Data: map[string]any{
					"tool_id": call.ID, "internal_id": call.InternalID,
					"name": call.Function.Name, "error": "true", "interrupted": true,
					"outcome": toolresult.Outcome{State: toolresult.NotRun, CallID: call.InternalID, Summary: "The provider response ended before execution."},
					"result":  "Provider output ended before execution; this incomplete call was discarded.",
				}})
			}
			a.setRunFailure(truncatedErr, rootprompt.RecoveryPartialTool, RecoveryFailureTruncated)
			a.emitError(emit, truncatedErr)
			return returnMessages()
		}

		assistantMsg := provider.ChatMessage{
			InternalID:        requestID,
			Role:              "assistant",
			Content:           provider.TextContent(accumulatedText),
			ReasoningContent:  completion.ReasoningContent,
			Reasoning:         completion.ReasoningContent,
			ReasoningDuration: completion.ReasoningDuration,
			ReasoningDisplay:  completion.ReasoningDisplay,
			ProviderItems:     completion.ProviderItems,
			ReplayScope:       completion.ReplayScope,
			ReplayPrefixHash:  completion.ReplayPrefixHash,
			ReplaySourceModel: completion.ReplaySourceModel,
			ReplayAccount:     completion.ReplayAccount,
		}
		if hasToolCalls {
			assistantMsg.ToolCalls = toolCalls
		}
		provider.BindResponseReference(&assistantMsg, completion.ResponseReference)
		appendWire(assistantMsg)
		if checkpointErr != nil {
			a.setRunFailure(checkpointErr, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
			a.emitError(emit, fmt.Errorf("persist assistant boundary before tools: %w", checkpointErr))
			return returnMessages()
		}

		if !hasToolCalls {
			if finishBoundary != nil && !finishBoundary() {
				return returnMessages()
			}
			if isAutoContinuableFinishReason(finishReason) && continuations < maxAutoContinuations {
				continuations++
				l.Warn("AGENT", "auto_continue", "finish_reason", finishReason, "continuation", continuations)
				continuation := provider.NewTextMessage("user", rootprompt.RuntimeContinuation("", rootprompt.ContinuePreviousResponse()))
				continuation.Origin = provider.OriginContinuation
				continuation.Visibility = provider.VisibilityContextOnly
				appendWire(continuation)
				continue
			}
			// Human steering can arrive while the terminal completion is in
			// flight. Admit it before emitting done so it becomes the next LLM
			// step instead of being stranded when the turn goroutine shuts down.
			queued, drainErr := drainRuntime()
			if drainErr != nil {
				a.emitError(emit, drainErr)
				return returnMessages()
			}
			if queued > 0 {
				continuations = 0
				continue
			}
			if a.Depth > 0 && !a.reportPublished {
				if finalReportReminders < maxFinalReportReminders {
					finalReportReminders++
					a.logger.Warn("SUBAGENT", "publish_report_reminder", "agent_id", a.AgentID, "depth", a.Depth, "step", step, "attempt", finalReportReminders)
					reminder := provider.NewTextMessage("user", rootprompt.RuntimeReportReminder())
					reminder.Origin = provider.OriginContinuation
					reminder.Visibility = provider.VisibilityContextOnly
					appendWire(reminder)
					continue
				}
				a.logger.Warn("SUBAGENT", "publish_report_contract_failed", "agent_id", a.AgentID, "depth", a.Depth, "step", step)
				emit(AgentEvent{Type: "done", Data: map[string]any{
					"content": accumulatedText,
					"reason":  "missing_final_report",
				}})
				return returnMessages()
			}
			if a.SealRuntimeMessages != nil {
				if err := a.SealRuntimeMessages(ctx); err != nil {
					a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
					a.emitError(emit, err)
					return returnMessages()
				}
				queued, err := drainRuntime()
				if err != nil {
					a.emitError(emit, err)
					return returnMessages()
				}
				if queued > 0 {
					if a.ResumeRuntimeMessages != nil {
						a.ResumeRuntimeMessages()
					}
					continue
				}
			}
			doneReason := "completed"
			if finishReason != "" && finishReason != "stop" && finishReason != "end_turn" {
				doneReason = finishReason
			}
			if accumulatedText != "" {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": accumulatedText, "reason": doneReason}})
			} else if shownText {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": "", "reason": doneReason}})
			} else {
				emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Done.", "reason": doneReason}})
			}
			return returnMessages()
		}
		continuations = 0

		emit(AgentEvent{Type: "phase", Data: map[string]any{"name": "executing"}})

		results := make([]execResult, len(toolCalls))
		resultMessages := make([]provider.ChatMessage, len(toolCalls))
		resultIDs := make([]string, len(toolCalls))
		for i := range resultIDs {
			resultIDs[i] = fmt.Sprintf("msg-%016x%016x", rand2.Uint64(), rand2.Uint64())
		}
		receivedResults := make([]bool, len(toolCalls))
		partialResults := make(map[int]execResult)
		// Executed, deferred and cancelled calls have the same completion
		// boundary. Materialize the immutable result before marking it received:
		// any sibling's next checkpoint may include it immediately.
		acceptResult := func(result execResult) {
			results[result.index] = result
			message := toolResultMessage(result, len(results))
			message.InternalID = resultIDs[result.index]
			resultMessages[result.index] = message
			receivedResults[result.index] = true
			shownText = shownText || result.name == "reply" && !result.toolError
		}
		checkpointResults := func() {
			if a.Checkpoint == nil && a.CheckpointTools == nil {
				return
			}
			partial := make([]provider.ChatMessage, 0, len(results))
			var inFlight []provider.ChatMessage
			for i, done := range receivedResults {
				if done {
					partial = append(partial, resultMessages[i])
				} else if progress, ok := partialResults[i]; ok {
					message := toolResultMessage(progress, len(results))
					message.InternalID = resultIDs[i] + "-interrupted"
					inFlight = append(inFlight, message)
				}
			}
			a.lastArchive = append(append([]provider.ChatMessage(nil), archiveMsgs...), partial...)
			a.lastActiveContext = append(append([]provider.ChatMessage(nil), msgs[1:]...), partial...)
			if checkpointErr == nil {
				if a.CheckpointTools != nil {
					checkpointErr = a.CheckpointTools(a.ArchiveContext(), a.ActiveContext(), inFlight)
				} else {
					checkpointErr = a.Checkpoint(a.ArchiveContext(), a.ActiveContext())
				}
			}
		}
		guidanceChanged := false
		if a.guidance != nil {
			guidanceChanged, guidanceErr = a.guidance.loadPaths(ctx, guidanceCallPaths(toolCalls))
			a.guidance.warnOnce(emit)
		}
		// runIndex maps the calls that execute now to their batch positions.
		runIndex := make([]int, 0, len(toolCalls))
		if guidanceChanged {
			// Only newly accepted rules require reassessment. A missing or
			// unreadable source never prevents the agent from repairing it.
			hint := rootprompt.GuidanceDeferredResult()
			for i, call := range toolCalls {
				if guidanceSafeRead(call) {
					runIndex = append(runIndex, i)
					continue
				}
				deferred := execResult{index: i, result: tools.ToolResult{Content: "This call did not run. Project guidance changed.", AgentHint: hint,
					Outcome: toolresult.Outcome{State: toolresult.NotRun, Summary: "Project instructions changed. The agent will review them."}}, toolError: true}
				acceptResult(a.publishToolResult(call, deferred, requestEmit))
			}
			checkpointResults()
		} else {
			for i := range toolCalls {
				runIndex = append(runIndex, i)
			}
		}
		// Both video call shapes project bytes already attached to this request.
		// Serialize the decoders and checkpoint each result like a tool sibling.
		ordinary := runIndex[:0]
		for _, i := range runIndex {
			call := toolCalls[i]
			native := call.IsVideoRead() && a.Provider.ProtocolID() == "openai-responses"
			if !native && !completion.videoDelivery.Handles(call) {
				ordinary = append(ordinary, i)
				continue
			}
			requestEmit(AgentEvent{Type: "tool_call", Data: map[string]any{"internal_id": call.InternalID, "tool_id": call.ID, "name": call.Function.Name, "args": call.Function.Arguments}})
			started := time.Now()
			result, readErr := a.MediaReadPolicy.ReadVideo(ctx, call, requestMsgs, completion.videoDelivery, func(clip provider.ContentPart) bool {
				return a.confirmCodexVideo(ctx, call, clip, requestEmit, blockResolveCh)
			})
			if readErr != nil {
				result = tools.ToolResult{Content: readErr.Error()}
			}
			acceptResult(a.publishToolResult(call, execResult{index: i, result: result, toolError: readErr != nil, duration: time.Since(started)}, requestEmit))
			checkpointResults()
		}
		runIndex = ordinary
		if len(runIndex) > 0 {
			runCalls := make([]provider.ToolCall, len(runIndex))
			for position, index := range runIndex {
				runCalls[position] = toolCalls[index]
			}
			// A native parallel wrapper is one canonical call. Its completed
			// children must survive while another leaf runs, too. Tool workers
			// enqueue typed snapshots; only this collector writes checkpoints.
			progressCh := make(chan execResult, 32)
			batchIndices := make(map[string]int)
			for _, i := range runIndex {
				if toolCalls[i].Function.Name == "multi_tool_use.parallel" {
					batchIndices[toolCalls[i].ID] = i
				}
			}
			batchEmit := func(event AgentEvent) {
				if event.Type == "tool_call_streaming" && a.CheckpointTools != nil {
					data, _ := event.Data.(map[string]any)
					id, _ := data["tool_id"].(string)
					content, _ := data["content"].(string)
					if index, ok := batchIndices[id]; ok && content != "" {
						var payload map[string]json.RawMessage
						if json.Unmarshal([]byte(content), &payload) == nil {
							payload["outcome_unknown"] = json.RawMessage("true")
							encoded, encodeErr := json.Marshal(payload)
							if encodeErr == nil {
								select {
								case progressCh <- execResult{index: index, id: id, name: "multi_tool_use.parallel",
									result: tools.ToolResult{Content: string(encoded), ContentParts: checkpointContentParts(data), Attachments: checkpointAttachments(data)}, toolError: true}:
								case <-ctx.Done():
								}
							}
						}
					}
				}
				requestEmit(event)
			}
			evidence := archiveMsgs
			if a.ReviewArchive != nil {
				history, err := a.ReviewArchive(reviewRequestCount, reviewActionCount+1)
				if err != nil {
					a.setRunFailure(err, rootprompt.RecoveryInterrupted, RecoveryFailureStorage)
					a.emitError(emit, fmt.Errorf("cannot read accepted review evidence: %w", err))
					return returnMessages()
				}
				evidence = append(history, archiveMsgs...)
			}
			a.setReviewEvidence(newPermissionEvidence(evidence))
			// Bind the reading to these tool calls. No shared meter, polling,
			// or model-visible bytes on turns that do not request it.
			toolCtx := ctx
			for _, call := range runCalls {
				if call.Function.Name == "agent_inspect" || call.Function.Name == "multi_tool_use.parallel" {
					room := planner.contextRoom(a, msgs, ctxWindow, contextPromptTokens, completion.LastPromptTokens == 0)
					toolCtx = context.WithValue(ctx, roomKey{}, room)
					break
				}
			}
			resultCh := a.executeToolCalls(toolCtx, runCalls, batchEmit, blockResolveCh)
			for received := 0; received < len(runCalls); {
				var r execResult
				select {
				case progress := <-progressCh:
					if !receivedResults[progress.index] {
						partialResults[progress.index] = progress
						checkpointResults()
					}
					continue
				case r = <-resultCh:
					received++
					if r.index >= 0 && r.index < len(runIndex) {
						r.index = runIndex[r.index]
					} else {
						r.index = -1
					}
				}
				if r.index >= 0 && r.index < len(results) {
					acceptResult(r)
					// Retain each finished sibling before waiting for the rest.
					// Partial snapshots stay call-ordered and never invent outcomes
					// for tools that are still running.
					checkpointResults()
				}
			}
			if a.guidance != nil && ctx.Err() == nil {
				// Keep a change found before execution: its guidance still has
				// to reach the next request.
				changed, err := a.guidance.loadPaths(ctx, nil)
				a.guidance.warnOnce(emit)
				guidanceChanged = guidanceChanged || changed
				guidanceErr = err
			}
		}
		for i := range results {
			if receivedResults[i] {
				continue
			}
			acceptResult(execResult{
				index: i,
				id:    toolCalls[i].ID,
				name:  toolCalls[i].Function.Name,
				result: tools.ToolResult{
					Content: "Turn cancelled by user.",
					Outcome: toolresult.Outcome{State: toolresult.Cancelled, CallID: toolCalls[i].InternalID},
				},
				toolError: true,
			})
		}

		// Collection already checkpointed finished siblings. Publish the complete
		// round together instead of temporarily regressing to its first result.
		appendWire(resultMessages...)
		for _, r := range results {
			if a.ToolResultAccepted != nil && !r.toolError {
				a.ToolResultAccepted(r.name, r.id, append([]provider.ChatMessage(nil), msgs[1:]...))
			}
			steps = append(steps, StepRecord{
				Content:      accumulatedText,
				ToolName:     r.name,
				ToolInput:    fmt.Sprintf("%v", r.params),
				ToolResult:   r.result.Content,
				FinishReason: finishReason,
			})
		}
		if checkpointErr != nil {
			a.setRunFailure(checkpointErr, rootprompt.RecoveryUncertain, RecoveryFailureStorage)
			a.emitError(emit, fmt.Errorf("persist completed tool boundary: %w", checkpointErr))
			return returnMessages()
		}
		if finishBoundary != nil && !finishBoundary() {
			return returnMessages()
		}

		// Tool failures, including uncertain effects and ownership rejections,
		// are ordinary tool results: the loop continues and the model decides.
		if guidanceChanged && guidanceErr == nil && ctx.Err() == nil {
			rendered, refreshErr := a.refreshProjectGuidance(ctx, systemPrompt)
			if refreshErr != nil {
				a.setRunFailure(refreshErr, rootprompt.RecoveryInterrupted, RecoveryFailureGuidance)
				a.emitError(emit, fmt.Errorf("prepare updated project guidance: %w", refreshErr))
				return returnMessages()
			}
			guidance := provider.NewTextMessage("user", rootprompt.GuidanceProjectionUpdate(rendered))
			guidance.Origin, guidance.Visibility = provider.OriginRuntimeContext, provider.VisibilityContextOnly
			appendWire(guidance)
		}

		if ctx.Err() != nil {
			l.Warn("CANCEL", "turn_cancelled_after_tools", "step", step)
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
			return returnMessages()
		}
		if isStopConditionMet(stopConditions, steps) {
			reason := "stop_condition_met"
			loopSigs := 0
			if len(steps) >= loopDetectWindow {
				window := steps[len(steps)-loopDetectWindow:]
				sigCount := make(map[string]int)
				for _, s := range window {
					if s.ToolName != "" {
						sigCount[s.ToolName]++
					}
				}
				loopSigs = len(sigCount)
			}
			l.Debug("LOOP", "check", "steps", len(steps), "window", loopDetectWindow, "unique_sigs", loopSigs)
			l.Warn("AGENT", "stop_condition", "reason", reason, "steps", len(steps), "prompt_tokens", lastPromptTokens, "total_prompt_tokens_spent", totalPromptTokens, "ctx_window", ctxWindow)
			// The latest reply (if any) was delivered as progress. Do not
			// fabricate a second answer when a stop condition ends the turn.
			emit(AgentEvent{Type: "done", Data: map[string]any{"content": "", "reason": reason}})
			return returnMessages()
		}
	}
}

func checkpointAttachments(data map[string]any) []provider.ContentPart {
	attachments, _ := data["checkpoint_attachments"].([]provider.ContentPart)
	return append([]provider.ContentPart(nil), attachments...)
}

func checkpointContentParts(data map[string]any) []provider.ContentPart {
	parts, _ := data["checkpoint_content_parts"].([]provider.ContentPart)
	return append([]provider.ContentPart(nil), parts...)
}

func toolResultMessage(result execResult, count int) provider.ChatMessage {
	parts := tools.ResultContentParts(result.result)
	content := provider.PartsContent(parts)
	if len(parts) == 0 {
		content = provider.TextContent("")
	} else if len(parts) == 1 && parts[0].Type == "text" {
		content = provider.TextContent(parts[0].Text)
	}
	message := provider.ChatMessage{Role: "tool", ToolCallID: result.id, Content: content,
		ToolError: result.toolError, ToolOutcome: &result.result.Outcome}
	message.DisplayContent = result.result.Content
	message.Attachments = attachment.Locate(result.result.Content, result.result.References)
	if result.index == count-1 {
		message.CacheControl = &provider.CacheControl{Type: "ephemeral"}
	}
	return message
}

func (a *Agent) observeReasoningVisibility(completion *completionResult) reasoning.Kind {
	if completion == nil {
		return reasoning.Unknown
	}
	if completion.ReasoningDisplay.Kind == reasoning.Raw {
		a.ReasoningContentKind, a.condensedSamples, a.rawSamples, a.sawRawReasoning = reasoning.Unknown, 0, 0, true
		return reasoning.Unknown
	}
	if a.sawRawReasoning || completion.ReasoningDisplay.Kind != reasoning.Provisional && completion.ReasoningDisplay.Kind != reasoning.InferredRaw {
		return reasoning.Unknown
	}
	runes := utf8.RuneCountInString(completion.ReasoningContent)
	if reasoning.CondensedByUsage(runes, completion.Usage.ReasoningTokens, completion.Usage.ReasoningKnown) {
		completion.ReasoningDisplay.Kind = reasoning.InferredSummary
		if a.ReasoningContentKind == reasoning.InferredRaw {
			a.ReasoningContentKind = reasoning.Unknown
		}
		a.rawSamples = 0
		a.condensedSamples++
		if a.condensedSamples >= 2 || completion.Usage.ReasoningTokens >= 16*((runes+3)/4) {
			a.ReasoningContentKind = reasoning.InferredSummary
		}
		return reasoning.InferredSummary
	}
	if completion.Usage.ReasoningKnown && runes >= 12 && completion.Usage.ReasoningTokens >= 128 && completion.Usage.ReasoningTokens <= 2*((runes+3)/4) {
		completion.ReasoningDisplay.Kind = reasoning.InferredRaw
		if a.ReasoningContentKind == reasoning.InferredSummary {
			a.ReasoningContentKind = reasoning.Unknown
		}
		a.condensedSamples = 0
		a.rawSamples++
		if a.rawSamples >= 2 {
			a.ReasoningContentKind = reasoning.InferredRaw
		}
		return reasoning.InferredRaw
	}
	return reasoning.Unknown
}

// withShownReplies adds the text of each whole reply call to what the model
// wrote before the stream stopped. A reply that was cut off is not added.
func (a *Agent) withShownReplies(content string, calls []provider.ToolCall) string {
	parts := make([]string, 0, 1+len(calls))
	if strings.TrimSpace(content) != "" {
		parts = append(parts, content)
	}
	for _, call := range calls {
		if call.Function.Name != "reply" {
			continue
		}
		preview := ExtractPreview(call.ID, call.Function.Name, call.Function.Arguments, a.logger)
		if text := getStr(preview.Params, "content"); preview.Complete && strings.TrimSpace(text) != "" {
			parts = append(parts, text)
		}
	}
	return strings.Join(parts, "\n\n")
}

func (a *Agent) makeStreamingDeltaCallback(emit func(AgentEvent), prevPreviewKeys map[string]string) func(internalID, id, name, args string) {
	return func(internalID, id, name, args string) {
		preview := ExtractPreview(id, name, args, a.logger)
		path := getStr(preview.Params, "path")
		command := getStr(preview.Params, "command")
		if name == "exec_command" {
			command = getStr(preview.Params, "cmd")
		}
		urlStr := getStr(preview.Params, "url")
		query := getStr(preview.Params, "query")
		source := getStr(preview.Params, "source")
		dest := getStr(preview.Params, "destination")
		pattern := getStr(preview.Params, "pattern")
		handle := getStr(preview.Params, "handle")
		agentID := getStr(preview.Params, "agent_id")
		runID := getStr(preview.Params, "run_id")
		artifactID := getStr(preview.Params, "artifact_id")
		seconds := getStr(preview.Params, "seconds")

		var offsetVal int
		if o, ok := preview.Params["offset"]; ok {
			switch v := o.(type) {
			case float64:
				offsetVal = int(v)
			case int:
				offsetVal = v
			}
		}
		var limitVal int
		if l, ok := preview.Params["limit"]; ok {
			switch v := l.(type) {
			case float64:
				limitVal = int(v)
			case int:
				limitVal = v
			}
		}

		contentStr := getStr(preview.Params, "content")
		if contentStr == "" {
			contentStr = getStr(preview.Params, "report")
		}
		oldStr := getStr(preview.Params, "old_string")
		newStr := getStr(preview.Params, "new_string")
		if newStr == "" {
			newStr = getStr(preview.Params, "new_text")
		}

		contentLines := 0
		if contentStr != "" {
			contentLines = CountLines(contentStr)
		}
		oldLines := 0
		if oldStr != "" {
			oldLines = CountLines(oldStr)
		}
		newLines := 0
		if newStr != "" {
			newLines = CountLines(newStr)
		}

		if name == "apply_patch" || name == "write_file" || name == "edit_file" || name == "publish_report" {
			estContent, estOld, estNew := EstimateStreamingLines(name, args)
			if contentLines == 0 && estContent > 0 {
				contentLines = estContent
			}
			if oldLines == 0 && estOld > 0 {
				oldLines = estOld
			}
			if newLines == 0 && estNew > 0 {
				newLines = estNew
			}
		}

		previewKey := fmt.Sprintf("%s|%s|%s|%s|%s|%s|%s|%s|%s|%s|%d|%d|%d|%d|%d",
			path, command, urlStr, query, source, dest, pattern, agentID, runID, artifactID,
			offsetVal, limitVal, contentLines, oldLines, newLines)
		switch name {
		case "multi_tool_use.parallel":
			previewKey = args
		case "reply":
			previewKey = fmt.Sprintf("%t|%s", preview.Complete, contentStr)
		}
		if prev, ok := prevPreviewKeys[internalID]; ok && prev == previewKey {
			return
		}
		prevPreviewKeys[internalID] = previewKey

		data := map[string]any{
			"internal_id":     internalID,
			"tool_id":         id,
			"name":            name,
			"preview":         tools.FormatPreview(name, preview.Params),
			"args":            args,
			"tool_est_tokens": provider.EstimateTokens(args, a.Model),
		}
		if name == "reply" {
			data["content"] = contentStr
			// The arguments closed, so the text is whole although the calls
			// after it still arrive. This holds for every provider.
			data["complete"] = preview.Complete
		}
		if name == "multi_tool_use.parallel" && preview.Params["tool_uses"] != nil {
			if input, err := json.Marshal(preview.Params); err == nil {
				data["batch_input"] = string(input)
			}
		}
		if path != "" {
			data["path"] = path
		}
		if command != "" {
			data["command"] = command
		}
		if urlStr != "" {
			data["url"] = urlStr
		}
		if query != "" {
			data["query"] = query
		}
		if source != "" {
			data["source"] = source
		}
		if dest != "" {
			data["destination"] = dest
		}
		if pattern != "" {
			data["pattern"] = pattern
		}
		if handle != "" {
			data["handle"] = handle
		}
		if agentID != "" {
			data["agent_id"] = agentID
		}
		if runID != "" {
			data["run_id"] = runID
		}
		if artifactID != "" {
			data["artifact_id"] = artifactID
		}
		if seconds != "" {
			data["seconds"] = seconds
		}
		if offsetVal > 0 {
			data["offset"] = offsetVal
		}
		if limitVal > 0 {
			data["limit"] = limitVal
		}
		if contentLines > 0 {
			data["content_lines"] = contentLines
		}
		if oldLines > 0 {
			data["old_lines"] = oldLines
		}
		if newLines > 0 {
			data["new_lines"] = newLines
		}
		emit(AgentEvent{Type: "tool_call_streaming", Data: data})
	}
}

func isTruncatedFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "model_context_window_exceeded", "incomplete":
		return true
	default:
		return false
	}
}

func isAutoContinuableFinishReason(reason string) bool {
	switch strings.ToLower(strings.TrimSpace(reason)) {
	case "length", "max_tokens", "max_output_tokens", "incomplete":
		return true
	default:
		return false
	}
}

func toolDefsToProviderDefs(tds []tools.ToolDef) []provider.ToolDef {
	ephemeral := &provider.CacheControl{Type: "ephemeral"}
	result := make([]provider.ToolDef, len(tds))
	// Static definitions retain their positions when a server connects. The
	// caller's selection still governs exactly which tools appear on the wire.
	dynamicStart := len(tds)
	for _, td := range tds {
		if strings.HasPrefix(td.Function.Name, "mcp__") {
			dynamicStart--
		}
	}
	fixed, dynamic := 0, dynamicStart
	for _, td := range tds {
		i := fixed
		if strings.HasPrefix(td.Function.Name, "mcp__") {
			i = dynamic
			dynamic++
		} else {
			fixed++
		}
		result[i] = provider.ToolDef{
			Type: td.Type,
			Function: provider.FunctionDef{
				Name:        td.Function.Name,
				Description: td.Function.Description,
				Parameters:  td.Function.Parameters,
			},
			CacheControl: ephemeral,
		}
		if td.Format != nil {
			result[i].Format = &provider.ToolFormat{Type: td.Format.Type, Syntax: td.Format.Syntax, Definition: td.Format.Definition}
		}
	}
	return result
}

func allToolDefs() []provider.ToolDef { return toolDefsToProviderDefs(tools.AgentTools) }

func removeMessagesByInternalID(messages []provider.ChatMessage, ids []string) []provider.ChatMessage {
	if len(messages) == 0 || len(ids) == 0 {
		return messages
	}
	remove := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if id != "" {
			remove[id] = struct{}{}
		}
	}
	kept := messages[:0]
	for _, message := range messages {
		if _, shouldRemove := remove[message.InternalID]; shouldRemove {
			continue
		}
		kept = append(kept, message)
	}
	return kept
}
