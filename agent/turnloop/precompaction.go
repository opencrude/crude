package turnloop

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	rand2 "math/rand/v2"
	"strings"
	"sync"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/internal/retry"
)

// Automatic compaction prepares checkpoints in the background and adopts them
// late. The decision is adaptive rather than a fixed fullness:
//
//   - Physical: the next request must fit the window with its full output
//     allowance. That is the only hard trigger.
//   - Economic: carrying old context costs money on every request even when
//     cached. When prices are known, Crude compacts once the extra spend paid
//     for context a checkpoint would remove has reached what compacting costs
//     (a ski-rental heuristic, not a billing guarantee). Prices and usage reports are optional: unknown prices use
//     the common relative prices and missing usage reads only growth as new,
//     so the rule keeps working without provider data and never compacts
//     sooner than real data would.
//   - Explicit: a user-set percent always wins; "off" disables compaction.
//
// Preparation starts halfway to the trigger, so a slow or flaky Errand model has
// the second half to finish while the agent keeps working; a ready checkpoint
// waits for the trigger. The adopted context is the fresh system prompt and
// tools, a checkpoint of all work, bounded human input and a fresh runtime handoff.

// compactionPlan is one step's decision.
type compactionPlan struct {
	prepare bool // start preparing a checkpoint in the background
	swap    bool // adopt a ready checkpoint now
	force   bool // the next request must not be sent without a checkpoint
	reason  string
}

// compactionPlanner learns, within a run, what context costs and what a
// checkpoint costs and yields.
type compactionPlanner struct {
	excess         float64 // spend on context a checkpoint would have removed
	units          string  // "usd" or "tokens"; a change resets accounting
	floor          int     // context size right after the last checkpoint
	checkpoint     int     // learned checkpoint size, tokens
	costPerSource  float64 // learned compaction spend per source token, in units
	maxGrowth      int     // largest single-step growth since the last checkpoint
	peakCorrection int     // largest signed provider correction by magnitude, not growth
	previous       int     // last projection, rebased to the accepted input when known
	observed       int     // context size of the previous accepted request
	// deferredUntil postpones automatic compaction of one context generation
	// (identified by deferredHead) until it reaches this size. It lives in the
	// planner so a deferral survives the end of a run: a new human turn must not
	// compact a context that was just found not to be worth compacting.
	deferredUntil int
	deferredHead  [32]byte
}

func newCompactionPlanner(priorCheckpoint int) *compactionPlanner {
	return &compactionPlanner{checkpoint: max(0, priorCheckpoint)}
}

// routeChanged forgets what the previous serving route measured. Its spend,
// context sizes and growth were priced and tokenized by another model; the
// learned checkpoint size belongs to the compaction writer and stays.
func (p *compactionPlanner) routeChanged() {
	p.excess, p.previous, p.observed, p.maxGrowth = 0, 0, 0, 0
	p.peakCorrection = 0
	p.clearDeferral()
}

// prices returns the main and compaction prices in one unit system.
func (p *compactionPlanner) prices(a *Agent) (main, compaction provider.ModelPrice, units string) {
	main, mainKnown := a.Provider.DispatchRate(a.Model).Price()
	compaction, compactionKnown := main, mainKnown
	if a.CompactionProvider != nil {
		compaction, compactionKnown = a.CompactionProvider.DispatchRate(a.CompactionProvider.Model).Price()
	}
	if mainKnown && compactionKnown && main.InputPricePerToken > 0 {
		return main, compaction, "usd"
	}
	// Token units for unknown prices: the common relative prices of an
	// uncached input token (1), a cached read at the deepest usual discount
	// (0.1) and an output token (4), the same for both models. Cached context
	// is cheap but never free, so a context that is only reread still earns a
	// checkpoint past the quality floor instead of riding to the capacity
	// cliff, and the deepest discount keeps it from compacting sooner than a
	// known price would.
	typical := provider.ModelPrice{InputPricePerToken: 1, OutputPricePerToken: 4, InputCachedPricePerToken: 0.1}
	return typical, typical, "tokens"
}

// observe records one accepted main request. contextTokens is the request's
// context; postCompaction is what would remain after a checkpoint now. Usage
// and cache reports are optional: without them Crude assumes the provider
// cached everything it had already seen, so only the growth since the previous
// request is new. That is the cheapest reading, so missing data never makes it
// compact sooner than real data would, yet a growing context still accrues the
// cost it cannot avoid and the general rule keeps working.
func (p *compactionPlanner) observe(a *Agent, usage provider.TokenUsage, contextTokens, postCompaction int) {
	projected := p.previous
	// The estimate and the accepted input describe the SAME request. The
	// following projection adds the reply and new evidence to contextTokens,
	// not to the old estimate. Rebase before any pricing/usage early return.
	if contextTokens > 0 {
		if correction := contextTokens - projected; projected > 0 && usage.PromptTokens > 0 &&
			max(correction, -correction) > max(p.peakCorrection, -p.peakCorrection) {
			p.peakCorrection = correction
		}
		if projected > 0 && p.deferredUntil > 0 {
			// A correction is not progress towards retrying a deferred attempt.
			p.deferredUntil = contextTokens + max(0, p.deferredUntil-projected)
		}
		p.previous = contextTokens
	}
	main, _, units := p.prices(a)
	if units != p.units {
		p.units, p.excess, p.costPerSource = units, 0, 0
	}
	previous := p.observed
	p.observed = contextTokens
	if contextTokens <= 0 || contextTokens <= postCompaction {
		return
	}
	prompt, cached := usage.PromptTokens, usage.PromptTokensCached
	if prompt > 0 && usage.CacheReadKnown {
		a.servingCacheRatio = min(1, float64(cached)/float64(prompt))
	}
	if prompt <= 0 {
		prompt = contextTokens
	}
	if usage.PromptTokens <= 0 || !usage.CacheReadKnown {
		cached = prompt
		if previous > 0 {
			// A positive correction is not evidence that these bytes were
			// uncached. Never override an actual provider cache report.
			newInput := contextTokens - previous
			if projected > 0 {
				newInput = min(newInput, projected-previous)
			}
			cached = max(0, prompt-max(0, newInput))
		}
	}
	written := 0
	if usage.CacheWriteKnown {
		written = usage.PromptTokensWritten
	}
	cost, _ := main.Cost(prompt, 0, cached, written)
	p.excess += cost * float64(contextTokens-postCompaction) / float64(contextTokens)
}

// growth tracks the largest step-to-step context increase, the margin the
// physical trigger keeps so the next step still fits.
func (p *compactionPlanner) growth(active int) {
	if p.previous > 0 && active > p.previous {
		p.maxGrowth = max(p.maxGrowth, active-p.previous)
	}
	p.previous = active
}

// buyCost estimates the price of adopting a checkpoint for a source of this
// size: extraction plus the cold cache of the first request afterwards.
func (p *compactionPlanner) buyCost(a *Agent, source, post int) float64 {
	main, compaction, _ := p.prices(a)
	extraction := p.costPerSource * float64(source)
	if source > 0 && p.costPerSource <= 0 {
		// Before the first observed checkpoint: one combined extraction reads
		// the source once; a connection known to need staged extraction reads
		// it once per section.
		reads := 1
		connection, model := a.Provider, a.Model
		if a.CompactionProvider != nil {
			connection, model = a.CompactionProvider, a.CompactionProvider.Model
		}
		if provider.LearnedRequestLimits(a.CompactionAgentProfile, connection, model).Sectioned {
			reads = len(rootprompt.CompactionStages())
		}
		extraction = float64(reads) * compaction.CalculateCost(source, 0, 0)
		extraction += compaction.CalculateCost(0, p.checkpoint, 0)
	}
	// The first request after the checkpoint reads it cold; a provider that
	// bills cache writes charges the write rate for it instead.
	cold := main.InputPricePerToken
	if main.CacheWriteKnown {
		cold = max(cold, main.CacheWritePricePerToken)
	}
	return extraction + (cold-max(0, main.InputCachedPricePerToken))*float64(post)
}

// adoptPrepared reports whether a checkpoint that is already prepared is worth
// adopting now. The snapshot is paid for, but summarizing later work and
// sending the cold continuation are not. An explicit percent keeps
// its exact boundary instead, and the economic floor still applies.
func (p *compactionPlanner) adoptPrepared(a *Agent, active, remaining, post, hardLimit int) bool {
	if a.ContextCompactionPercent != 0 || p.units == "" || active < economicFloor(max(p.floor, 1), hardLimit) {
		return false
	}
	return p.excess >= p.buyCost(a, remaining, post)
}

// learn records an adopted checkpoint and resets the accumulated excess. A
// checkpoint the serving model wrote is priced at its own rates.
func (p *compactionPlanner) learn(a *Agent, source, checkpoint, after int, usage provider.TokenUsage, servingWrote bool) {
	main, compaction, _ := p.prices(a)
	if servingWrote {
		compaction = main
	}
	cost, _ := compaction.Cost(usage.PromptTokens, usage.CompletionTokens, usage.PromptTokensCached, usage.PromptTokensWritten)
	if source > 0 && cost > 0 {
		p.costPerSource = cost / float64(source)
	}
	if checkpoint > 0 {
		p.checkpoint = checkpoint
	}
	// The capacity margin is the largest growth since this checkpoint: one
	// past jump (a large paste) must not keep the agent near capacity forever.
	p.excess, p.floor, p.previous, p.maxGrowth, p.observed = 0, after, after, 0, 0
	p.peakCorrection = 0
}

// servingCheckpointCheaper reports whether the serving model, reading the
// share of the conversation its route already caches, writes a checkpoint for
// less than the compaction model reading the same source uncached. Both prices
// must be known; otherwise the configured compaction model keeps the work.
func servingCheckpointCheaper(servingRoute *provider.Provider, servingModel string, compactionRoute *provider.Provider, compactionModel string, source, output int, cachedRatio float64) bool {
	serving, servingKnown := servingRoute.DispatchRate(servingModel).Price()
	compaction, compactionKnown := compactionRoute.DispatchRate(compactionModel).Price()
	if !servingKnown || !compactionKnown || serving.InputPricePerToken <= 0 || compaction.InputPricePerToken <= 0 || source <= 0 {
		return false
	}
	cachedRatio = min(1, max(0, cachedRatio))
	cached := int(cachedRatio * float64(source))
	return serving.CalculateCost(source, output, cached) < compaction.CalculateCost(source, output, 0)
}

// economicFloor is the smallest context the economic rule may compact. A
// checkpoint is lossy: it trades exact history the agent can still reason
// over for a summary, a cost the spend accounting cannot see. Below half of
// the model's capacity that history is cheap to keep in quality terms, so a
// cheap extraction model next to an expensive main model never compacts a
// large window after a few steps; only fullness or an explicit percent can.
func economicFloor(floor, hardLimit int) int {
	return max(floor, hardLimit/2)
}

// checkpointEstimate is the expected checkpoint size: the last one observed in
// this run, else the agent's last checkpoint from earlier runs, else unknown
// (0). The first real checkpoint calibrates every later decision.
func (p *compactionPlanner) checkpointEstimate() int {
	return p.checkpoint
}

// evaluate decides this step. active is the projected next request, fixed the
// system prompt and tools. No old raw tool rounds survive a summary.
func (p *compactionPlanner) evaluate(a *Agent, active, fixed, hardLimit, window int, overflow bool) compactionPlan {
	p.growth(active)
	if overflow {
		return compactionPlan{prepare: true, swap: true, force: true, reason: "the provider rejected the context"}
	}
	if active >= hardLimit {
		return compactionPlan{prepare: true, swap: true, force: true, reason: "the request reached the input limit"}
	}
	checkpoint := p.checkpointEstimate()
	post := fixed + checkpoint
	worthwhile := active > post
	floor := max(fixed, p.floor)
	near := p.capacityBoundary(hardLimit)
	plan := compactionPlan{}
	if threshold := explicitCompactionThreshold(a, hardLimit, window); threshold > 0 {
		// An explicit fullness is a promise to the user: past it the next
		// request waits for a checkpoint rather than carrying the context.
		percent := a.ContextCompactionPercent
		plan.swap = active >= threshold
		plan.force = plan.swap
		plan.prepare = active >= floor+(threshold-floor)/2
		plan.reason = fmt.Sprintf("context reached the configured %d%%", percent)
	} else if quality := economicFloor(floor, hardLimit); active >= quality*3/4 {
		buy := p.buyCost(a, active, post)
		// Excess grows roughly quadratically with steps, so a quarter of the
		// price is halfway in steps.
		plan.swap = active >= quality && buy > 0 && p.excess >= buy
		plan.prepare = buy > 0 && p.excess >= buy/4
		plan.reason = "carrying the older context now costs more than a checkpoint"
	}
	if active >= near && !plan.swap {
		plan.swap, plan.reason = true, "context is approaching the model's capacity"
	}
	if active >= floor+(hardLimit-floor)/2 {
		plan.prepare = true
	}
	if !worthwhile && !plan.force {
		// A checkpoint would not be smaller than what it replaces.
		return compactionPlan{}
	}
	plan.prepare = plan.prepare || plan.swap
	return plan
}

// deferUntil postpones automatic compaction of the context generation msgs
// begins until it holds at tokens.
func (p *compactionPlanner) deferUntil(msgs []provider.ChatMessage, at int) {
	p.deferredUntil, p.deferredHead = at, contextHead(msgs)
}

func (p *compactionPlanner) clearDeferral() {
	p.deferredUntil, p.deferredHead = 0, [32]byte{}
}

// deferred reports whether automatic compaction of msgs waits for growth. A
// replaced context (another checkpoint, a manual compaction) is a different
// generation and is never held back by an older deferral.
func (p *compactionPlanner) deferred(msgs []provider.ChatMessage, active int) bool {
	return p.deferredUntil > 0 && active < p.deferredUntil && contextHead(msgs) == p.deferredHead
}

// retrigger is the size at which the next step would ask for a checkpoint
// again: the explicit boundary, or approaching capacity in adaptive mode. The
// economic rule needs no guard; its spend restarts from zero at a checkpoint.
func (p *compactionPlanner) retrigger(a *Agent, hardLimit, window int) int {
	if threshold := explicitCompactionThreshold(a, hardLimit, window); threshold > 0 {
		return threshold
	}
	return p.capacityBoundary(hardLimit)
}

func (p *compactionPlanner) capacityBoundary(hardLimit int) int {
	return hardLimit - max(p.maxGrowth, 1)
}

// contextHead identifies a context generation by its first message after the
// system prompt, which a checkpoint replaces.
func contextHead(msgs []provider.ChatMessage) [32]byte {
	if len(msgs) < 2 {
		return [32]byte{}
	}
	return contextDigest(msgs[1:2])
}

// explicitCompactionThreshold is the token boundary of a user-configured
// compaction percentage, or 0 in adaptive mode.
func explicitCompactionThreshold(a *Agent, hardLimit, window int) int {
	if a.ContextCompactionPercent <= 0 {
		return 0
	}
	return min(hardLimit, max(1, window*a.ContextCompactionPercent/100))
}

// contextDigest identifies a context prefix by its messages' durable IDs
// (their content where a message has none), so a checkpoint prepared in one
// run matches the same history resumed in the next.
func contextDigest(messages []provider.ChatMessage) [32]byte {
	hash := sha256.New()
	for _, message := range messages {
		if message.InternalID != "" {
			hash.Write([]byte("id:" + message.InternalID))
		} else {
			encoded, _ := json.Marshal(message)
			hash.Write(encoded)
		}
		hash.Write([]byte{0})
	}
	var digest [32]byte
	copy(digest[:], hash.Sum(nil))
	return digest
}

// PrecompactionSlot owns at most one background checkpoint preparation for one
// agent. It outlives individual runs, so ending a short human turn does not
// discard a checkpoint that is already paid for; the next run adopts it when
// its source is still the start of the context. The owner closes the slot
// with the agent's lifetime.
type PrecompactionSlot struct {
	mu       sync.Mutex
	lifetime context.Context
	emit     func(AgentEvent)
	job      *precompactionJob
	tasks    sync.WaitGroup
	retryAt  time.Time
	failures int
	closed   bool
	// planner carries what the agent has learned about context cost across
	// runs: a chatty session of short turns still accumulates its spend.
	planner *compactionPlanner
}

// plannerFor returns the slot's planner, creating it on first use.
func (slot *PrecompactionSlot) plannerFor(priorCheckpoint int) *compactionPlanner {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.planner == nil {
		slot.planner = newCompactionPlanner(priorCheckpoint)
	}
	return slot.planner
}

type precompactionJob struct {
	requestID                  string
	cut                        int
	digest                     [32]byte
	sourceTokens               int
	mainRoute, extractionRoute string
	cancel                     context.CancelFunc
	done                       chan struct{}
	outcome                    compactOutcome
	err                        error
}

// NewPrecompactionSlot creates a slot whose background work stops when
// lifetime ends. emit receives background progress and usage when no run is
// attached.
func NewPrecompactionSlot(lifetime context.Context, emit func(AgentEvent)) *PrecompactionSlot {
	if emit == nil {
		emit = func(AgentEvent) {}
	}
	return &PrecompactionSlot{lifetime: lifetime, emit: emit}
}

// Close cancels background preparation and waits for it to stop.
func (slot *PrecompactionSlot) Close() {
	if slot == nil {
		return
	}
	slot.mu.Lock()
	slot.closed = true
	if slot.job != nil {
		slot.job.cancel()
		slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "cancelled", "request_id": slot.job.requestID}})
		slot.job = nil
	}
	slot.mu.Unlock()
	slot.tasks.Wait()
}

// Discard cancels prepared or running background work. A human compaction
// of the complete current source supersedes it, so finishing it only costs.
func (slot *PrecompactionSlot) Discard() {
	if slot == nil {
		return
	}
	if job := slot.current(); job != nil {
		slot.discard(job)
	}
}

func (slot *PrecompactionSlot) current() *precompactionJob {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	return slot.job
}

func (slot *PrecompactionSlot) discard(job *precompactionJob) {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.job == job {
		job.cancel()
		slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "discarded", "request_id": job.requestID}})
		slot.job = nil
	}
}

func (job *precompactionJob) ready() bool {
	select {
	case <-job.done:
		return true
	default:
		return false
	}
}

// matches reports whether the job summarized exactly the start of msgs.
func (job *precompactionJob) matches(msgs []provider.ChatMessage, mainRoute, extractionRoute string) bool {
	return job.cut <= len(msgs) && job.mainRoute == mainRoute && job.extractionRoute == extractionRoute && contextDigest(msgs[1:job.cut]) == job.digest
}

// start begins preparing a checkpoint of the complete snapshot unless one is already in
// flight or recent failures are backing off.
func (slot *PrecompactionSlot) start(a *Agent, msgs []provider.ChatMessage, tools []provider.ToolDef, targetTokens, window, sourceTokens int) bool {
	slot.mu.Lock()
	defer slot.mu.Unlock()
	if slot.closed || slot.job != nil || time.Now().Before(slot.retryAt) || len(msgs) < 2 {
		return false
	}
	compactor := a.backgroundCompactor(window, targetTokens)
	source := append([]provider.ChatMessage(nil), msgs...)
	ctx, cancel := context.WithCancel(slot.lifetime)
	job := &precompactionJob{
		requestID: fmt.Sprintf("%016x%016x", rand2.Uint64(), rand2.Uint64()),
		cut:       len(source), digest: contextDigest(source[1:]),
		sourceTokens:    max(sourceTokens, estimateCanonicalRequest(source, tools, a.Model)),
		mainRoute:       combinedCompactionKey(a.Provider, a.Model),
		extractionRoute: combinedCompactionKey(compactor.Provider, compactor.Model),
		cancel:          cancel, done: make(chan struct{}),
	}
	slot.job = job
	// Lifecycle is published by the slot itself; the progress adapter below
	// deliberately translates only extractor events, not slot lifecycle events.
	slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "started", "request_id": job.requestID, "before_tokens": job.sourceTokens}})
	slot.tasks.Add(1)
	emit := slot.backgroundEmit(job.requestID)
	go func() {
		defer slot.tasks.Done()
		defer close(job.done)
		defer cancel()
		job.outcome, job.err = compactor.compactWithModel(ctx, source, tools, job.requestID, job.sourceTokens, "background", emit)

		slot.mu.Lock()
		defer slot.mu.Unlock()
		if slot.job != job {
			return
		}
		if job.err == nil {
			slot.failures, slot.retryAt = 0, time.Time{}
			slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "ready", "request_id": job.requestID, "before_tokens": job.sourceTokens, "after_tokens": job.outcome.AfterTokens}})
			return
		}
		slot.job = nil
		if ctx.Err() != nil {
			slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "cancelled", "request_id": job.requestID}})
			return
		}
		slot.failures++
		slot.retryAt = time.Now().Add(retry.Exponential(slot.failures, time.Second, retry.MaxCooldown))
		slot.emit(AgentEvent{Type: "context_precompaction", Data: map[string]any{"phase": "failed", "request_id": job.requestID, "error": CompactionErrorText(job.err), "retry_in_seconds": time.Until(slot.retryAt).Seconds()}})
	}()
	return true
}

// backgroundEmit forwards spend and progress without presenting background
// work as a blocking compaction of the agent.
func (slot *PrecompactionSlot) backgroundEmit(requestID string) func(AgentEvent) {
	return func(event AgentEvent) {
		switch event.Type {
		case "usage":
			slot.emit(event)
		case "context_compaction_stage", "context_compaction_retrying":
			slot.mu.Lock()
			defer slot.mu.Unlock()
			if slot.closed || slot.job == nil || slot.job.requestID != requestID || slot.job.ready() {
				return
			}
			data := map[string]any{"phase": "progress", "request_id": requestID}
			if values, ok := event.Data.(map[string]any); ok {
				data["stage_label"] = values["stage_label"]
				if retry, ok := values["retry"]; ok {
					data["retry"] = retry
				}
			}
			slot.emit(AgentEvent{Type: "context_precompaction", Data: data})
		}
	}
}

// wait blocks until the job finishes or ctx ends.
func (job *precompactionJob) wait(ctx context.Context) error {
	select {
	case <-job.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// backgroundCompactor is an independent agent instance for extraction. It
// shares no mutable request state with the running agent and never persists:
// adoption commits through the running agent's owners.
func (a *Agent) backgroundCompactor(window, targetTokens int) *Agent {
	return a.compactorFor(false, window, targetTokens)
}

// compactorFor builds the extraction agent; useMain selects the agent's own
// connection, the fallback when the configured compaction model is failing.
func (a *Agent) compactorFor(useMain bool, window, targetTokens int) *Agent {
	compactor := a
	if !useMain {
		compactor = a.contextCompactor(window)
	}
	if compactor == a {
		compactor = a.checkpointWriter(a.Provider, a.Model)
		compactor.AgentID, compactor.TurnGeneration, compactor.Depth, compactor.ParentID = a.AgentID, a.TurnGeneration, a.Depth, a.ParentID
		compactor.WorkDir, compactor.AsyncMgr, compactor.SubAgentMgr = a.WorkDir, a.AsyncMgr, a.SubAgentMgr
		compactor.ContinuationContext, compactor.LatestHumanTurnState, compactor.WorkingTree = a.ContinuationContext, a.LatestHumanTurnState, a.WorkingTree
		compactor.guidance, compactor.MaxRetries, compactor.FilteredTools = a.guidance.checkpointEpoch(), a.MaxRetries, a.FilteredTools
		compactor.testHTTPClient, compactor.compactionRetryDelay = a.testHTTPClient, a.compactionRetryDelay
		compactor.CompactionTargetModel, compactor.CompactionTargetWindow = a.Model, window
		compactor.CompactionRetentionTokens, compactor.MaxOutputTokens = a.CompactionRetentionTokens, a.MaxOutputTokens
		compactor.CompactionAgentProfile = a.CompactionAgentProfile
	}
	if !useMain {
		compactor.NativeCompactionProvider = a.Provider
		compactor.checkpointRoute = a.checkpointRoute
		compactor.CompactionTargetOutput = a.MaxOutputTokens
		compactor.CompactionConfigError = a.CompactionConfigError
		compactor.servingCacheRatio = a.servingCacheRatio
	}
	compactor.PrepareCompaction, compactor.CommitCompaction = nil, nil
	compactor.CompactionTargetTokens = max(1, targetTokens)
	return compactor
}

// compactionStorageError marks a failure to persist a checkpoint, which stops
// the run as a storage fault rather than a deferrable compaction failure.
type compactionStorageError struct{ err error }

func (e *compactionStorageError) Error() string { return e.err.Error() }
func (e *compactionStorageError) Unwrap() error { return e.err }

// compactionModelUnavailable reports a compaction failure caused by the
// connection itself (credentials, a missing model, an outage or rate limit
// that outlasted its retries) rather than by the request. Limit and shape
// rejections (context, output caps a provider over-advertises, invalid
// request sizes) are the extractor's to adapt: smaller chunks, staged
// sections, learned ceilings.
func compactionModelUnavailable(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || provider.IsContextWindowExceeded(err) {
		return false
	}
	var native *nativeCheckpointError
	var local extractionFailure
	if errors.As(err, &native) || errors.As(err, &local) {
		return false
	}
	if provider.RejectedAccount(err) != nil {
		return true
	}
	if status, ok := errors.AsType[*provider.StatusError](err); ok {
		switch {
		case status.StatusCode == 401, status.StatusCode == 403, status.StatusCode == 404,
			status.StatusCode == 408, status.StatusCode == 429, status.StatusCode >= 500:
			return true
		}
		return false
	}
	if api, ok := errors.AsType[*provider.APIError](err); ok {
		kind := strings.ToLower(api.Type + " " + api.Code)
		return strings.Contains(kind, "auth") || strings.Contains(kind, "permission") || strings.Contains(kind, "not_found") ||
			strings.Contains(kind, "overload") || strings.Contains(kind, "rate") || strings.Contains(kind, "unavailable")
	}
	// Transport failures (refused, reset, timed out) carry no status.
	return provider.Retryable(err)
}
