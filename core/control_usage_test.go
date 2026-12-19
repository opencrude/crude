package core

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"crude/types/inspect"
	"crude/types/statuscenter"
)

// The usage view states what a provider reported: cache reads, the cache hit
// share and the cost. A value the provider did not report is absent, never 0.
func TestUsageScopeRecordReportsCacheHitAndCost(t *testing.T) {
	known := func(v int64) statuscenter.UsageValue { return statuscenter.UsageValue{Value: v, Known: true} }
	summary := statuscenter.UsageSummary{
		InputTotal: known(10_000), UncachedInput: known(2_500), CacheRead: known(7_500), Output: known(400),
		LatestCache: statuscenter.RequestCacheUsage{Present: true, InputTotal: known(4_000), Read: known(3_960)},
		Cost:        statuscenter.CostValue{USD: 0.125, Known: true, Source: "price table", Confidence: statuscenter.ConfidenceEstimated}, Requests: 3, Turns: 3, TurnsKnown: true,
		Models:     []statuscenter.ModelUsage{{ModelID: "m", ProviderID: "p", Requests: 3, Turns: 3, Cost: statuscenter.CostValue{USD: 0.125, Known: true}}},
		MeasuredAt: time.Unix(1, 0),
	}
	record := usageScopeRecord(summary)
	if record.CostConfidence != "estimated" {
		t.Fatalf("cost confidence = %q", record.CostConfidence)
	}
	if record.CacheHitPercent == nil || *record.CacheHitPercent != 75 || record.LastRequestCache == nil || *record.LastRequestCache != 99 {
		t.Fatalf("cache hit = %v, last request %v", record.CacheHitPercent, record.LastRequestCache)
	}
	if record.CostUSD == nil || *record.CostUSD != 0.125 || record.CostSource != "price table" || len(record.Models) != 1 {
		t.Fatalf("cost %v from %q, models %+v", record.CostUSD, record.CostSource, record.Models)
	}
	raw, _ := json.Marshal(usageScopeRecord(statuscenter.UsageSummary{InputTotal: known(10), Requests: 1}))
	for _, absent := range []string{"cache_read_tokens", "cache_hit_percent", "cost_usd", "output_tokens"} {
		if strings.Contains(string(raw), absent) {
			t.Fatalf("an unreported %s is shown as a value: %s", absent, raw)
		}
	}
}

// The view lists each open agent's rollups and says when saved totals are
// not available, instead of returning an empty, healthy-looking page.
func TestUsageRecordsListAgentsAndExplainMissingTotals(t *testing.T) {
	var out inspect.Observation
	var kinds []string
	add := func(kind, id string, value any, labels ...string) {
		kinds = append(kinds, kind+":"+id)
		out.Records = append(out.Records, inspectionRecord(kind, id, value))
	}
	usage := &usageInspection{agents: []agentUsageRecord{{AgentID: "agent-1", Label: "Tomasz", Scopes: map[string]usageScope{"agent": {Requests: 2}}}}}
	usageRecords(t.Context(), usage, &out, add)
	if len(kinds) != 1 || kinds[0] != "agent_usage:agent-1" {
		t.Fatalf("records = %v", kinds)
	}
	notes := strings.Join(out.Notes, "\n")
	if !strings.Contains(notes, "cache_hit_percent") || !strings.Contains(notes, "Saved-session totals are unavailable") {
		t.Fatalf("notes do not explain the values: %s", notes)
	}
}
