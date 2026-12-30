package workspace

import (
	"fmt"
	"testing"

	"crude/agent/sessiondb"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

func BenchmarkUsageSummaryCached1000Requests(b *testing.B) {
	session := NewSession("session", "root", nil, nil)
	for index := range 1000 {
		id := fmt.Sprintf("request-%d", index)
		session.usage.put(sessiondb.UsageRecord{
			RequestID: id, SessionID: "session", AgentID: "root", PromptTokens: 1000,
			CompletionTokens: 100, CostUSD: 0.001, CostKnown: true,
			ModelID: "model", CreatedAt: int64(index + 1), UpdatedAt: int64(index + 1),
		})
	}
	workspace := &Workspace{AgentMgr: agentstate.NewManager(), SessionsByAgent: map[string]*Session{"root": session}}
	workspace.AgentMgr.AddOrchestrator("root", agentstate.New("root", nil, nil))
	if _, ok := workspace.UsageSummary("root", statuscenter.UsageThisAgent); !ok {
		b.Fatal("usage fixture did not summarize")
	}
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		_, _ = workspace.UsageSummary("root", statuscenter.UsageThisAgent)
	}
}

// A usage report comes while the workspace actor holds every other agent of
// the workspace. Its cost must not grow with the age of the session.
func BenchmarkUsageReportLongSession(b *testing.B) {
	for _, requests := range []int{100, 10_000} {
		b.Run(fmt.Sprint(requests), func(b *testing.B) {
			manager := agentstate.NewManager()
			manager.AddOrchestrator("root", agentstate.New("root", nil, nil))
			w := &Workspace{AgentMgr: manager, SessionsByAgent: map[string]*Session{"root": NewSession("session", "root", nil, nil)}}
			report := func(n int) {
				if _, ok := w.RecordAgentUsage("root", map[string]any{
					"request_id": fmt.Sprintf("request-%d", n), "reported_at": int64(n + 1), "turn_generation": uint64(n/50 + 1), "prompt": 100_000, "completion": 500,
					"prompt_cached": 90_000, "cache_read_known": true, "context_prompt": 100_000, "context_window": 1_000_000, "model": "model", "cost": 0.05, "cost_known": true,
				}); !ok {
					b.Fatal("the report was refused")
				}
				_, _ = w.UsageSummary("root", statuscenter.UsageSession)
			}
			for n := range requests {
				w.SessionsByAgent["root"].usage.put(sessiondb.UsageRecord{RequestID: fmt.Sprint(n), AgentID: "root", PromptTokens: 1000, CostUSD: 0.05, CostKnown: true, ModelID: "model", CreatedAt: int64(n + 1), UpdatedAt: int64(n + 1)})
			}
			b.ReportAllocs()
			for n := requests; b.Loop(); n++ {
				report(n)
			}
		})
	}
}
