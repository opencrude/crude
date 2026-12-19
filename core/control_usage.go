package core

import (
	"context"
	"math"
	"time"

	"crude/types/inspect"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/projectstore"
)

// usageInspection is the usage view's data, captured on the actor: each open
// agent's rollups and the reader of the saved sessions' totals. The worker
// reads the saved sessions; it never touches actor-owned maps.
type usageInspection struct {
	agents []agentUsageRecord
	reader *projectstore.UsageReader
}

type agentUsageRecord struct {
	AgentID   string                `json:"agent_id"`
	Label     string                `json:"label"`
	ParentID  string                `json:"parent_id,omitempty"`
	SessionID string                `json:"session_id,omitempty"`
	Errand    bool                  `json:"errand,omitempty"`
	Model     string                `json:"selected_model,omitempty"`
	Scopes    map[string]usageScope `json:"scopes"`
}

// usageScope is one non-overlapping rollup. Values that the provider did
// not report are absent, never zero.
type usageScope struct {
	Requests         int               `json:"requests"`
	Turns            int               `json:"turns"`
	TurnsKnown       bool              `json:"turns_known"`
	CacheEstimated   bool              `json:"cache_hit_estimated,omitempty"`
	InputTokens      *int64            `json:"input_tokens,omitempty"`
	UncachedInput    *int64            `json:"uncached_input_tokens,omitempty"`
	CacheReadTokens  *int64            `json:"cache_read_tokens,omitempty"`
	CacheWriteTokens *int64            `json:"cache_write_tokens,omitempty"`
	CacheHitPercent  *float64          `json:"cache_hit_percent,omitempty"`
	LastRequestCache *float64          `json:"last_request_cache_hit_percent,omitempty"`
	OutputTokens     *int64            `json:"output_tokens,omitempty"`
	ReasoningTokens  *int64            `json:"reasoning_tokens,omitempty"`
	ContextUsed      *int64            `json:"context_used_tokens,omitempty"`
	ContextLimit     *int64            `json:"context_limit_tokens,omitempty"`
	ContextEstimated bool              `json:"context_estimated,omitempty"`
	CostUSD          *float64          `json:"cost_usd,omitempty"`
	CostSource       string            `json:"cost_source,omitempty"`
	CostConfidence   string            `json:"cost_confidence,omitempty"`
	Models           []modelUsageScope `json:"models,omitempty"`
	MeasuredAt       time.Time         `json:"measured_at,omitzero"`
}

type modelUsageScope struct {
	ModelID    string   `json:"model_id"`
	ProviderID string   `json:"provider_id,omitempty"`
	AccountID  string   `json:"account_id,omitempty"`
	Requests   int      `json:"requests"`
	Turns      int      `json:"turns"`
	CostUSD    *float64 `json:"cost_usd,omitempty"`
}

// captureUsageInspection reads every open agent's rollups on the actor. The
// rollups are cached by the usage owner, so this is a map read per scope.
func (a *actor) captureUsageInspection() *usageInspection {
	out := &usageInspection{}
	if dir := a.ws.WorkspaceDir; dir != "" {
		if a.usage == nil || a.usageDir != dir {
			a.usage, a.usageDir = projectstore.NewUsageReader(dir), dir
		}
		out.reader = a.usage
	}
	if a.ws.AgentMgr == nil {
		return out
	}
	for _, node := range a.ws.AgentMgr.AllNodes() {
		record := agentUsageRecord{AgentID: node.ID, Label: diagnosticLabel(workspace.AgentDisplayLabel(node)), Model: diagnosticLabel(node.Model), Scopes: map[string]usageScope{}}
		if node.Parent != nil {
			record.ParentID = node.Parent.ID
		}
		if session := a.ws.SessionForAgent(node.ID); session != nil {
			record.SessionID, record.Errand = session.SessionID, workspace.SessionIsErrand(session)
		}
		scopes := []statuscenter.UsageScope{statuscenter.UsageThisAgent}
		if len(node.Children) > 0 {
			scopes = append(scopes, statuscenter.UsageSubtree)
		}
		if node.Parent == nil {
			scopes = append(scopes, statuscenter.UsageSession)
		}
		for _, scope := range scopes {
			if summary, ok := a.ws.UsageSummary(node.ID, scope); ok {
				record.Scopes[string(scope)] = usageScopeRecord(summary)
			}
		}
		out.agents = append(out.agents, record)
	}
	return out
}

func usageScopeRecord(s statuscenter.UsageSummary) usageScope {
	value := func(v statuscenter.UsageValue) *int64 {
		if !v.Known {
			return nil
		}
		n := v.Value
		return &n
	}
	out := usageScope{
		Requests: s.Requests, Turns: s.Turns, TurnsKnown: s.TurnsKnown,
		InputTokens: value(s.InputTotal), UncachedInput: value(s.UncachedInput), CacheReadTokens: value(s.CacheRead), CacheWriteTokens: value(s.CacheWrite),
		OutputTokens: value(s.Output), ReasoningTokens: value(s.Reasoning), ContextUsed: value(s.ContextUsed), ContextLimit: value(s.ContextLimit),
		ContextEstimated: s.ContextCheckpoint, MeasuredAt: s.MeasuredAt,
	}
	out.CacheHitPercent, out.CacheEstimated = cachePercent(s.CacheRead, s.InputTotal)
	if s.LatestCache.Present {
		var estimated bool
		out.LastRequestCache, estimated = cachePercent(s.LatestCache.Read, s.LatestCache.InputTotal)
		out.CacheEstimated = out.CacheEstimated || estimated
	}
	if s.Cost.Known {
		cost := s.Cost.USD
		out.CostUSD, out.CostSource = &cost, diagnosticLabel(s.Cost.Source)
		switch s.Cost.Confidence {
		case statuscenter.ConfidenceMeasured:
			out.CostConfidence = "measured"
		case statuscenter.ConfidenceEstimated:
			out.CostConfidence = "estimated"
		case statuscenter.ConfidencePartial:
			out.CostConfidence = "partial"
		case statuscenter.ConfidenceUpperBound:
			out.CostConfidence = "upper_bound"
		}
	}
	for _, model := range s.Models {
		entry := modelUsageScope{ModelID: diagnosticLabel(model.ModelID), ProviderID: diagnosticLabel(model.ProviderID), AccountID: diagnosticLabel(model.AccountID), Requests: model.Requests, Turns: model.Turns}
		if model.Cost.Known {
			cost := model.Cost.USD
			entry.CostUSD = &cost
		}
		out.Models = append(out.Models, entry)
	}
	return out
}

// cachePercent is the Usage panel's cache hit, to a tenth of a percent.
func cachePercent(read, input statuscenter.UsageValue) (*float64, bool) {
	rate, estimated, ok := statuscenter.CacheHitRate(read, input)
	if !ok {
		return nil, false
	}
	percent := tenths(rate)
	return &percent, estimated
}

func tenths(percent float64) float64 { return math.Round(percent*10) / 10 }

// usageRecords adds the open agents' rollups, then the saved sessions'
// totals: the workspace, each model, each day and each session.
func usageRecords(ctx context.Context, usage *usageInspection, out *inspect.Observation, add func(kind, id string, value any, labels ...string)) {
	out.Notes = append(out.Notes, "Token counts and costs come from the provider's usage reports and Crude's price table. A missing field was not reported; it is not zero. cache_hit_percent is cache-read input divided by all input for the scope; it is absent when a count is partial, and cache_hit_estimated marks a rate from estimated counts. Scopes: agent is one agent's own requests, subtree adds its subagents, session is the whole conversation.")
	if usage == nil {
		return
	}
	for _, agent := range usage.agents {
		add("agent_usage", agent.AgentID, agent, agent.Label, agent.SessionID, agent.Model)
	}
	if usage.reader == nil {
		out.Notes = append(out.Notes, "Saved-session totals are unavailable: this workspace has no saved data folder.")
		return
	}
	report, err := usage.reader.Report(ctx)
	if err != nil {
		out.Notes = append(out.Notes, "Saved-session totals are unavailable: "+diagnosticText(err.Error()))
		return
	}
	add("workspace_usage", "workspace", map[string]any{
		"requests": report.Requests, "cost_usd": report.CostUSD, "unpriced_requests": report.UnknownCost,
		"first": unixTime(report.First), "last": unixTime(report.Last), "unreadable_sessions": report.Unreadable,
	})
	for _, model := range report.Models {
		value := map[string]any{"model_id": diagnosticLabel(model.ModelID), "provider_id": diagnosticLabel(model.ProviderID), "requests": model.Requests,
			"input_tokens": model.InputTokens, "output_tokens": model.OutputTokens, "cached_tokens": model.CachedTokens,
			"cost_usd": model.CostUSD, "unpriced_requests": model.UnknownCost, "last_used": unixTime(model.LastUsed)}
		if model.InputTokens > 0 {
			value["cache_hit_percent"] = tenths(float64(model.CachedTokens) * 100 / float64(model.InputTokens))
		}
		add("model_usage", model.ProviderID+"/"+model.ModelID, value, model.ModelID, model.ProviderID)
	}
	for _, day := range report.Days {
		add("day_usage", day.Day, day)
	}
	for _, session := range report.Sessions {
		add("session_usage", session.SessionID, map[string]any{"session_id": session.SessionID, "requests": session.Requests, "cost_usd": session.CostUSD,
			"first": unixTime(session.First), "last": unixTime(session.Last)})
	}
}

func unixTime(ns int64) any {
	if ns <= 0 {
		return nil
	}
	return time.Unix(0, ns).UTC()
}
