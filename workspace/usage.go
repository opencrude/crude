package workspace

import (
	"time"

	"crude/agent/sessiondb"
	"crude/types/statuscenter"
)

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
	previous := sess.usage.records[record.RequestID]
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
	sess.usage.put(record)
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
	sess.usageMu.RLock()
	summary, kept := sess.usage.summaries[usageCacheKey{agentID: agentID, scope: scope}]
	checkpoint := sess.contextCheckpoints[agentID]
	sess.usageMu.RUnlock()
	if !kept {
		sess.usageMu.Lock()
		summary = sess.usage.summary(agentID, scope)
		sess.usageMu.Unlock()
	}
	if scope == statuscenter.UsageAuxiliary {
		checkpoint = contextCheckpoint{}
	}
	return checkpoint.project(summary), summary.Requests > 0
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
