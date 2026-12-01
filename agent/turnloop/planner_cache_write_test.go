package turnloop

import (
	"testing"

	"crude/agent/provider"
)

// A provider that bills cache writes charges the write rate for the cold
// request after a checkpoint, and for writes the serving requests report. The
// planner counts both instead of pricing them as cheaper uncached input.
func TestCompactionPlannerPricesCacheWrites(t *testing.T) {
	plain := provider.ModelPrice{InputPricePerToken: 3e-6, OutputPricePerToken: 1.5e-5, InputCachedPricePerToken: 3e-7}
	writes := plain
	writes.CacheWritePricePerToken, writes.CacheWriteKnown = 3.75e-6, true
	provider.SetModelPrice("planner-plain", plain)
	provider.SetModelPrice("planner-writes", writes)
	agentFor := func(model string) *Agent {
		p := provider.FromPreset("openai-chat", "key", "http://127.0.0.1:1")
		p.Model = model
		return NewAgent(p, model, nil)
	}
	planner := newCompactionPlanner(1_000)
	coldPlain := planner.buyCost(agentFor("planner-plain"), 0, 100_000)
	coldWrites := planner.buyCost(agentFor("planner-writes"), 0, 100_000)
	if want := (3.75e-6 - 3e-7) * 100_000; coldWrites < want*0.999 || coldWrites > want*1.001 || coldWrites <= coldPlain {
		t.Fatalf("cold continuation cost plain=%g writes=%g; want writes priced at the write rate (%g)", coldPlain, coldWrites, want)
	}
	usage := provider.TokenUsage{PromptTokens: 100_000, PromptTokensCached: 50_000, PromptTokensWritten: 40_000, CacheReadKnown: true, CacheWriteKnown: true}
	withWrites := newCompactionPlanner(0)
	withWrites.observe(agentFor("planner-writes"), usage, 100_000, 0)
	usage.PromptTokensWritten, usage.CacheWriteKnown = 0, false
	withoutWrites := newCompactionPlanner(0)
	withoutWrites.observe(agentFor("planner-writes"), usage, 100_000, 0)
	if withWrites.excess <= withoutWrites.excess {
		t.Fatalf("reported cache writes did not raise the observed spend: %g <= %g", withWrites.excess, withoutWrites.excess)
	}
}
