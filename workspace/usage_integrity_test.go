package workspace

import (
	"reflect"
	"testing"
	"time"

	"crude/agent/sessiondb"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

func TestUsageContextIsAgentLocalAndLiveEqualsPersisted(t *testing.T) {
	makeWorkspace := func() *Workspace {
		manager := agentstate.NewManager()
		manager.AddOrchestrator("root", agentstate.New("root", nil, nil))
		manager.AddSubAgent("child", "root", "child", "model", "researcher", agentstate.New("child", nil, nil))
		return &Workspace{AgentMgr: manager, SessionsByAgent: map[string]*Session{"root": NewSession("session", "root", nil, nil)}}
	}
	live, resumed := makeWorkspace(), makeWorkspace()
	events := []struct {
		agent string
		data  map[string]any
	}{
		{"root", map[string]any{"request_id": "root-request", "turn_generation": uint64(1), "reported_at": int64(100), "prompt": 100, "completion": 10, "prompt_cached": 20, "cache_read_known": true, "context_prompt": 100, "context_window": 1000, "model": "root-model", "cost": 0.1, "cost_known": true}},
		{"child", map[string]any{"request_id": "child-request", "turn_generation": uint64(1), "reported_at": int64(200), "prompt": 20, "completion": 5, "context_prompt": 20, "context_window": 200, "model": "child-model", "cost": 99.0, "cost_known": false}},
		{"root", map[string]any{"request_id": "root-compact", "request_kind": "compaction", "turn_generation": uint64(1), "reported_at": int64(250), "prompt": 500, "completion": 20, "context_prompt": 500, "context_window": 1000, "model": "root-model"}},
		{"root", map[string]any{"request_id": "cancelled", "turn_generation": uint64(2), "reported_at": int64(300), "prompt": 4, "completion": 1, "partial_or_retry": true}},
	}
	for _, event := range events {
		if _, ok := live.RecordAgentUsage(event.agent, event.data); !ok {
			t.Fatal("valid event rejected")
		}
		parent := ""
		if event.agent == "child" {
			parent = "root"
		}
		r, ok := sessiondb.UsageRecordFromEvent(event.data, "session", event.agent, parent, "")
		if !ok {
			t.Fatal("same event rejected by durable decoder")
		}
		resumed.SessionsByAgent["root"].usageRecords[r.RequestID] = r
	}
	for _, scope := range []statuscenter.UsageScope{statuscenter.UsageThisAgent, statuscenter.UsageSubtree, statuscenter.UsageSession} {
		a, _ := live.UsageSummary("root", scope)
		b, _ := resumed.UsageSummary("root", scope)
		if !reflect.DeepEqual(a, b) {
			t.Fatalf("live and resumed usage disagree for %s: live=%+v resumed=%+v", scope, a, b)
		}
		if a.ContextUsed.Value != 100 || a.ContextLimit.Value != 1000 || a.ModelID != "root-model" {
			t.Fatalf("child/error replaced latest root context in %s: %+v", scope, a)
		}
		if a.Cost.USD != 0.1 || a.Cost.Known {
			t.Fatalf("unknown price counted as known money: %+v", a.Cost)
		}
	}
}

func TestUsageRequestRevisionsInvalidateCacheWithoutDoubleCounting(t *testing.T) {
	manager := agentstate.NewManager()
	manager.AddOrchestrator("root", agentstate.New("root", nil, nil))
	w := &Workspace{AgentMgr: manager, SessionsByAgent: map[string]*Session{"root": NewSession("session", "root", nil, nil)}}
	event := map[string]any{"request_id": "request", "reported_at": int64(10), "turn_generation": uint64(1), "prompt": 100, "completion": 10, "context_prompt": 100, "context_window": 1000}
	w.RecordAgentUsage("root", event)
	w.UsageSummary("root", statuscenter.UsageThisAgent)
	event["completion"], event["reported_at"] = 20, int64(20)
	w.RecordAgentUsage("root", event)
	event["completion"], event["reported_at"] = 999, int64(15)
	w.RecordAgentUsage("root", event)
	usage, _ := w.UsageSummary("root", statuscenter.UsageThisAgent)
	if usage.Requests != 1 || usage.Output.Value != 20 {
		t.Fatalf("revision counted twice or stale revision won: %+v", usage)
	}
	r := w.SessionsByAgent["root"].usageRecords["request"]
	if r.TurnGeneration != 1 {
		t.Fatalf("live generation dropped: %+v", r)
	}
}

func TestCommittedContextOutranksOldRequestRevisions(t *testing.T) {
	manager := agentstate.NewManager()
	manager.AddOrchestrator("root", agentstate.New("root", nil, nil))
	manager.AddSubAgent("child", "root", "child", "model", "researcher", agentstate.New("child", nil, nil))
	sess := NewSession("session", "root", nil, nil)
	w := &Workspace{AgentMgr: manager, SessionsByAgent: map[string]*Session{"root": sess}}
	usage := func(id string, at int64, size int) map[string]any {
		return map[string]any{"request_id": id, "reported_at": at, "prompt": size, "context_prompt": size, "context_window": 1000, "model": "serving-model"}
	}
	w.RecordAgentUsage("root", usage("before", 10, 800))
	w.UsageSummary("root", statuscenter.UsageSession) // warm the rollup cache

	// A staged/failing checkpoint is not an adopted replacement.
	sess.restoreContextCheckpoints("root", []sessiondb.CompactionRecord{
		{AgentID: "root", State: sessiondb.CompactionFailed, AfterTokens: 25, EndedAt: time.Unix(0, 15)},
	})
	got, _ := w.UsageSummary("root", statuscenter.UsageSession)
	if got.ContextCheckpoint || got.ContextUsed.Value != 800 {
		t.Fatalf("failed checkpoint changed context: %+v", got)
	}
	w.recordContextCheckpoint("root", map[string]any{"committed_at": int64(20), "after_tokens": 150, "context_window": 1000, "model_id": "errand"})
	w.recordContextCheckpoint("root", map[string]any{"committed_at": int64(19), "after_tokens": 350, "context_window": 1000})
	w.RecordAgentUsage("child", usage("child-call", 30, 400))
	w.RecordAgentUsage("root", usage("before", 40, 820)) // late billing revision

	got, _ = w.UsageSummary("root", statuscenter.UsageSession)
	if !got.ContextCheckpoint || got.ContextUsed.Value != 150 || got.ContextUsed.Confidence != statuscenter.ConfidenceEstimated ||
		got.ContextLimit.Value != 1000 || got.ModelID != "serving-model" || got.Requests != 2 || got.InputTotal.Value != 1220 {
		t.Fatalf("old usage or writer overrode the root checkpoint, or billing changed: %+v", got)
	}
	child, _ := w.UsageSummary("child", statuscenter.UsageSession)
	if child.ContextCheckpoint || child.ContextUsed.Value != 400 {
		t.Fatalf("root checkpoint leaked into child context: %+v", child)
	}

	w.RecordAgentUsage("root", usage("after", 50, 222))
	got, _ = w.UsageSummary("root", statuscenter.UsageThisAgent)
	if got.ContextCheckpoint || got.ContextUsed.Value != 222 || got.ContextUsed.Confidence != statuscenter.ConfidenceMeasured {
		t.Fatalf("new normal usage did not take over from estimate: %+v", got)
	}
}
