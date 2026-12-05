package workspace

import (
	"maps"
	"sort"
	"strings"
	"time"

	"crude/agent/sessiondb"
	"crude/types/accounting"
	"crude/types/statuscenter"
)

type usageCacheKey struct {
	agentID string
	scope   statuscenter.UsageScope
}

// contextCheckpoint is an estimate of the adopted context, not a usage record
// for the request that wrote it. Only a committed boundary supplies it.
type contextCheckpoint struct {
	at             time.Time
	tokens, window int
}

func (s *Session) rememberContextCheckpoint(agentID string, checkpoint contextCheckpoint) {
	if checkpoint.tokens <= 0 || checkpoint.at.IsZero() {
		return
	}
	s.usageMu.Lock()
	defer s.usageMu.Unlock()
	if !checkpoint.at.After(s.contextCheckpoints[agentID].at) {
		return
	}
	if s.contextCheckpoints == nil {
		s.contextCheckpoints = make(map[string]contextCheckpoint)
	}
	s.contextCheckpoints[agentID] = checkpoint
}

func (s *Session) restoreContextCheckpoints(agentID string, records []sessiondb.CompactionRecord) {
	for _, record := range records {
		if record.State == sessiondb.CompactionCompleted && (record.AgentID == agentID || record.AgentID == s.SessionID) {
			s.rememberContextCheckpoint(agentID, contextCheckpoint{at: record.EndedAt, tokens: record.AfterTokens, window: record.ContextWindow})
		}
	}
}

func (w *Workspace) recordContextCheckpoint(agentID string, data any) {
	fields, _ := data.(map[string]any)
	committedAt, _ := fields["committed_at"].(int64)
	tokens, _ := fields["after_tokens"].(int)
	window, _ := fields["context_window"].(int)
	if committedAt > 0 {
		if s := w.sessionForAgent(agentID); s != nil {
			s.rememberContextCheckpoint(agentID, contextCheckpoint{at: time.Unix(0, committedAt), tokens: tokens, window: window})
		}
	}
}

func (p contextCheckpoint) project(summary statuscenter.UsageSummary) statuscenter.UsageSummary {
	if !p.at.After(summary.MeasuredAt) {
		return summary
	}
	summary.ContextCheckpoint = true
	summary.ContextUsed = knownUsage(int64(p.tokens), true, true)
	// The planning window applies to the destination of the checkpoint, not
	// its writer. Keep the last request's route-bound limit only when it
	// agrees; the view also checks that the route is still selected.
	if summary.ContextLimit.Value != int64(p.window) {
		summary.ContextLimit = statuscenter.UsageValue{}
	}
	summary.MeasuredAt = p.at
	return summary
}

func (w *Workspace) recordAgentUsage(agentID string, data any) (statuscenter.UsageSummary, bool) {
	sess := w.sessionForAgent(agentID)
	if sess == nil {
		return statuscenter.UsageSummary{}, false
	}
	parentID := ""
	if node := w.AgentMgr.Node(agentID); node != nil && node.Parent != nil {
		parentID = node.Parent.ID
	}
	record, ok := sessiondb.UsageRecordFromEvent(data, sess.SessionID, agentID, parentID, "")
	if !ok {
		return statuscenter.UsageSummary{}, false
	}
	sess.usageMu.Lock()
	if sess.usageRecords == nil {
		sess.usageRecords = make(map[string]sessiondb.UsageRecord)
	}
	previous := sess.usageRecords[record.RequestID]
	if previous.UpdatedAt >= record.UpdatedAt {
		sess.usageMu.Unlock()
		return w.UsageSummary(agentID, statuscenter.UsageThisAgent)
	}
	if previous.RequestID != "" {
		record.CreatedAt = previous.CreatedAt // order requests, not later revisions
	}
	if previous.Outcome.Known() {
		record.Outcome = previous.Outcome
	}
	sess.usageRecords[record.RequestID] = record
	sess.usageCache = make(map[usageCacheKey]statuscenter.UsageSummary)
	sess.usageVersion++
	sess.usageMu.Unlock()
	if w.registryCostWriter != nil && sess.SessionID != "" {
		total, _ := w.UsageSummary(agentID, statuscenter.UsageSession)
		w.registryCostWriter.Enqueue(sess.SessionID, total.Cost.USD)
	}
	return w.UsageSummary(agentID, statuscenter.UsageThisAgent)
}

// UsageSummary returns one explicitly scoped, non-overlapping rollup.
func (w *Workspace) UsageSummary(agentID string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool) {
	sess := w.sessionForAgent(agentID)
	if sess == nil {
		return statuscenter.UsageSummary{}, false
	}
	cacheKey := usageCacheKey{agentID: agentID, scope: scope}
	sess.usageMu.RLock()
	version := sess.usageVersion
	checkpoint := sess.contextCheckpoints[agentID]
	if scope == statuscenter.UsageAuxiliary {
		checkpoint = contextCheckpoint{}
	}
	if cached, exists := sess.usageCache[cacheKey]; exists {
		sess.usageMu.RUnlock()
		return checkpoint.project(cached), cached.Requests > 0
	}
	records := make(map[string]sessiondb.UsageRecord, len(sess.usageRecords))
	maps.Copy(records, sess.usageRecords)
	sess.usageMu.RUnlock()
	selected := make(map[string]bool)
	switch scope {
	case statuscenter.UsageSession:
		for id := range records {
			selected[id] = true
		}
	case statuscenter.UsageSubtree:
		parents := make(map[string]string)
		for _, record := range records {
			parents[record.AgentID] = record.ParentAgentID
		}
		for id, record := range records {
			seen := make(map[string]bool)
			for owner := record.AgentID; owner != "" && !seen[owner]; owner = parents[owner] {
				if owner == agentID {
					selected[id] = true
					break
				}
				seen[owner] = true
			}
		}
	case statuscenter.UsageAuxiliary:
		for id, record := range records {
			selected[id] = record.AgentID == "" || len(record.AgentID) >= 4 && record.AgentID[:4] == "aux:"
		}
	default:
		for id, record := range records {
			selected[id] = record.AgentID == agentID
		}
	}

	var scoped []sessiondb.UsageRecord
	type modelKey struct{ model, provider, account string }
	models := make(map[modelKey][]sessiondb.UsageRecord)
	for id, record := range records {
		if selected[id] {
			scoped = append(scoped, record)
		}
	}
	// Stable accumulation order keeps live and rehydrated monetary totals
	// identical even though their request maps have different iteration orders.
	sort.Slice(scoped, func(i, j int) bool { return scoped[i].RequestID < scoped[j].RequestID })
	for _, record := range scoped {
		key := modelKey{record.ModelID, record.ProviderID, record.AccountID}
		models[key] = append(models[key], record)
	}
	summary := summarizeUsage(scoped, agentID, scope)
	for key, records := range models {
		model := summarizeUsage(records, agentID, scope)
		summary.Models = append(summary.Models, statuscenter.ModelUsage{ModelID: key.model, ProviderID: key.provider, AccountID: key.account, Turns: model.Turns, TurnsKnown: model.TurnsKnown, AgentTurns: model.AgentTurns, Requests: model.Requests, Cost: model.Cost})
	}
	sort.Slice(summary.Models, func(i, j int) bool {
		a, b := summary.Models[i], summary.Models[j]
		if a.ProviderID != b.ProviderID {
			return a.ProviderID < b.ProviderID
		}
		if a.ModelID != b.ModelID {
			return a.ModelID < b.ModelID
		}
		return a.AccountID < b.AccountID
	})
	sess.usageMu.Lock()
	if sess.usageCache == nil {
		sess.usageCache = make(map[usageCacheKey]statuscenter.UsageSummary)
	}
	if version == sess.usageVersion {
		sess.usageCache[cacheKey] = summary
	}
	sess.usageMu.Unlock()
	return checkpoint.project(summary), summary.Requests > 0
}

func summarizeUsage(records []sessiondb.UsageRecord, agentID string, scope statuscenter.UsageScope) statuscenter.UsageSummary {
	summary := statuscenter.UsageSummary{Scope: scope, TurnsKnown: true}
	type turnKey struct {
		agent      string
		generation uint64
	}
	turns := make(map[turnKey]bool)
	allCostKnown, allCacheReadKnown, allCacheWriteKnown, allReasoningKnown := true, true, true, true
	anyEstimated, anyPartial, anyUpper, anyCostEstimated := false, false, false, false
	costSource := ""
	var latest int64
	var latestID string
	var latestNormal sessiondb.UsageRecord
	for _, record := range records {
		if record.Outcome == accounting.Succeeded {
			summary.Turns++
		}
		summary.TurnsKnown = summary.TurnsKnown && record.Outcome.Known()
		if record.TurnGeneration != 0 && (record.RequestKind == "normal" || record.RequestKind == "") && record.AgentID != "" && !strings.HasPrefix(record.AgentID, "aux:") {
			turns[turnKey{record.AgentID, record.TurnGeneration}] = true
		}
		summary.Requests++
		summary.InputTotal.Value += int64(record.PromptTokens)
		readKnown := cacheReadKnown(record)
		if readKnown {
			summary.CacheRead.Value += int64(record.CachedTokens)
		}
		if record.CacheWriteKnown {
			summary.CacheWrite.Value += int64(record.CacheWriteTokens)
		}
		summary.Output.Value += int64(record.CompletionTokens)
		summary.Reasoning.Value += int64(record.ReasoningTokens)
		if record.CostKnown {
			summary.Cost.USD += record.CostUSD
		}
		allCostKnown = allCostKnown && record.CostKnown
		allCacheReadKnown = allCacheReadKnown && readKnown
		allCacheWriteKnown = allCacheWriteKnown && record.CacheWriteKnown
		allReasoningKnown = allReasoningKnown && record.ReasoningKnown
		anyEstimated = anyEstimated || record.Estimated
		anyPartial = anyPartial || record.Partial
		anyUpper = anyUpper || record.CostUpperBound
		// Catalog rates and cache writes priced without a write rate are
		// estimates, not invoices.
		anyCostEstimated = anyCostEstimated || strings.Contains(record.CostSource, "catalog") || strings.Contains(record.CostSource, "priced as input")
		if costSource == "" {
			costSource = record.CostSource
		} else if record.CostSource != "" && record.CostSource != costSource {
			costSource = "mixed"
		}
		if record.AgentID == agentID && (record.RequestKind == "normal" || record.RequestKind == "") &&
			(latestNormal.RequestID == "" || record.CreatedAt > latestNormal.CreatedAt ||
				record.CreatedAt == latestNormal.CreatedAt && record.RequestID > latestNormal.RequestID) {
			latestNormal = record
		}
		// Order by the original report, not by a later billing revision of a
		// request. Only this agent's request can supersede its checkpoint.
		if record.AgentID == agentID && record.RequestKind != "compaction" && record.RequestKind != "permission_review" && record.ContextUsed > 0 &&
			(record.CreatedAt > latest || record.CreatedAt == latest && record.RequestID > latestID) {
			latest = record.CreatedAt
			latestID = record.RequestID
			summary.ContextUsed = knownUsage(int64(record.ContextUsed), record.ContextUsed > 0, record.Estimated)
			summary.ContextLimit = knownUsage(int64(record.ContextWindow), record.ContextWindow > 0, false)
			summary.ModelID, summary.ProviderID = record.ModelID, record.ProviderID
			summary.AccountID = record.AccountID
			summary.MeasuredAt = time.Unix(0, record.CreatedAt)
			summary.ReasoningInOut = record.ReasoningInOutput
		}
	}
	summary.AgentTurns = len(turns)
	confidence := usageConfidence(anyEstimated, anyPartial)
	hasUsage := summary.Requests > 0
	summary.InputTotal = usageValue(summary.InputTotal.Value, hasUsage, confidence)
	summary.Output = usageValue(summary.Output.Value, hasUsage, confidence)
	summary.CacheRead = usageValue(summary.CacheRead.Value, hasUsage && allCacheReadKnown, confidence)
	summary.CacheWrite = usageValue(summary.CacheWrite.Value, hasUsage && allCacheWriteKnown, confidence)
	summary.Reasoning = usageValue(summary.Reasoning.Value, hasUsage && allReasoningKnown, confidence)
	if summary.CacheRead.Known {
		summary.UncachedInput = usageValue(summary.InputTotal.Value-summary.CacheRead.Value, true, confidence)
	}
	if latestNormal.RequestID != "" {
		confidence := usageConfidence(latestNormal.Estimated, latestNormal.Partial)
		summary.LatestCache = statuscenter.RequestCacheUsage{
			Present:    true,
			InputTotal: usageValue(int64(latestNormal.PromptTokens), true, confidence),
			Read:       usageValue(int64(latestNormal.CachedTokens), cacheReadKnown(latestNormal), confidence),
		}
	}
	summary.Cost.Known = allCostKnown
	summary.Cost.Source = costSource
	summary.Cost.Confidence = confidence
	if anyCostEstimated && summary.Cost.Confidence == statuscenter.ConfidenceMeasured {
		summary.Cost.Confidence = statuscenter.ConfidenceEstimated
	}
	if !allCostKnown {
		summary.Cost.Confidence = statuscenter.ConfidencePartial
	}
	if anyUpper && allCostKnown {
		summary.Cost.Confidence = statuscenter.ConfidenceUpperBound
	}
	return summary
}

// Validate each read against its own inclusive input total before adding it.
func cacheReadKnown(record sessiondb.UsageRecord) bool {
	return record.CacheReadKnown && record.CachedTokens >= 0 && record.CachedTokens <= record.PromptTokens
}

func usageConfidence(estimated, partial bool) statuscenter.ValueConfidence {
	switch {
	case partial:
		return statuscenter.ConfidencePartial
	case estimated:
		return statuscenter.ConfidenceEstimated
	default:
		return statuscenter.ConfidenceMeasured
	}
}

func usageValue(value int64, known bool, confidence statuscenter.ValueConfidence) statuscenter.UsageValue {
	if !known {
		confidence = statuscenter.ConfidenceUnknown
	}
	return statuscenter.UsageValue{Value: value, Known: known, Confidence: confidence}
}

func knownUsage(value int64, known, estimated bool) statuscenter.UsageValue {
	confidence := statuscenter.ConfidenceMeasured
	if estimated {
		confidence = statuscenter.ConfidenceEstimated
	}
	return statuscenter.UsageValue{Value: value, Known: known, Confidence: confidence}
}
