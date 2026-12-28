package turnloop

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/logger"
	"crude/types/reasoning"
)

type apiCallError struct {
	Message          string
	StatusCode       int
	RetriesExhausted bool
	Partial          bool
	Cause            error
}

func (e *apiCallError) Error() string { return e.Message }
func (e *apiCallError) Unwrap() error { return e.Cause }

func (e *apiCallError) IsCancellation() bool {
	return errors.Is(e, context.Canceled)
}

// streamPanicError is a local decoder/observer fault, not permission to replay
// a request whose output has already been accepted.
type streamPanicError struct{ value any }

func (e *streamPanicError) Error() string {
	return fmt.Sprintf("internal stream failure: %v", e.value)
}

type completionResult struct {
	checkpointUsage            *provider.TokenUsage
	Content                    string
	ReasoningContent           string
	ReasoningDuration          time.Duration
	ReasoningDisplay           reasoning.Display
	FinishReason               string
	ToolCalls                  []provider.ToolCall
	ProviderItems              []provider.Item
	Usage                      provider.TokenUsage
	LastPromptTokens           int
	ReplayScope                string
	ReplayPrefixHash           string
	ReplaySourceModel          string
	ReplayAccount              string
	ResponseReference          *provider.ResponseReference
	ResponseContinuationReason string
	nativeReplayRecovered      bool
	videoDelivery              provider.VideoDelivery
	audioOmitted               bool
	imagesOmitted              bool
	pdfOmitted                 bool
	videoOmitted               bool
}

func (r completionResult) hasOutput() bool {
	return r.Content != "" || r.ReasoningContent != "" || len(r.ToolCalls) > 0 || len(r.ProviderItems) > 0
}

// CompleteText performs a single completion outside the agent loop: no
// tools, no streaming callbacks, no session state. Background jobs (memory
// extraction, session summaries, consolidation) use it so they never touch
// the interactive turn path.
func CompleteText(
	ctx context.Context, p *provider.Provider, model, system, user string,
) (string, error) {
	return CompleteTextWithMaxOutput(ctx, p, model, system, user, 0)
}

// CompleteTextWithMaxOutput caps one-shot jobs by the configured agent limit.
func CompleteTextWithMaxOutput(
	ctx context.Context, p *provider.Provider, model, system, user string, maxOutput int,
) (string, error) {
	a := NewAgent(p, model, nil)
	a.MaxOutputTokens = maxOutput
	result, err := a.completeStream(ctx, []provider.ChatMessage{
		provider.NewTextMessage("system", system),
		provider.NewTextMessage("user", user),
	}, nil, nil, nil, nil, nil, nil, nil, nil)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// CompleteOptionalText is CompleteTextWithMaxOutput for work beside an agent: one
// attempt, which ends when an agent needs the connection. prefix, when set, is a
// message that many requests share, which a provider can cache.
func CompleteOptionalText(
	ctx context.Context, p *provider.Provider, model, system, prefix, user string, maxOutput int,
) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	a := NewAgent(p, model, nil)
	a.MaxOutputTokens = maxOutput
	messages := []provider.ChatMessage{provider.NewTextMessage("system", system)}
	if prefix != "" {
		shared := provider.NewTextMessage("user", prefix)
		shared.CacheControl = &provider.CacheControl{Type: "ephemeral"}
		messages = append(messages, shared)
	}
	messages = append(messages, provider.NewTextMessage("user", user))
	result, err := a.completeStreamWithOptions(ctx, messages, nil, nil, nil, nil, nil, nil, nil, nil, completionRequestOptions{boundary: provider.YieldToServing(cancel), maxAttempts: 1})
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

// CompleteTextStreaming is CompleteTextWithMaxOutput with each output token
// delivered to emit as it arrives, for surfaces that show text being written.
func CompleteTextStreaming(
	ctx context.Context, p *provider.Provider, model, system, user string, maxOutput int, emit func(string),
) (string, error) {
	a := NewAgent(p, model, nil)
	a.MaxOutputTokens = maxOutput
	result, err := a.completeStream(ctx, []provider.ChatMessage{
		provider.NewTextMessage("system", system),
		provider.NewTextMessage("user", user),
	}, nil, emit, nil, nil, nil, nil, nil, nil)
	if err != nil {
		return "", err
	}
	return result.Content, nil
}

func (a *Agent) completeStream(
	ctx context.Context,
	msgs []provider.ChatMessage,
	tools []provider.ToolDef,
	emit func(token string),
	emitThinking func(reasoning.Delta),
	onToolCallStart func(internalID, id, name string),
	onToolCallDelta func(internalID, id, name, accumulatedArgs string),
	onRetry func(attempt int, backoffSeconds float64, reason string),
	onRequestAccepted func(),
	onRequestProgress func(uploaded, total int64),
) (completionResult, error) {
	return a.completeStreamWithOptions(ctx, msgs, tools, emit, emitThinking,
		onToolCallStart, onToolCallDelta, onRetry, onRequestAccepted,
		onRequestProgress, completionRequestOptions{})
}

type completionRequestOptions struct {
	codexVideo      *provider.CodexVideo
	boundary        provider.ClientOption
	toolChoice      any
	maxOutputTokens int
	maxAttempts     int
	inputTokens     int
	compaction      bool
	conversationID  string // the durable context owner, not the current runtime attachment
	// retryInterrupt ends a wait between attempts (never an attempt in
	// flight); the request then returns provider.ErrRetryWaitInterrupted.
	retryInterrupt    <-chan struct{}
	retryRouteChanged <-chan struct{}
	textEnded         func() // the text so far is whole; tool calls can follow
}

func (a *Agent) completeStreamWithOptions(
	ctx context.Context,
	msgs []provider.ChatMessage,
	tools []provider.ToolDef,
	emit func(token string),
	emitThinking func(reasoning.Delta),
	onToolCallStart func(internalID, id, name string),
	onToolCallDelta func(internalID, id, name, accumulatedArgs string),
	onRetry func(attempt int, backoffSeconds float64, reason string),
	onRequestAccepted func(),
	onRequestProgress func(uploaded, total int64),
	requestOptions completionRequestOptions,
) (completionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if a.Provider == nil {
		return completionResult{}, fmt.Errorf("agent provider is nil")
	}
	if a.Provider.IsDriven() {
		return a.completeDriven(msgs, emit, onRequestAccepted, requestOptions)
	}
	// Project the mode at the same request boundary as model/effort. Never
	// persist it as user input or leave it on a later non-Persistent route.
	if !requestOptions.compaction && a.Provider.ProtocolID() == "codex" && a.Provider.ThinkingEffort() == provider.PersistentEffort && len(msgs) > 0 && msgs[0].Role == "system" {
		msgs = append([]provider.ChatMessage(nil), msgs...)
		msgs[0].Content = provider.TextContent(msgs[0].ContentString() + "\n" + rootprompt.Persistent)
	}
	canonical := msgs
	msgs, prefixHash := provider.ProjectReplayMessages(msgs, a.Provider)
	if !requestOptions.compaction && a.Provider.PortableReplayTooLarge(canonical, msgs) {
		return completionResult{}, provider.ErrCheckpointReplayNeedsCompaction
	}
	req := provider.ChatRequest{
		ResponseContinuationScope: a.Provider.ResponseContinuationScope(a.Model),
		MediaReplayRecovery:       a.Provider.MediaReplayRecoveryEnabled(),
		Model:                     a.Model,
		ReasoningContentKind:      a.ReasoningContentKind,
		Messages:                  msgs,
		Tools:                     tools,
		Stream:                    true,
	}
	if requestOptions.toolChoice != nil {
		req.ToolChoice = requestOptions.toolChoice
	}
	continuationPlan := provider.PlanResponseContinuation(&req)
	a.logger.Debug("RESPONSES", "continuation_plan", "protocol", a.Provider.ProtocolID(), "reason", continuationPlan.Reason,
		"total_messages", len(req.Messages), "delta_messages", len(req.Messages)-continuationPlan.Start)
	if a.Provider != nil {
		sampling := a.Provider.Sampling()
		req.Temperature = sampling.Temperature
		req.TopP = sampling.TopP
	}

	ctxWindow := a.Provider.ContextWindow(a.Model)
	if requestOptions.compaction {
		req.MaxOutputTokens = a.compactionOutputLimit(ctxWindow, requestOptions.maxOutputTokens)
	} else {
		req.MaxOutputTokens = a.outputTokenLimit(ctxWindow, requestOptions.maxOutputTokens)
	}
	if ctxWindow > 0 {
		estimatedInput := requestOptions.inputTokens
		if estimatedInput <= 0 {
			estimatedInput = estimateCanonicalRequest(msgs, tools, a.Model)
		}
		available := ctxWindow - estimatedInput - contextSafetyReserve(ctxWindow)
		if available <= 0 {
			return completionResult{}, &provider.ContextWindowError{InputTokens: estimatedInput, ContextWindow: ctxWindow}
		}
		req.MaxOutputTokens = min(req.MaxOutputTokens, available)
	}

	if err := a.Provider.Validate(); err != nil {
		return completionResult{}, err
	}

	var requestBody []byte
	maxAttempts := a.MaxRetries
	if requestOptions.maxAttempts > 0 {
		maxAttempts = requestOptions.maxAttempts
	}
	client, err := a.newClient(onRetry, onRequestAccepted, onRequestProgress, func(body []byte) { requestBody = body }, maxAttempts, requestOptions)
	if err != nil {
		return completionResult{}, err
	}
	defer client.CloseIdleConnections()

	provider.WithMediaSource(canonical, a.MediaReadPolicy.ReplayPreview, func(hash string) { prefixHash = hash })(client)
	if !requestOptions.compaction && len(tools) > 0 {
		provider.WithLocalVideoReads(a.MediaReadPolicy.CanReadVideo)(client)
		provider.WithCodexVideo(requestOptions.codexVideo)(client)
	}
	if requestOptions.boundary != nil {
		requestOptions.boundary(client)
	}
	streamStart := time.Now()
	a.logger.Info("LLM", "prompt", "model", a.Model, "protocol", a.Provider.ProtocolID(), "msgs", len(msgs), "tools", len(tools))

	result, consumeErr := a.consumeStream(
		ctx, client, &req, &prefixHash, streamStart,
		emit, emitThinking, onToolCallStart, onToolCallDelta, requestOptions.textEnded,
	)
	if requestOptions.boundary == nil && consumeErr != nil && !result.hasOutput() && ctx.Err() == nil {
		if portable, ok := a.Provider.RecoverNativeReplay(msgs, consumeErr); ok {
			if a.Provider.PortableReplayTooLarge(canonical, provider.FilterReplayMessages(portable, a.Provider)) {
				return result, provider.ErrCheckpointReplayNeedsCompaction
			}
			retryResult, retryErr := a.completeStreamWithOptions(ctx, portable, tools, emit, emitThinking, onToolCallStart, onToolCallDelta, onRetry, onRequestAccepted, onRequestProgress, requestOptions)
			retryResult.nativeReplayRecovered = true
			return retryResult, retryErr
		}
	}
	result.ReplayScope = a.Provider.ReplayScope()
	result.ReplayPrefixHash = prefixHash
	result.ReplaySourceModel = a.Model
	result.ReplayAccount = a.Provider.AccountID
	result.LastPromptTokens = result.Usage.PromptTokens
	if consumeErr != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return result, cancellationError("Stream request cancelled", ctxErr)
		}
		if result.hasOutput() {
			return result, &apiCallError{
				Message: fmt.Sprintf("stream interrupted after partial response: %v", consumeErr),
				Partial: true,
				Cause:   consumeErr,
			}
		}
		if exhausted, ok := errors.AsType[*provider.ExhaustedError](consumeErr); ok {
			return completionResult{Usage: result.Usage}, &apiCallError{
				Message:          consumeErr.Error(),
				RetriesExhausted: true,
				Cause:            exhausted.Cause,
			}
		}
		return result, consumeErr
	}

	a.logCompletedTurn(requestBody, result, streamStart)
	return result, nil
}

func maxOutputTokensForContext(ctxWindow int) int {
	if ctxWindow <= 0 {
		return 0
	}
	maxOut := min(max(ctxWindow/4, 8192), 65536)
	return maxOut
}

// newClient builds the provider transport client wired to this agent's
// callbacks and test injection.
func (a *Agent) newClient(
	onRetry func(attempt int, backoffSeconds float64, reason string),
	onRequestAccepted func(),
	onRequestProgress func(uploaded, total int64),
	onRequestEncoded func(body []byte),
	maxAttempts int,
	requestOptions completionRequestOptions,
) (*provider.Client, error) {
	opts := []provider.ClientOption{
		provider.OnRetry(func(attempt int, delay time.Duration, err error) {
			a.logger.Warn("RETRY", "attempt", "model", a.Model, "attempt", attempt,
				"backoff_ms", delay.Milliseconds(), "error", err.Error())
			if onRetry != nil {
				onRetry(attempt, delay.Seconds(), provider.ErrorSummary(err))
			}
		}),
	}
	if onRequestEncoded != nil {
		opts = append(opts, provider.OnRequestEncoded(onRequestEncoded))
	}
	if onRequestAccepted != nil {
		var once sync.Once
		opts = append(opts, provider.OnRequestAccepted(func() { once.Do(onRequestAccepted) }))
	}
	if onRequestProgress != nil {
		opts = append(opts, provider.OnUploadProgress(onRequestProgress))
	}
	if a.testHTTPClient != nil {
		opts = append(opts, provider.WithHTTPClient(a.testHTTPClient))
	}
	if maxAttempts > 0 {
		opts = append(opts, provider.WithMaxAttempts(maxAttempts))
	}
	if requestOptions.retryInterrupt != nil {
		opts = append(opts, provider.InterruptRetryWait(requestOptions.retryInterrupt))
	}
	if requestOptions.retryRouteChanged != nil {
		opts = append(opts, provider.OnRetryRouteChange(requestOptions.retryRouteChanged))
	}
	if requestOptions.conversationID != "" {
		opts = append(opts, a.Provider.ForConversation(requestOptions.conversationID))
	}
	return a.Provider.Client(opts...)
}

type toolCallAccumulator struct {
	call    provider.ToolCall
	args    strings.Builder
	started bool
}

// consumeStream drives a client stream to completion, accumulating the
// normalized updates into a completion result and fanning deltas out to the
// UI callbacks.
func (a *Agent) consumeStream(
	ctx context.Context,
	client *provider.Client,
	req *provider.ChatRequest,
	prefixHash *string,
	streamStart time.Time,
	emit func(string),
	emitThinking func(reasoning.Delta),
	onToolCallStart func(string, string, string),
	onToolCallDelta func(string, string, string, string),
	textEnded func(),
) (result completionResult, err error) {
	var content strings.Builder
	var trace string
	var reasoningStarted time.Time
	var reasoningEnded time.Time
	toolCalls := make(map[int]*toolCallAccumulator)
	// The builder owns already accepted semantic output. Recover at this
	// boundary so an internal panic cannot strand its bytes in an unwound
	// stack while the supervisor still has only the previous request prefix.
	defer func() {
		if failed := recover(); failed != nil {
			logger.RecoveredPanic("model stream", failed)
			result.Content, result.ReasoningContent = content.String(), trace
			result.ToolCalls = finalizeToolCalls(toolCalls)
			result.ProviderItems, result.ResponseReference = nil, nil
			if !reasoningStarted.IsZero() {
				result.ReasoningDuration = time.Since(reasoningStarted)
			}
			err = &streamPanicError{value: failed}
		}
	}()
	stream, err := client.Stream(ctx, req)
	if err != nil {
		return completionResult{}, err
	}
	defer stream.Close()

	// A request that disabled continuation cannot discover an endpoint
	// limitation: store:false or a missing ID is expected, not a refusal.
	if req.ResponseContinuationScope == "" {
		result.ResponseContinuationReason = "disabled"
	}

	firstTokenLogged := false
	finish := func() {
		if result.ResponseReference != nil {
			result.ResponseReference.Reported(req, result.Usage.PromptTokens)
		}
		result.videoDelivery = stream.VideoDelivery()
		result.audioOmitted = stream.OmittedInput(provider.ModalityAudio)
		result.imagesOmitted = stream.OmittedInput(provider.ModalityImage)
		result.pdfOmitted = stream.OmittedInput(provider.ModalityPDF)
		result.videoOmitted = stream.OmittedInput(provider.ModalityVideo)
		result.Content = content.String()
		result.ReasoningContent = trace
		result.ProviderItems = provider.StampProviderItems(provider.CanonicalizeProviderItems(result.ProviderItems), a.Provider, a.Model, *prefixHash)
		result.ToolCalls = finalizeToolCalls(toolCalls)
		if a.Provider.ProtocolID() == "openai" {
			for i := range result.ToolCalls {
				call := &result.ToolCalls[i]
				if call.Type != "function" {
					continue
				}
				for _, def := range req.Tools {
					if def.Type != "custom" || def.Function.Name != call.Function.Name {
						continue
					}
					params, err := provider.ToolCallParams(*call)
					if err == nil {
						if input, ok := params["input"].(string); ok {
							call.Type = "custom"
							call.Function.Arguments = input
						}
					}
					break
				}
			}
		}
		if !reasoningStarted.IsZero() {
			if reasoningEnded.IsZero() {
				reasoningEnded = time.Now()
			}
			result.ReasoningDuration = reasoningEnded.Sub(reasoningStarted)
		}
	}

	for {
		if err := ctx.Err(); err != nil {
			finish()
			return result, err
		}
		update, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			finish()
			return result, err
		}
		if update.CheckpointUsage != nil {
			result.checkpointUsage = update.CheckpointUsage
		}
		if update.Usage != nil {
			result.Usage = *update.Usage
		}
		if req.ResponseContinuationScope != "" {
			if update.ContinuationID != "" {
				result.ResponseReference = &provider.ResponseReference{ID: update.ContinuationID, Scope: req.ResponseContinuationScope,
					InputHash: *prefixHash}
			}
			if update.ContinuationReason != "" {
				result.ResponseContinuationReason = update.ContinuationReason
			}
		}
		if update.FinishReason != "" {
			result.FinishReason = update.FinishReason
		}
		if update.ReplaceProviderItems {
			result.ProviderItems = nil
		}
		if len(update.ProviderItems) > 0 {
			result.ProviderItems = append(result.ProviderItems, update.ProviderItems...)
		}
		for _, delta := range update.Reasoning {
			if delta.Text == "" || delta.Kind == reasoning.Encrypted {
				continue
			}
			if reasoningStarted.IsZero() {
				reasoningStarted = time.Now()
			}
			trace = result.ReasoningDisplay.Append(trace, delta)
			if emitThinking != nil {
				emitThinking(delta)
			}
		}
		if update.ContentDelta != "" {
			if !reasoningStarted.IsZero() && reasoningEnded.IsZero() {
				reasoningEnded = time.Now()
			}
			if !firstTokenLogged {
				a.logger.Debug("STREAM", "first_token", "model", a.Model, "latency_ms", time.Since(streamStart).Milliseconds())
				firstTokenLogged = true
			}
			content.WriteString(update.ContentDelta)
			if emit != nil {
				emit(update.ContentDelta)
			}
		}
		if update.ContentDone && content.Len() > 0 && textEnded != nil {
			textEnded()
		}
		for _, delta := range update.ToolCalls {
			if !reasoningStarted.IsZero() && reasoningEnded.IsZero() {
				reasoningEnded = time.Now()
			}
			a.accumulateToolCall(toolCalls, delta, onToolCallStart, onToolCallDelta)
		}
	}

	finish()
	if result.FinishReason == "" {
		if len(result.ToolCalls) > 0 {
			result.FinishReason = "tool_calls"
		} else {
			result.FinishReason = "stop"
		}
	}
	return result, nil
}

func (a *Agent) accumulateToolCall(
	toolCalls map[int]*toolCallAccumulator,
	delta provider.ToolCallDelta,
	onToolCallStart func(string, string, string),
	onToolCallDelta func(string, string, string, string),
) {
	index := delta.Index
	// Positions are stream-local, not execution identities. Responses terminal
	// snapshots may repeat a call at a different position (for example when a
	// gateway omits a reasoning item). Bind the exact provider call ID back to
	// its first accumulator before considering index collisions.
	if delta.ID != "" {
		for existingIndex, existing := range toolCalls {
			if existing.call.ID == delta.ID {
				index = existingIndex
				break
			}
		}
	}
	if existing := toolCalls[index]; existing != nil && delta.ID != "" &&
		existing.call.ID != "" && existing.call.ID != delta.ID {
		for index = 0; toolCalls[index] != nil; index++ {
		}
	}

	acc := toolCalls[index]
	if acc == nil {
		acc = &toolCallAccumulator{call: provider.ToolCall{
			Index: index,
			// A replacement child Agent starts its counters again. Projection IDs
			// must not alias a settled call from its prior attempt or cold resume.
			InternalID: fmt.Sprintf("tool-%016x%016x", rand.Uint64(), rand.Uint64()),
			Type:       "function",
		}}
		toolCalls[index] = acc
	}
	if delta.ID != "" {
		acc.call.ID = delta.ID
	}
	if delta.Type != "" {
		acc.call.Type = delta.Type
	}
	if delta.Name != "" {
		acc.call.Function.Name = delta.Name
	}
	if delta.ReplaceArguments {
		acc.args.Reset()
	}
	// Published prefixes can still be queued for display. Builder snapshots
	// share their immutable bytes until growth or a full provider replacement.
	acc.args.WriteString(delta.Arguments)
	acc.call.Function.Arguments = acc.args.String()
	if !acc.started && acc.call.Function.Name != "" {
		acc.started = true
		if onToolCallStart != nil {
			onToolCallStart(acc.call.InternalID, acc.call.ID, acc.call.Function.Name)
		}
	}
	if onToolCallDelta != nil && acc.call.Function.Name != "" {
		onToolCallDelta(acc.call.InternalID, acc.call.ID, acc.call.Function.Name, acc.call.Function.Arguments)
	}
}

func finalizeToolCalls(accumulators map[int]*toolCallAccumulator) []provider.ToolCall {
	if len(accumulators) == 0 {
		return nil
	}
	indexes := make([]int, 0, len(accumulators))
	for index := range accumulators {
		indexes = append(indexes, index)
	}
	sort.Ints(indexes)

	result := make([]provider.ToolCall, 0, len(indexes))
	for _, index := range indexes {
		call := accumulators[index].call
		if call.Function.Name == "" {
			continue
		}
		if call.ID == "" {
			call.ID = "call" + call.InternalID
		}
		if call.Type == "" {
			call.Type = "function"
		}
		result = append(result, call)
	}
	return result
}

func cancellationError(prefix string, cause error) *apiCallError {
	return &apiCallError{Message: fmt.Sprintf("%s: %v", prefix, cause), Cause: cause}
}

func (a *Agent) logCompletedTurn(body []byte, result completionResult, streamStart time.Time) {
	streamDuration := time.Since(streamStart).Milliseconds()
	a.logger.Info("LLM", "response", "model", a.Model, "tool_calls", len(result.ToolCalls),
		"prompt_tokens", result.Usage.PromptTokens, "completion_tokens", result.Usage.CompletionTokens,
		"cached_tokens", result.Usage.PromptTokensCached, "cache_read_known", result.Usage.CacheReadKnown, "continuation", result.ResponseContinuationReason,
		"response_id_retained", result.ResponseReference != nil, "request_bytes", len(body), "latency_ms", streamDuration)

	if a.turn == nil {
		return
	}
	turnToolCalls := make([]logger.TurnToolCall, len(result.ToolCalls))
	for i, call := range result.ToolCalls {
		turnToolCalls[i] = logger.TurnToolCall{
			ID:        call.ID,
			Name:      call.Function.Name,
			Arguments: call.Function.Arguments,
		}
	}
	if turnFile := a.turn.Write(logger.TurnRecord{
		Time:             time.Now(),
		Model:            a.Model,
		LatencyMS:        streamDuration,
		PromptTokens:     result.Usage.PromptTokens,
		CompletionTokens: result.Usage.CompletionTokens,
		CachedTokens:     result.Usage.PromptTokensCached,
		FinishReason:     result.FinishReason,
		RequestBody:      body,
		ResponseContent:  result.Content,
		ReasoningContent: result.ReasoningContent,
		ToolCalls:        turnToolCalls,
	}); turnFile != "" {
		a.logger.Debug("LLM", "turn_dump", "file", turnFile)
	}
}

func (a *Agent) emitError(emit func(AgentEvent), err error) {
	if err == nil {
		return
	}
	if errors.Is(err, context.Canceled) {
		a.logger.Warn("LLM", "cancel_intercepted", "original", err.Error())
		emit(AgentEvent{Type: "done", Data: map[string]any{"content": "Cancelled.", "reason": "cancelled"}})
		return
	}
	a.setRunFailure(err, "")

	display := err.Error()
	if rejection := provider.RejectedAccount(err); rejection != nil {
		display = rejection.Error()
	} else if apiErr, ok := errors.AsType[*apiCallError](err); ok {
		display = provider.ErrorSummary(apiErr.Cause)
		switch apiErr.StatusCode {
		case http.StatusTooManyRequests:
			display += ". The unfinished run remains recoverable."
		case http.StatusUnauthorized:
			if a.Provider != nil && a.Provider.OAuth() != nil {
				display = "Authentication failed — re-sign in with ChatGPT in Settings → Accounts"
			} else {
				display = "Authentication failed — check this account's API key in Settings → Accounts"
			}
		case http.StatusForbidden:
			display = "Provider access denied. Check this account's permissions for the configured endpoint and model."
		default:
			switch apiErr.StatusCode {
			case 400, 422:
				if status, ok := errors.AsType[*provider.StatusError](apiErr.Cause); ok {
					detail := status.Message
					if len([]rune(detail)) > 140 {
						detail = string([]rune(detail)[:140]) + "..."
					}
					display += ". " + detail
				}
			case 404:
				display += ". Check the configured model and endpoint in Settings."
			default:
				display += ". The unfinished run remains recoverable."
			}
		}
	}
	if len([]rune(display)) > 240 {
		display = string([]rune(display)[:240]) + "…"
	}
	a.logger.Error("LLM", "emit_error", "original", err.Error(), "display", display)
	emit(AgentEvent{Type: "error", Data: display})
}

// compactionWake ends this request's retry waits when a human compaction
// arrives. A threshold request (boundary) carries the checkpoint instruction
// itself, so it is never restarted.
func (a *Agent) compactionWake(boundary provider.ClientOption) <-chan struct{} {
	if boundary != nil || a.CompactionWake == nil {
		return nil
	}
	return a.CompactionWake()
}
