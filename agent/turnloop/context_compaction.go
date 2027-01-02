package turnloop

import (
	"context"
	"crude/types/accounting"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	rand2 "math/rand/v2"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	rootprompt "crude/agent/prompt"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/internal/retry"
	"crude/types/insight"
)

const (
	compactionStageRecoveries = 3
)

type CompactResult struct {
	Audit         string
	Messages      []provider.ChatMessage
	BeforeTokens  int
	AfterTokens   int
	ContextWindow int
	Usage         provider.TokenUsage
	RequestID     string
	Trigger       string
	Role          string
	StageName     string
	StageIndex    int
	Completed     int
	RetryAttempt  int
	ProviderID    string
	AccountID     string
	ModelID       string
	// Writer is who wrote the checkpoint: "native", "errand" or "model".
	Writer string
}

type CompactionCommit struct {
	Audit         string
	Messages      []provider.ChatMessage
	Guidance      *GuidanceEpoch
	CommittedAt   time.Time
	BeforeTokens  int
	AfterTokens   int
	ContextWindow int
	RequestID     string
	Trigger       string
	Role          string
	ProviderID    string
	AccountID     string
	ModelID       string
	// Writer is who wrote the checkpoint: "native", "errand" or "model".
	Writer string
}

type CompactionSource struct {
	Audit         string
	Messages      []provider.ChatMessage
	BeforeTokens  int
	ContextWindow int
	RequestID     string
	Trigger       string
	Role          string
	ProviderID    string
	AccountID     string
	ModelID       string
}

type compactOutcome struct {
	turn     bool
	receipt  *provider.ThresholdReceipt
	Messages []provider.ChatMessage
	// SourceTokens is the size of the context this checkpoint summarizes.
	SourceTokens  int
	Usage         provider.TokenUsage
	AfterTokens   int
	ContextWindow int
	RequestID     string
	Trigger       string
	Role          string
	StageName     string
	StageIndex    int
	Completed     int
	RetryAttempt  int
	ProviderID    string
	AccountID     string
	ModelID       string
	// Writer is who wrote the checkpoint: compactionWriterNative,
	// compactionWriterErrand or compactionWriterModel.
	Writer string
}

const (
	// compactionWriterNative is the provider's own compaction.
	compactionWriterNative = "native"
	// compactionWriterErrand is the Errand connection.
	compactionWriterErrand = "errand"
	// compactionWriterModel is the agent's model on its own connection.
	compactionWriterModel = "model"
)

// compactionWriterName is who writes a checkpoint on this agent's connection.
func (a *Agent) compactionWriterName() string {
	if a.compactionWriter != "" {
		return a.compactionWriter
	}
	return compactionWriterModel
}

// UseErrandCheckpointWriter marks a dedicated manual extractor. Selection
// of the writer is independent of the wire used by the Errand account.
func (a *Agent) UseErrandCheckpointWriter() { a.compactionWriter = compactionWriterErrand }

func compactionThreshold(ctxWindow, percent int) int {
	if ctxWindow <= 0 || percent <= 0 {
		return 0
	}
	threshold := ctxWindow * percent / 100
	threshold = min(threshold, ctxWindow-contextSafetyReserve(ctxWindow))
	if threshold < 1 {
		return 0
	}
	return threshold
}

func checkpointRole(depth int) string {
	if depth > 0 {
		return "child"
	}
	return "root"
}

// A checkpoint can run on a different model and account from the active
// turn. Its preview cache and permitted outputs belong to the writer.
func (a *Agent) checkpointWriter(p *provider.Provider, model string) *Agent {
	writer := NewAgent(p, model, a.logger)
	writer.CompactionNote, writer.NoWorkRecord = a.CompactionNote, a.NoWorkRecord
	writer.ManualFollowsWriter = a.ManualFollowsWriter
	writer.MediaReadPolicy = &tools.MediaReadPolicy{Model: model, Standard: p.ProtocolID(), Modalities: p.InputModalities(model)}
	return writer
}

func (a *Agent) contextCompactor(targetWindow int) *Agent {
	if a == nil || a.CompactionProvider == nil {
		return a
	}
	compactor := a.checkpointWriter(a.CompactionProvider, a.CompactionProvider.Model)
	compactor.AgentID = a.AgentID
	compactor.TurnGeneration = a.TurnGeneration
	compactor.Depth = a.Depth
	compactor.ParentID = a.ParentID
	compactor.WorkDir = a.WorkDir
	compactor.AsyncMgr = a.AsyncMgr
	compactor.SubAgentMgr = a.SubAgentMgr
	compactor.ContinuationContext = a.ContinuationContext
	compactor.WorkingTree = a.WorkingTree
	compactor.LatestHumanTurnState = a.LatestHumanTurnState
	compactor.guidance = a.guidance.checkpointEpoch()
	compactor.GuidanceCacheLoad = a.GuidanceCacheLoad
	compactor.GuidanceCacheStore = a.GuidanceCacheStore
	compactor.reportPublished = a.reportPublished
	compactor.MaxRetries = a.MaxRetries
	compactor.FilteredTools = a.FilteredTools
	compactor.PrepareCompaction = a.PrepareCompaction
	compactor.CommitCompaction = a.CommitCompaction
	compactor.Ctx = a.Ctx
	compactor.testHTTPClient = a.testHTTPClient
	compactor.compactionRetryDelay = a.compactionRetryDelay
	compactor.CompactionTargetModel = a.Model
	compactor.CompactionTargetWindow = targetWindow
	compactor.CompactionTargetTokens = a.contextThreshold(targetWindow)
	compactor.CompactionTargetOutput = a.MaxOutputTokens
	compactor.CompactionRetentionTokens = a.CompactionRetentionTokens
	compactor.MaxOutputTokens = a.CompactionMaxOutput
	compactor.CompactionAgentProfile = a.CompactionAgentProfile
	compactor.UseErrandCheckpointWriter()
	return compactor
}

func validateContextCheckpoint(content, role string, maxTokens int) (string, error) {
	content = strings.TrimSpace(content)
	if content == "" {
		return "", errors.New("compaction returned an empty checkpoint")
	}
	decoder := xml.NewDecoder(strings.NewReader(content))
	stages := rootprompt.CompactionStages()
	seen := make(map[string]int, len(stages))
	depth := 0
	for {
		tok, err := decoder.Token()
		if errors.Is(err, context.Canceled) {
			return "", err
		}
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", fmt.Errorf("invalid compaction checkpoint XML: %w", err)
		}
		switch node := tok.(type) {
		case xml.StartElement:
			switch depth {
			case 0:
				if node.Name.Local != "context_checkpoint" || attribute(node.Attr, "role") != role || attribute(node.Attr, "version") != "3" {
					return "", fmt.Errorf("compaction checkpoint has invalid root contract for role %q", role)
				}
			case 1:
				if !rootprompt.IsCompactionStage(node.Name.Local) {
					return "", fmt.Errorf("compaction checkpoint contains unknown section %q", node.Name.Local)
				}
				seen[node.Name.Local]++
			default:
				return "", fmt.Errorf("compaction checkpoint contains model-authored nested element %q", node.Name.Local)
			}
			depth++
		case xml.EndElement:
			depth--
		}
	}
	for _, stage := range stages {
		if seen[stage.Name] != 1 {
			return "", fmt.Errorf("compaction checkpoint requires exactly one <%s> section", stage.Name)
		}
	}
	if provider.EstimateMessageTokens(provider.NewTextMessage("user", content), "") > maxTokens {
		return "", fmt.Errorf("compaction checkpoint exceeds %d available tokens", maxTokens)
	}
	return content, nil
}

func attribute(attrs []xml.Attr, name string) string {
	for _, attr := range attrs {
		if attr.Name.Local == name {
			return attr.Value
		}
	}
	return ""
}

func validateCompactionStageText(text string) error {
	if strings.TrimSpace(text) == "" {
		return extractionFailure("model returned an empty extraction")
	}
	for _, r := range text {
		if r < 0x20 && r != '\n' && r != '\r' && r != '\t' {
			return extractionFailure(fmt.Sprintf("model returned invalid control character U+%04X", r))
		}
	}
	return nil
}

func (a *Agent) compactWithModel(
	ctx context.Context,
	msgs []provider.ChatMessage,
	tools []provider.ToolDef,
	requestID string,
	beforeTokens int,
	trigger string,
	emit func(AgentEvent),
) (compactOutcome, error) {
	if len(msgs) == 0 {
		return compactOutcome{}, errors.New("cannot compact empty context")
	}
	return a.compactSource(ctx, msgs, msgs[1:], tools, requestID, beforeTokens, trigger, emit)
}

// compactSource keeps the exact history authoritative for archival, human
// intent and continuation. Only extraction may substitute an already verified
// summary for the prefix that produced it.
func (a *Agent) compactSource(ctx context.Context, msgs, source []provider.ChatMessage, tools []provider.ToolDef, requestID string, beforeTokens int, trigger string, emit func(AgentEvent)) (outcome compactOutcome, outcomeErr error) {
	defer func() {
		if outcome.Writer == "" {
			outcome.Writer = a.compactionWriterName()
		}
	}()
	if ctx == nil {
		ctx = context.Background()
	}
	if requestID == "" {
		requestID = fmt.Sprintf("%016x%016x", rand2.Uint64(), rand2.Uint64())
	}
	if trigger == "" {
		trigger = "automatic"
	}
	role := checkpointRole(a.Depth)
	targetModel := a.CompactionTargetModel
	if targetModel == "" {
		targetModel = a.Model
	}
	if a.CompactionTargetWindow == 0 && targetModel != a.Model {
		return compactOutcome{}, errors.New("continuation model context window is unavailable for compaction")
	}
	ctxWindow := a.CompactionTargetWindow
	if ctxWindow == 0 && a.Provider != nil {
		ctxWindow = a.Provider.ContextWindow(targetModel)
	}
	if a.PrepareCompaction != nil {
		if err := a.PrepareCompaction(CompactionSource{
			Audit:    auditJSON(standaloneDecision(trigger, a.ContextCompactionPercent, beforeTokens)),
			Messages: append([]provider.ChatMessage(nil), msgs[1:]...), BeforeTokens: beforeTokens,
			ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
			AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model,
		}); err != nil {
			return compactOutcome{
				ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
				AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model,
			}, fmt.Errorf("persist compaction source: %w", err)
		}
	}
	// Archive the exact source above. Never feed an earlier agent note to
	// another checkpoint writer, including a native provider.
	fullSource := len(source) > 0 && len(source) == len(msgs)-1 && &source[0] == &msgs[1]
	msgs = withoutCheckpointNotes(msgs)
	if fullSource {
		source = msgs[1:]
	} else {
		source = withoutCheckpointNotes(source)
	}
	if ctxWindow <= 0 {
		return compactOutcome{ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
				AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model},
			errors.New("continuation model context capacity is unavailable for compaction")
	}
	continuationLimit := ctxWindow - contextSafetyReserve(ctxWindow)
	if a.CompactionTargetTokens > 0 {
		continuationLimit = min(continuationLimit, a.CompactionTargetTokens)
	}
	// A model change needs a checkpoint that fits the new route, not one
	// smaller than a short source.
	if beforeTokens > 0 && trigger != CompactionTriggerHandoff {
		continuationLimit = min(continuationLimit, beforeTokens)
	}
	fixed := estimateCanonicalRequest(msgs[:1], tools, targetModel)
	note := a.checkpointNote(requestID, trigger)
	noteTokens := 0
	if note != nil {
		noteTokens = provider.EstimateMessageTokens(*note, targetModel)
	}
	checkpointBudget := continuationLimit - fixed - noteTokens - 1
	if checkpointBudget < 1 {
		return compactOutcome{ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
				AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model},
			errors.New("target context has insufficient room for a checkpoint after system and tool instructions")
	}
	continuity, err := a.continuityMessage(ctx, true)
	if err != nil {
		return compactOutcome{}, err
	}
	checkpointBudget -= provider.EstimateMessageTokens(continuity, targetModel)
	if checkpointBudget < 1 {
		return compactOutcome{}, errors.New("target context has insufficient room for complete guidance, runtime continuity, and a checkpoint")
	}
	main := a.NativeCompactionProvider
	if main == nil && (trigger == CompactionTriggerManual || trigger == CompactionTriggerLoopEnd) && targetModel == a.Model {
		main = a.Provider
	}
	if a.portableOnly || NeedsHandoff(msgs, main, targetModel) {
		// The target connection did not write this context. It neither
		// compacts it natively nor writes its portable checkpoint.
		main = nil
	}
	var fallback string
	var fallbackChanged, transient bool
	explicit := trigger == CompactionTriggerManual || trigger == "requested"
	if explicit {
		a.checkpointRoute.clear(main)
	}
	explicit = explicit && !a.ManualFollowsWriter
	// The user's /compact is Errand's in every agent state, unless the user
	// lets the automatic rule choose. When Errand cannot run it follows the automatic rule, which
	// tries the provider only while it holds the conversation in its cache.
	errandUnavailable := explicit && a.CompactionConfigError != nil
	warm := (!explicit || errandUnavailable) && ProviderCompactionWorthwhile(main, targetModel, msgs)
	rejection := a.checkpointRoute.current(main)
	if main != nil && main.UsesNativeCompaction() && rejection == nil && warm {
		owner := a.checkpointWriter(main, targetModel)
		owner.MaxOutputTokens = a.CompactionTargetOutput
		owner.compactionWriter = compactionWriterNative
		// Reading the checkpoint back is a normal request of the serving model,
		// so it gets that model's normal response allowance. Hidden reasoning
		// shares the allowance; the instructions never offer more text space
		// than the request can return.
		limit := owner.outputTokenLimit(ctxWindow, 0)
		textBudget := min(checkpointBudget, limit)
		stage := func(label string) {
			data := owner.compactionEventData(requestID, trigger, role, 1, 0, beforeTokens, 0, ctxWindow)
			data["stage_name"], data["stage_label"] = label, label
			emit(AgentEvent{Type: "context_compaction_stage", Data: data})
		}
		emit(AgentEvent{Type: "context_compaction_started", Data: owner.compactionEventData(requestID, trigger, role, 0, 0, beforeTokens, 0, ctxWindow)})
		if errandUnavailable {
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": errandUnavailableProviderNotice}})
		}
		ticket := provider.NewMessageID()
		probe, question := rootprompt.CompactionChallenge(ticket)
		common := rootprompt.CompactionCommon(role, compactionHumanManifest(msgs[1:], role, targetModel, 1024), continuity.ContentString())
		instructions := func(space int) string {
			return common + "\n\n" + rootprompt.CompactionStageInstruction(role, rootprompt.CombinedCompactionStage(), space, rootprompt.InitialCompactionDirective())
		}
		directive := instructions(textBudget)
		var usage provider.TokenUsage
		opts := []provider.ClientOption{provider.WithMediaSource(msgs, owner.MediaReadPolicy.ReplayPreview, nil)}
		if a.testHTTPClient != nil {
			opts = append(opts, provider.WithHTTPClient(a.testHTTPClient))
		}
		var checkpoint string
		validate := func(text string) error {
			sections, missing := rootprompt.ParseCombinedCompaction(text)
			if len(missing) != 0 {
				return errors.New("the provider returned an incomplete handoff; the original conversation was kept")
			}
			xml, e := rootprompt.BuildContextCheckpoint(role, sections)
			if e != nil {
				return e
			}
			checkpoint, e = validateContextCheckpoint(xml, role, checkpointBudget)
			return e
		}
		r, e := main.NativeCheckpoint(ctx, provider.NativeCheckpointRequest{InputTokens: beforeTokens, Boundary: a.boundaryTurn, Receipt: a.thresholdReceipt, ValidatePortable: validate, Owner: string(a.AgentID), Model: targetModel, Messages: msgs, Tools: tools, Limit: limit, Directive: directive, Verify: directive, Shorter: instructions(max(1, textBudget/2)), ProbeAnswer: ticket, ProbeSource: probe, ProbeQuestion: question, Stage: stage, Usage: func(kind string, u provider.TokenUsage, ok bool) {
			usage = usage.Add(u)
			owner.emitCompactionUsage(emit, u, provider.NewMessageID(), requestID, trigger, role, kind, false, ok)
		}}, opts...)
		if errors.As(e, &rejection) {
			a.checkpointRoute.remember(main, rejection)
			fallbackChanged = true
		} else if e != nil {
			if a.logger != nil {
				a.logger.Warn("COMPACT", "native_failed", "model", targetModel, "error", CompactionErrorText(e))
			}
			return compactOutcome{AccountID: main.AccountID, ProviderID: main.ID, ModelID: targetModel, Usage: usage, Writer: compactionWriterNative}, &nativeCheckpointError{e}
		} else if r.Turn {
			return compactOutcome{turn: true, receipt: r.Receipt, Usage: usage, AccountID: main.AccountID, ProviderID: main.ID, ModelID: targetModel, Writer: compactionWriterNative}, nil
		} else if r.Fallback == "" {
			r.Message.Content = provider.TextContent(checkpoint)
			finished, finishErr := a.finishCheckpoint(ctx, msgs, tools, r.Message, targetModel, continuationLimit, fixed, compactOutcome{Usage: usage, ContextWindow: ctxWindow, RequestID: requestID, SourceTokens: beforeTokens, Role: role, Trigger: trigger, AccountID: main.AccountID, ProviderID: main.ID, ModelID: targetModel, Writer: compactionWriterNative})
			if finishErr != nil {
				return finished, &nativeCheckpointError{finishErr}
			}
			return finished, nil
		} else {
			fallback, fallbackChanged, transient = r.Fallback, r.Changed, r.Transient
		}
	}
	if a.thresholdReceipt != nil {
		// Native export did not finish. Extract all canonical input and the real
		// round, not another attempt at the same seal or stored response ID.
		source = provider.FilterReplayMessages(source, nil)
		for i := range source {
			source[i].ResponseReference = nil
		}
	}

	if rejection != nil {
		if main.CompactionMethod() == provider.CompactionProviderOnly || a.CompactionConfigError != nil || a.Model == "" || provider.SameConnection(main, a.Provider) {
			return compactOutcome{AccountID: main.AccountID, ProviderID: main.ID, ModelID: targetModel, ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role}, &nativeCheckpointError{rejection}
		}
		fallback = rejection.Reason()
		// This is the only eligible writer. Preserve the native verdict if it
		// fails; the capacity fallback must not return to the rejected account.
		defer func() {
			if outcomeErr != nil && ctx.Err() == nil {
				a.logger.Warn("COMPACT", "distinct_writer_failed", "error", outcomeErr.Error())
				outcomeErr = &nativeCheckpointError{rejection}
			}
		}()
	} else if writer := a.servingWriter(main, targetModel, beforeTokens, min(8192, checkpointBudget), transient, servedContext(msgs, main, targetModel), explicit); writer != nil {
		if fallbackChanged {
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": fallback + " The agent's model writes the checkpoint."}})
		} else if a.CompactionConfigError != nil && (explicit || main.CompactionMethod() != provider.CompactionProviderOnly) {
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": errandUnavailableNotice}})
		}
		return writer.compactSource(ctx, msgs, source, tools, requestID, beforeTokens, trigger, emit)
	}
	if fallback != "" {
		// The row now names this writer.
		data := a.compactionEventData(requestID, trigger, role, 1, 0, beforeTokens, 0, ctxWindow)
		data["stage_name"], data["stage_label"] = "", ""
		emit(AgentEvent{Type: "context_compaction_stage", Data: data})
		if a.logger != nil {
			a.logger.Info("COMPACT", "native_fallback", "reason", fallback, "writer", a.compactionWriterName(), "model", a.Model)
		}
		if fallbackChanged {
			notice := fallback + " Using Errand."
			if rejection != nil {
				notice = fallback + " Errand writes the checkpoint."
			}
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": notice}})
		}
	}
	// The serving model writing its own checkpoint keeps the conversation's
	// cached prefix only with the same tools declared.
	serving := a.Model == targetModel && (main == nil || provider.SameConnection(main, a.Provider))
	if a.CompactionConfigError != nil {
		if !serving {
			return compactOutcome{}, a.CompactionConfigError
		}
		if NeedsHandoff(msgs, a.Provider, a.Model) {
			// The serving model is a new selection: it never reads another
			// route's history, even to write a checkpoint.
			return compactOutcome{}, errHandoffNeedsErrand
		}
		if fallback == "" && main != nil && main.CompactionMethod() != provider.CompactionProviderOnly {
			emit(AgentEvent{Type: "compaction_route_notice", Data: map[string]any{"reason": errandUnavailableNotice}})
		}
	}
	var extractionTools []provider.ToolDef
	if serving && a.Provider.Protocol().Info().ToolChoiceNone {
		extractionTools = tools
	}
	limits := a.extractionLimits()
	manifestWindow := limits.window
	if manifestWindow <= 0 {
		manifestWindow = limits.input
	}
	manifestBudget := min(2048, max(128, manifestWindow/32))
	common := provider.NewTextMessage("user", rootprompt.CompactionCommon(role, compactionHumanManifest(msgs[1:], role, targetModel, manifestBudget), continuity.ContentString()))
	common.Origin = provider.OriginCompactionRequest
	common.Visibility = provider.VisibilityContextOnly

	emit(AgentEvent{Type: "context_compaction_started", Data: a.compactionEventData(requestID, trigger, role, 0, 0, beforeTokens, 0, ctxWindow)})

	stages := rootprompt.CompactionStages()
	sections := make(map[string]string, len(stages))
	// Every request of this compaction shares one state: the stages and the
	// parts of a long source run at the same time and read the source once.
	shared := newExtractionShared()
	spent := func() provider.TokenUsage {
		shared.mu.Lock()
		defer shared.mu.Unlock()
		return shared.usage
	}
	extractor := func(stage rootprompt.CompactionStage, index, outputBudget int) *compactionExtractor {
		return &compactionExtractor{
			agent: a, ctx: ctx, emit: emit, requestID: requestID, trigger: trigger, role: role,
			stage: stage, stageIndex: index, beforeTokens: beforeTokens, targetWindow: ctxWindow,
			system: msgs[0], common: common, tools: extractionTools, limits: limits, outputBudget: outputBudget,
			shared: shared,
		}
	}
	failed := func(stage string, index, completed, retry int) compactOutcome {
		return compactOutcome{Usage: spent(), ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role,
			StageName: stage, StageIndex: index, Completed: completed, RetryAttempt: retry,
			AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model}
	}
	if !limits.sectioned {
		// One request reads the source once and writes every section; any
		// section it misses is extracted on its own below.
		combined := rootprompt.CombinedCompactionStage()
		x := extractor(combined, 0, checkpointBudget-1)
		x.progress("Writing", 0, nil)
		text, combinedErr := x.request(source, rootprompt.InitialCompactionDirective())
		if ctx.Err() != nil {
			return failed("", 0, 0, 0), ctx.Err()
		}
		_, tooLarge := provider.RequestTooLarge(combinedErr, 0)
		switch {
		case combinedErr == nil:
			parsed, missing := rootprompt.ParseCombinedCompaction(text)
			maps.Copy(sections, parsed)
			if len(missing) > 0 {
				limits.recordSectioned()
			}
		case compactionModelUnavailable(combinedErr):
			// An unavailable connection would fail every section the same way.
			return failed(combined.Label, 1, 0, x.retryAttempt()), fmt.Errorf("%s: %w", combined.Name, combinedErr)
		case !tooLarge && !provider.TimedOut(combinedErr) && !errors.Is(combinedErr, errNoCheckpoint):
			// An over-advertised output cap or a rejected request shape:
			// extract one section at a time from the same notes. A limit the
			// adaptation could not meet is not evidence against one request.
			limits.recordSectioned()
		}
	}
	var missing []int
	remaining := checkpointBudget - 1
	for index, stage := range stages {
		if sections[stage.Name] == "" {
			missing = append(missing, index)
		} else {
			remaining -= provider.EstimateTokens(sections[stage.Name], targetModel)
		}
	}
	if len(missing) > 0 {
		shared.completed = len(sections)
		if remaining <= 0 {
			first := missing[0]
			return failed(stages[first].Label, first+1, first, 0), errors.New("extracted checkpoint consumed the continuation context budget")
		}
		texts, failedAt, stageErr := extractSections(ctx, source, missing, func(stageCtx context.Context, index, budget int) *compactionExtractor {
			x := extractor(stages[index], index, budget)
			x.ctx = stageCtx
			return x
		}, remaining, targetModel)
		if stageErr != nil {
			return failed(stages[failedAt].Label, failedAt+1, shared.completed, extractor(stages[failedAt], failedAt, 0).retryAttempt()),
				fmt.Errorf("%s stage: %w", stages[failedAt].Name, stageErr)
		}
		for _, index := range missing {
			sections[stages[index].Name] = texts[index]
		}
	}
	aggregate := spent()

	checkpoint, err := rootprompt.BuildContextCheckpoint(role, sections)
	if err != nil {
		return compactOutcome{Usage: aggregate, ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role, StageIndex: len(stages), Completed: len(stages), AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model}, err
	}
	checkpoint, err = validateContextCheckpoint(checkpoint, role, checkpointBudget)
	if err != nil {
		return compactOutcome{Usage: aggregate, ContextWindow: ctxWindow, RequestID: requestID, Trigger: trigger, Role: role, StageIndex: len(stages), Completed: len(stages), AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model}, err
	}

	checkpointMsg := provider.NewTextMessage("user", checkpoint)
	checkpointMsg.InternalID = provider.NewMessageID()
	checkpointMsg.Origin = provider.OriginCheckpoint
	checkpointMsg.Visibility = provider.VisibilityContextOnly
	return a.finishCheckpoint(ctx, msgs, tools, checkpointMsg, targetModel, continuationLimit, fixed, compactOutcome{Usage: aggregate, SourceTokens: beforeTokens, ContextWindow: ctxWindow, RequestID: requestID, Role: role, Trigger: trigger, AccountID: a.Provider.AccountID, ProviderID: a.Provider.ID, ModelID: a.Model})
}

const (
	errandUnavailableNotice         = "Errand cannot compact with its current settings. The agent's model writes the checkpoint."
	errandUnavailableProviderNotice = "Errand cannot compact with its current settings. The provider compacts the conversation."
)

// ProviderCompactionWorthwhile reports whether an automatic checkpoint of
// msgs tries the provider's own compaction. It is worth its price only while
// the provider holds the conversation in its cache. After a change of model
// or connection, or before any output, the cache is empty: a cold native
// request sent 491,798 uncached tokens to a new model. Then the cheaper
// portable writer, usually Errand, writes the checkpoint. Provider only is
// the user's explicit choice of the native route. A /compact asks only with
// Agent.ManualFollowsWriter.
// A context another route wrote is never sent to this provider, whatever the
// setting: it needs an Errand handoff first.
func ProviderCompactionWorthwhile(main *provider.Provider, model string, msgs []provider.ChatMessage) bool {
	if main == nil || NeedsHandoff(msgs, main, model) {
		return false
	}
	return main.CompactionMethod() == provider.CompactionProviderOnly || servedContext(msgs, main, model)
}

// servedContext reports whether connection and model wrote the latest model
// output in msgs. Only then can the provider have this prefix in its cache.
// After a change of model or connection, or before any output, it cannot.
func servedContext(msgs []provider.ChatMessage, connection *provider.Provider, model string) bool {
	if connection == nil {
		return false
	}
	for _, m := range slices.Backward(msgs) {
		if m.ReplayScope != "" {
			return m.ReplayScope == connection.ReplayScope() && m.ReplaySourceModel == model
		}
	}
	return false
}

// servingWriter returns the serving model as the portable checkpoint writer,
// or nil when the configured compaction model writes it. The user's /compact
// (human) is Errand's; the serving model writes it only when Errand cannot
// run. Otherwise Provider only never charges another model, and Auto uses the
// serving model when Errand cannot run or when it is cheaper: with its
// observed cache share when it wrote this context (warm), with no cached input
// otherwise. It does not use it right after an outage of that route.
func (a *Agent) servingWriter(main *provider.Provider, model string, source, output int, afterOutage, warm, human bool) *Agent {
	if main == nil || a.portableOnly || provider.SameConnection(main, a.Provider) && a.Model == model {
		return nil
	}
	if human && a.CompactionConfigError == nil {
		return nil
	}
	switch main.CompactionMethod() {
	case provider.CompactionErrandOnly:
		return nil
	case provider.CompactionProviderOnly:
	default:
		window := main.ContextWindow(model)
		fits := window > 0 && source+output < window-contextSafetyReserve(window)
		cached := 0.0
		if warm {
			cached = a.servingCacheRatio
		}
		if a.CompactionConfigError == nil && (afterOutage || !fits || !servingCheckpointCheaper(main, model, a.Provider, a.Model, source, output, cached)) {
			return nil
		}
	}
	w := a.checkpointWriter(main, model)
	w.AgentID, w.TurnGeneration, w.Depth, w.ParentID = a.AgentID, a.TurnGeneration, a.Depth, a.ParentID
	w.WorkDir, w.AsyncMgr, w.SubAgentMgr = a.WorkDir, a.AsyncMgr, a.SubAgentMgr
	w.ContinuationContext, w.LatestHumanTurnState, w.WorkingTree = a.ContinuationContext, a.LatestHumanTurnState, a.WorkingTree
	w.guidance, w.GuidanceCacheLoad, w.GuidanceCacheStore = a.guidance, a.GuidanceCacheLoad, a.GuidanceCacheStore
	w.reportPublished, w.MaxRetries, w.FilteredTools, w.Ctx = a.reportPublished, a.MaxRetries, a.FilteredTools, a.Ctx
	w.testHTTPClient, w.compactionRetryDelay = a.testHTTPClient, a.compactionRetryDelay
	w.CompactionTargetModel, w.CompactionTargetWindow, w.CompactionTargetTokens = a.CompactionTargetModel, a.CompactionTargetWindow, a.CompactionTargetTokens
	w.CompactionRetentionTokens, w.CompactionAgentProfile = a.CompactionRetentionTokens, a.CompactionAgentProfile
	w.MaxOutputTokens = a.CompactionTargetOutput
	w.portableOnly = true
	return w
}

// nativeCheckpointError means there is no further writer for this checkpoint.
// The original cause stays available to run recovery.
type nativeCheckpointError struct{ error }

func (e *nativeCheckpointError) Unwrap() error { return e.error }

// checkpointRoute retains account evidence for this attempt, not a model
// capability. A preparation worker can finish beside the main request.
type checkpointRoute struct {
	mu        sync.Mutex
	account   *provider.Provider
	rejection *provider.AccountRejection
}

func (r *checkpointRoute) remember(account *provider.Provider, rejection *provider.AccountRejection) {
	if r == nil {
		return
	}
	r.mu.Lock()
	r.account, r.rejection = account, rejection
	r.mu.Unlock()
}

func (r *checkpointRoute) clear(account *provider.Provider) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if provider.SameConnection(r.account, account) {
		r.account, r.rejection = nil, nil
	}
}

// current releases the verdict at the provider's advised time. No time is
// invented when the provider gave none.
func (r *checkpointRoute) current(account *provider.Provider) *provider.AccountRejection {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.rejection == nil || !provider.SameConnection(r.account, account) {
		return nil
	}
	if until := r.rejection.RecheckAt; !until.IsZero() && !time.Now().Before(until) {
		r.account, r.rejection = nil, nil
	}
	return r.rejection
}

func (a *Agent) checkpointNote(id, trigger string) *provider.ChatMessage {
	if a.CompactionNote == nil || id == "" || (trigger != "requested" && trigger != CompactionTriggerManual) {
		return nil
	}
	text := a.CompactionNote(id)
	if text == "" {
		return nil
	}
	note := provider.NewTextMessage("user", rootprompt.CheckpointNote(text))
	note.InternalID, note.Origin, note.Visibility = provider.NewMessageID(), provider.OriginCheckpointNote, provider.VisibilityContextOnly
	return &note
}

func (a *Agent) finishCheckpoint(ctx context.Context, msgs []provider.ChatMessage, tools []provider.ToolDef, checkpointMsg provider.ChatMessage, targetModel string, continuationLimit, fixed int, result compactOutcome) (compactOutcome, error) {
	role := result.Role
	// Jobs and plans may settle while extraction runs. Refresh their real owners
	// before commit; these facts must survive even if every extraction omits them.
	continuity, err := a.continuityMessage(ctx, true)
	if err != nil {
		return compactOutcome{}, err
	}
	compacted := []provider.ChatMessage{checkpointMsg}
	if note := a.checkpointNote(result.RequestID, result.Trigger); note != nil {
		compacted = append(compacted, *note)
	}
	available := max(0, continuationLimit-fixed-estimateCanonicalRequest(compacted, nil, targetModel)-provider.EstimateMessageTokens(continuity, targetModel)-1)
	// Older verbatim human input is kept newest-first. An explicit setting
	// bounds it; otherwise it may be as large as the checkpoint itself, so
	// requirements stay verbatim without ever dominating the continuation.
	retention := a.CompactionRetentionTokens
	if retention <= 0 {
		retention = provider.EstimateTokens(checkpointMsg.ContentString(), targetModel)
	}
	retentionBudget := min(retention, available)
	source := withoutAnsweredDuplicates(msgs[1:])
	if slices.ContainsFunc(tools, func(tool provider.ToolDef) bool { return tool.Function.Name == "read_file" }) {
		source = withoutSentMedia(source)
	}
	// Human input before pendingFrom was already answered; from there on it
	// belongs to the turn still in progress. A child's assignment is always
	// its pending instruction set.
	pendingFrom := 0
	if role == "root" {
		running, known := false, false
		if a.LatestHumanTurnState != nil {
			state, stateKnown, stateErr := a.LatestHumanTurnState(ctx)
			if stateErr != nil {
				return compactOutcome{}, fmt.Errorf("read durable human-turn state: %w", stateErr)
			}
			running, known = state != "completed", stateKnown
		}
		pendingFrom = pendingHumanStart(source, running, known)
	}
	// The turn in progress keeps its own request and steering verbatim first:
	// they are what the agent is still doing. The retention budget bounds
	// older, answered input only; the active request may use all the space.
	pendingBudget := retentionBudget
	if role == "root" {
		pendingBudget = available
	}
	recentUsers := boundedRecentUserContext(source[pendingFrom:], role, pendingBudget, available, targetModel)
	used := 0
	for _, message := range recentUsers {
		used += provider.EstimateMessageTokens(message, targetModel)
	}
	if role == "root" {
		if history, ok := boundedAnsweredHistory(source, pendingFrom, retentionBudget, available-used, targetModel); ok {
			compacted = append(compacted, history)
			used += provider.EstimateMessageTokens(history, targetModel)
		}
	}
	// The work record is the part of the handoff no summary can lose. It takes
	// at most the checkpoint's own size or a fiftieth of the continuation,
	// whichever is larger, so it is useful beside a short summary and never
	// dominates a long one.
	var record provider.WorkRecord
	var tree *insight.WorkingTreeEvidence
	if !a.NoWorkRecord {
		record = buildWorkRecord(msgs[1:], a.WorkDir)
		if a.WorkingTree != nil {
			tree = a.WorkingTree(ctx)
		}
	}
	workBudget := min(available-used, max(provider.EstimateMessageTokens(checkpointMsg, targetModel), continuationLimit/50))
	if result.SourceTokens > 0 {
		without := estimateCanonicalRequest(slices.Concat(msgs[:1], compacted, recentUsers, []provider.ChatMessage{continuity}), tools, targetModel)
		workBudget = min(workBudget, result.SourceTokens-without-1)
	}
	if fitted, view, ok := fitWorkRecord(record, tree, workBudget, targetModel); ok && !a.NoWorkRecord {
		compacted = append(compacted, workRecordMessage(fitted, view))
	}
	compacted = append(compacted, recentUsers...)
	compacted = append(compacted, continuity)
	afterTokens := estimateCanonicalRequest(append([]provider.ChatMessage{msgs[0]}, compacted...), tools, targetModel)
	if err := ctx.Err(); err != nil {
		return result, err
	}
	if afterTokens >= continuationLimit {
		return result, fmt.Errorf("checkpoint exceeds continuation budget (%d/%d tokens)", afterTokens, continuationLimit)
	}
	if result.SourceTokens > 0 && afterTokens >= result.SourceTokens && result.Trigger != CompactionTriggerHandoff {
		return result, fmt.Errorf("compaction did not reduce active context (%d -> %d tokens)", result.SourceTokens, afterTokens)
	}
	result.Messages, result.AfterTokens = compacted, afterTokens
	return result, nil
}

func compactionEventData(requestID, trigger, role string, stage, completed, before, after, ctxWindow int) map[string]any {
	return map[string]any{
		"request_id": requestID, "trigger": trigger, "role": role,
		"stage": stage, "stage_count": len(rootprompt.CompactionStages()), "completed_stages": completed,
		"before_tokens": before, "after_tokens": after, "context_window": ctxWindow,
	}
}

func (a *Agent) compactionEventData(requestID, trigger, role string, stage, completed, before, after, ctxWindow int) map[string]any {
	data := compactionEventData(requestID, trigger, role, stage, completed, before, after, ctxWindow)
	if a != nil {
		data["writer"] = a.compactionWriterName()
	}
	if a != nil && a.Provider != nil {
		data["account_id"] = a.Provider.AccountID
		data["provider_id"] = a.Provider.ID
		data["provider_name"] = a.Provider.Name
		data["model_id"] = a.Model
	}
	return data
}

func (a *Agent) emitCompactionUsage(emit func(AgentEvent), usage provider.TokenUsage, requestID, operationID, trigger, role, stage string, partial, succeeded bool) {
	if emit == nil || !succeeded && usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
		return
	}
	outcome := accounting.Interrupted
	if succeeded {
		outcome = accounting.Succeeded
	}
	turnCost, costKnown, costSource := a.Provider.DispatchRate(a.Model).Cost(usage.PromptTokens, usage.CompletionTokens, usage.PromptTokensCached, usage.PromptTokensWritten, usage.ServiceTier)
	if usage.PromptTokens == 0 && usage.CompletionTokens == 0 {
		costKnown = false
	}
	emit(AgentEvent{Type: "usage", Data: map[string]any{
		"request_outcome": string(outcome),
		"prompt":          usage.PromptTokens, "completion": usage.CompletionTokens,
		"prompt_cached": usage.PromptTokensCached, "prompt_written": usage.PromptTokensWritten,
		"cache_read_known": usage.CacheReadKnown, "cache_write_known": usage.CacheWriteKnown,
		"reasoning": usage.ReasoningTokens, "reasoning_known": usage.ReasoningKnown,
		"reasoning_in_output": usage.ReasoningInOutput,
		"cost":                turnCost, "cost_known": costKnown, "cost_source": costSource,
		"request_id": requestID, "operation_id": operationID, "request_kind": "compaction",
		"compaction_role": role, "compaction_stage": stage, "compaction_trigger": trigger,
		"account_id":  a.Provider.AccountID,
		"provider_id": a.Provider.ID, "provider_name": a.Provider.Name, "model_id": a.Model,
		"provider": a.Provider.ID, "model": a.Model,
		"context_window": a.Provider.ContextWindow(a.Model),
		"revision":       1, "reported_at": time.Now().UnixNano(), "estimated": false,
		"partial_or_retry": partial,
	}})
}

// compactionRecoveryDelay waits at least as long as the server advised for
// cause (Retry-After, retry-after-ms or RetryInfo), like every other retry.
func (a *Agent) compactionRecoveryDelay(attempt int, cause error) time.Duration {
	if a != nil && a.compactionRetryDelay != nil {
		return retry.Clamp(a.compactionRetryDelay(attempt))
	}
	return max(retry.Exponential(attempt, time.Second, retry.MaxCooldown), provider.AdvisedRetryDelay(cause))
}

func waitCompactionRetry(ctx context.Context, delay time.Duration) error {
	return retry.Wait(ctx, delay)
}

func isRetryableCompactionError(err error) bool {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return false
	}
	if provider.IsContextWindowExceeded(err) {
		return false
	}
	var status *provider.StatusError
	var api *provider.APIError
	if errors.As(err, &status) || errors.As(err, &api) {
		return provider.Retryable(err)
	}
	return true
}

// CompactionErrorText describes a failed operation, not the attempt count
// of its last HTTP call. The extractor reports stage retries separately.
func CompactionErrorText(err error) string {
	if err == nil {
		return ""
	}
	if _, ok := errors.AsType[*provider.ExhaustedError](err); ok {
		return provider.ErrorSummary(err)
	}
	text := err.Error()
	runes := []rune(text)
	if len(runes) > 160 {
		text = string(runes[:160]) + "…"
	}
	return text
}

func retainRecentUserContext(msgs []provider.ChatMessage, role string, budget int, model string) []provider.ChatMessage {
	var selected []provider.ChatMessage
	used := 0
	for _, m := range slices.Backward(msgs) {

		keep := m.IsGenuineUserInput()
		if role == "child" && m.EffectiveOrigin() == provider.OriginAssignment {
			keep = true
		}
		if !keep {
			continue
		}
		n := provider.EstimateMessageTokens(m, model)
		if used+n > budget && len(selected) > 0 && m.EffectiveOrigin() != provider.OriginAssignment {
			break
		}
		selected = append(selected, m)
		used += n
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}
	return selected
}

// boundedRecentUserContext retains verbatim human input within budget. A
// child's latest assignment is its original instruction set rather than
// optional recent context: it may use all available continuation space and is
// left to the extracted checkpoint only when it cannot fit there at all.
func boundedRecentUserContext(messages []provider.ChatMessage, role string, budget, available int, model string) []provider.ChatMessage {
	keep := make(map[int]bool)
	if role == "child" {
		for index := len(messages) - 1; index >= 0; index-- {
			if messages[index].EffectiveOrigin() != provider.OriginAssignment {
				continue
			}
			if cost := provider.EstimateMessageTokens(messages[index], model); cost <= available {
				keep[index] = true
				budget = min(budget, available-cost)
			}
			break
		}
	}
	used := 0
	owners := make(map[string]int)
	for index := len(messages) - 1; index >= 0; index-- {
		message := messages[index]
		if keep[index] || !message.IsGenuineUserInput() {
			continue
		}
		cost := provider.EstimateMessageTokens(message, model)
		if used+cost > budget {
			continue
		}
		keep[index] = true
		used += cost
		if message.InternalID != "" {
			owners[message.InternalID] = index
		}
	}
	// Input text has priority over attachments. Keep only the exact captured
	// bundles of retained requests, newest first, never stale turn context.
	for i := len(messages) - 1; i >= 0 && len(owners) > 0 && used < budget; i-- {
		id := messages[i].ReferenceInputID()
		if owner, ok := owners[id]; !ok || i <= owner {
			continue
		}
		delete(owners, id)
		if cost := provider.EstimateMessageTokens(messages[i], model); cost <= budget-used {
			keep[i] = true
			used += cost
		}
	}
	selected := make([]provider.ChatMessage, 0, len(keep))
	for index, message := range messages {
		if keep[index] {
			selected = append(selected, message)
		}
	}
	return selected
}

// withoutAnsweredDuplicates ensures an already answered identity cannot look
// like a new turn. Do not modify the source generation that will be archived.
func withoutAnsweredDuplicates(source []provider.ChatMessage) []provider.ChatMessage {
	ids := map[string]bool{}
	for _, m := range source {
		if m.Origin == provider.OriginCheckpoint {
			for _, r := range m.AnsweredRequests {
				if r.SourceID != "" {
					ids[r.SourceID] = true
				}
			}
		}
	}
	duplicate := func(m provider.ChatMessage) bool { return m.IsGenuineUserInput() && ids[m.InternalID] }
	if len(ids) != 0 && slices.ContainsFunc(source, duplicate) {
		return slices.DeleteFunc(slices.Clone(source), duplicate)
	}
	return source
}

// withoutSentMedia names the captured files of a request instead of sending
// their pictures and documents after each compaction again. It changes only
// what the model already had: a reply comes after it. Without a captured copy
// on disk the message is the only place that has the file, so it stays.
func withoutSentMedia(source []provider.ChatMessage) []provider.ChatMessage {
	had := 0
	for i, m := range source {
		if m.Role == "assistant" {
			had = i
		}
	}
	changed := false
	for i, m := range source[:had] {
		if m.ReferenceInputID() == "" || m.Content.IsText() {
			continue
		}
		parts := m.Content.Parts()
		var kept []provider.ContentPart
		for _, part := range parts {
			if last := len(kept) - 1; part.Type != "text" && last >= 0 {
				text, path := rootprompt.SentAttachment(kept[last].Text)
				if info, err := os.Stat(path); path != "" && err == nil && info.Mode().IsRegular() {
					kept[last].Text = text
					continue
				}
			}
			kept = append(kept, part)
		}
		if len(kept) == len(parts) {
			continue
		}
		if !changed {
			source, changed = slices.Clone(source), true
		}
		// The first message is immutable under its identity.
		m.Content = provider.PartsContent(kept)
		m.InternalID = m.ReferenceInputID() + provider.SentReferencesSuffix
		source[i] = m
	}
	return source
}

// boundedAnsweredHistory considers both the previous checkpoint's requests and
// newly answered input, newest first. Charge the original words to the retention
// budget and the escaped, framed text to the continuation's remaining space.
func boundedAnsweredHistory(source []provider.ChatMessage, pendingFrom, budget, available int, model string) (provider.ChatMessage, bool) {
	available -= provider.EstimateTokens(rootprompt.AnsweredHumanRequests(nil), model)
	var kept []provider.AnsweredRequest
	consider := func(r provider.AnsweredRequest) {
		cost := provider.EstimateTokens(r.Text, model)
		if cost > budget || cost > available {
			return
		}
		// Indexes run from 1 to the number selected regardless of their order.
		wire := provider.EstimateTokens(rootprompt.AnsweredHumanRequest(len(kept)+1, r.Text), model)
		if wire > available {
			return
		}
		kept = append(kept, r)
		budget -= cost
		available -= wire
	}
	for i, m := range slices.Backward(source) {
		if m.Origin == provider.OriginCheckpoint {
			for _, r := range slices.Backward(m.AnsweredRequests) {
				consider(r)
			}
		} else if i < pendingFrom && m.IsGenuineUserInput() {
			consider(provider.AnsweredRequest{SourceID: m.InternalID, Text: m.ContentString()})
		}
	}
	if len(kept) == 0 {
		return provider.ChatMessage{}, false
	}
	slices.Reverse(kept)
	texts := make([]string, len(kept))
	for i, r := range kept {
		texts[i] = r.Text
	}
	m := provider.NewTextMessage("user", rootprompt.AnsweredHumanRequests(texts))
	m.InternalID, m.Origin, m.Visibility = provider.NewMessageID(), provider.OriginCheckpoint, provider.VisibilityContextOnly
	m.AnsweredRequests = kept
	return m, true
}

// pendingHumanStart finds the active turn's original prompt. With durable
// running state, assistant text is interim and steering is part of that turn.
// Without a turn owner, only the message order distinguishes pending input.
func pendingHumanStart(messages []provider.ChatMessage, running, known bool) int {
	if known && !running {
		return len(messages)
	}
	start := len(messages)
	for i, m := range slices.Backward(messages) {
		if m.IsGenuineUserInput() {
			start = i
			if known && m.EffectiveOrigin() == provider.OriginHuman {
				break
			}
		} else if !known && finalAnswer(m) {
			break
		}
	}
	return start
}

func finalAnswer(message provider.ChatMessage) bool {
	return message.Role == "assistant" && len(message.ToolCalls) == 0 &&
		(strings.TrimSpace(message.ContentString()) != "" || strings.TrimSpace(message.Refusal) != "")
}

func (a *Agent) Compact(
	ctx context.Context,
	active []provider.ChatMessage,
	systemPrompt string,
	emit func(AgentEvent),
) (CompactResult, error) {
	return a.CompactWithRequestID(ctx, active, systemPrompt, "", CompactionTriggerManual, emit)
}

// Session-operation compaction triggers. Both run outside a model turn:
// manual is a human /compact; loop end is Crude compacting the workspace
// Errand after its agentic loop ends.
const (
	CompactionTriggerManual  = "manual"
	CompactionTriggerLoopEnd = "loop_end"
)

func (a *Agent) CompactWithRequestID(
	ctx context.Context,
	active []provider.ChatMessage,
	systemPrompt string,
	requestID string,
	trigger string,
	emit func(AgentEvent),
) (CompactResult, error) {
	if a == nil || a.Provider == nil {
		return CompactResult{}, errors.New("agent provider is nil")
	}
	if emit == nil {
		emit = func(AgentEvent) {}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	var guidanceErr error
	systemPrompt, guidanceErr = a.loadProjectGuidance(ctx, systemPrompt)
	if guidanceErr != nil {
		return CompactResult{}, fmt.Errorf("cannot compact before reading complete project guidance: %w", guidanceErr)
	}
	a.guidance.warnOnce(emit)
	msgs := []provider.ChatMessage{{
		Role: "system", Content: provider.TextContent(systemPrompt),
		CacheControl: &provider.CacheControl{Type: "ephemeral"},
	}}
	msgs = append(msgs, active...)
	tools := toolDefsToProviderDefs(a.FilteredTools)
	if len(tools) == 0 {
		tools = allToolDefs()
	}
	targetModel := a.CompactionTargetModel
	if targetModel == "" {
		targetModel = a.Model
	}
	before := estimateCanonicalRequest(msgs, tools, targetModel)
	outcome, err := a.compactWithModel(ctx, msgs, tools, requestID, before, trigger, emit)
	if err != nil {
		return CompactResult{
			BeforeTokens: before, ContextWindow: outcome.ContextWindow, Usage: outcome.Usage,
			RequestID: outcome.RequestID, Trigger: trigger, Role: checkpointRole(a.Depth),
			StageName: outcome.StageName, StageIndex: outcome.StageIndex, Completed: outcome.Completed, RetryAttempt: outcome.RetryAttempt,
			AccountID: outcome.AccountID, ProviderID: outcome.ProviderID, ModelID: outcome.ModelID, Writer: outcome.Writer,
		}, err
	}
	audit := checkpointAudit(standaloneDecision(trigger, a.ContextCompactionPercent, before), msgs[0], outcome.Messages, tools, targetModel)
	return CompactResult{
		Audit: auditJSON(audit), Messages: outcome.Messages, BeforeTokens: before, AfterTokens: outcome.AfterTokens,
		ContextWindow: outcome.ContextWindow, Usage: outcome.Usage,
		RequestID: outcome.RequestID, Trigger: outcome.Trigger, Role: outcome.Role,
		AccountID: outcome.AccountID, ProviderID: outcome.ProviderID, ModelID: outcome.ModelID, Writer: outcome.Writer,
	}, nil
}

// combinedCompactionKey identifies a connection and model for the background
// checkpoint slot: a prepared checkpoint is adopted only on the same route.
func combinedCompactionKey(connection *provider.Provider, model string) string {
	if connection == nil {
		return model
	}
	return connection.ReplayScope() + "\x00" + connection.AccountID + "\x00" + model
}
