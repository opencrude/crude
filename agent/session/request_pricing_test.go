package session

import (
	"math"
	"path/filepath"
	"testing"

	"crude/agent/provider"
	"crude/agent/sessiondb"
	"crude/internal/providersim"
)

func TestInFlightRequestKeepsItsConnectionPrice(t *testing.T) {
	gate := providersim.NewGate()
	server := providersim.New(t)
	server.Script(providersim.Text("done").WithUsage(providersim.Usage{Input: 100, Output: 10, Cached: 20}).WithGate(gate))
	config := func(input float64) *Config {
		cfg := modelAttributionConfig(server.BaseURL(providersim.Chat), "same-model-independent-rates")
		profile := cfg.Agents.Profiles[cfg.Agents.ActiveProfile]
		role := profile.Categories[CategoryDefault]
		role.ModelInputPrice, role.ModelOutputPrice, role.ModelCachePrice = input, input*4, input/10
		profile.Categories[CategoryDefault] = role
		return cfg
	}
	first, err := NewWithSessionDir("priced", config(2e-6), t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	sender := newMockEventSender()
	orch, err := first.NewOrchestrator(sender)
	if err != nil || !orch.SubmitInput(provider.PlainInput("Reply once.")) {
		t.Fatalf("start request: %v", err)
	}
	if err := gate.Wait(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer gate.Release()
	// Another account/session using the same model ID must not change the rate
	// of the already-dispatched request, including before its first usage frame.
	second, err := NewWithSessionDir("other-price", config(9e-6), t.TempDir(), filepath.Join(t.TempDir(), "sessions"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	gate.Release()
	waitTurnDone(t, sender, orch.ID)
	records, err := sessiondb.ListUsageRecords(first.db)
	if err != nil || len(records) != 1 {
		t.Fatalf("usage records: %v, %v", records, err)
	}
	want := 80*2e-6 + 20*0.2e-6 + 10*8e-6
	if !records[0].CostKnown || math.Abs(records[0].CostUSD-want) > 1e-12 {
		t.Fatalf("request was repriced by another connection: got %+v, want $%.9f", records[0], want)
	}
}
