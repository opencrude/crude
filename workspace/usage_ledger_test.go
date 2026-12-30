package workspace

import (
	"fmt"
	"math/rand/v2"
	"reflect"
	"testing"

	"crude/agent/sessiondb"
	"crude/types/accounting"
	"crude/types/statuscenter"
)

// Reports arrive one by one and are revised later. The totals must be those
// that a restart reads from the saved requests, whatever the order was.
func TestUsageTotalsMatchTheSavedRequests(t *testing.T) {
	random := rand.New(rand.NewPCG(1, 2))
	pick := func(values ...string) string { return values[random.IntN(len(values))] }
	scopes := []statuscenter.UsageScope{statuscenter.UsageThisAgent, statuscenter.UsageSubtree, statuscenter.UsageSession, statuscenter.UsageAuxiliary}
	parents := map[string]string{"root": "", "child": "root", "grandchild": "child", "aux:title": "", "": ""}
	var live usageLedger
	for step := range 600 {
		id := fmt.Sprintf("request-%d", random.IntN(200))
		agent := pick("root", "root", "child", "grandchild", "aux:title", "")
		created := int64(random.IntN(50) + 1)
		if old, ok := live.records[id]; ok {
			agent = old.AgentID
			if random.IntN(4) > 0 {
				created = old.CreatedAt
			}
		}
		live.put(sessiondb.UsageRecord{
			RequestID: id, AgentID: agent, ParentAgentID: parents[agent], TurnGeneration: uint64(random.IntN(5)),
			RequestKind: pick("", "normal", "normal", "compaction", "permission_review"), Outcome: accounting.Outcome(pick("", string(accounting.Succeeded), string(accounting.Interrupted))),
			ModelID: pick("a", "b"), ProviderID: pick("p", "q"), AccountID: pick("one", "two"),
			PromptTokens: random.IntN(1000), CompletionTokens: random.IntN(100), CachedTokens: random.IntN(1100), CacheReadKnown: random.IntN(5) > 0,
			CacheWriteTokens: random.IntN(10), CacheWriteKnown: random.IntN(5) > 0, ReasoningTokens: random.IntN(10), ReasoningKnown: random.IntN(5) > 0,
			ContextUsed: random.IntN(3) * 100, ContextWindow: random.IntN(2) * 1000, CostUSD: random.Float64(), CostKnown: random.IntN(5) > 0,
			CostSource: pick("", "invoice", "catalog"), Estimated: random.IntN(9) == 0, Partial: random.IntN(9) == 0, CostUpperBound: random.IntN(9) == 0,
			CreatedAt: created, UpdatedAt: int64(step),
		})
		if step%10 != 0 {
			continue
		}
		var resumed usageLedger
		for _, record := range live.records { // a map has a new order each time
			resumed.put(record)
		}
		for owner := range parents {
			for _, scope := range scopes {
				if a, b := live.summary(owner, scope), resumed.summary(owner, scope); !reflect.DeepEqual(a, b) {
					t.Fatalf("step %d, %s of %q:\nlive    %+v\nresumed %+v", step, scope, owner, a, b)
				}
			}
		}
	}
}
