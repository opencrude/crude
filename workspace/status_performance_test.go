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
		session.usageRecords[id] = sessiondb.UsageRecord{
			RequestID: id, SessionID: "session", AgentID: "root", PromptTokens: 1000,
			CompletionTokens: 100, CostUSD: 0.001, CostKnown: true,
			ModelID: "model", CreatedAt: int64(index + 1), UpdatedAt: int64(index + 1),
		}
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
