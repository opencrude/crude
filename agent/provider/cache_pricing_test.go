package provider

import (
	"encoding/json"
	"math"
	"testing"
)

// These fields are independently specified by the public price datasets. A
// missing rate is not the same as an explicitly free cache write.
func TestCatalogRetainsCacheWritePrices(t *testing.T) {
	for _, tc := range []struct{ format, body string }{
		{"models.dev", `{"vendor":{"models":{"priced":{"cost":{"input":2,"output":8,"cache_read":0.2,"cache_write":2.5}}}}}`},
		{"openrouter", `{"data":[{"id":"priced","pricing":{"prompt":"0.000002","completion":"0.000008","input_cache_read":"0.0000002","input_cache_write":"0.0000025"}}]}`},
		{"litellm", `{"priced":{"input_cost_per_token":0.000002,"output_cost_per_token":0.000008,"cache_read_input_token_cost":0.0000002,"cache_creation_input_token_cost":0.0000025,"cache_creation_input_token_cost_above_1hr":0.000004}}`},
	} {
		t.Run(tc.format, func(t *testing.T) {
			cards, err := parseModelSource(tc.format, []byte(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			raw, err := json.Marshal(cards["priced"])
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(raw, &fields); err != nil {
				t.Fatal(err)
			}
			if fields["cache_write_price"] != 2.5e-6 {
				t.Fatalf("catalog discarded the cache-write rate: %s", raw)
			}
		})
	}
}

// Cache writes are priced at their own rate. A missing write rate is not a
// free write: writes then use the input rate and the cost is marked as such.
func TestRequestCostPricesCacheWritesSeparately(t *testing.T) {
	priced := ModelPrice{InputPricePerToken: 2e-6, OutputPricePerToken: 8e-6, InputCachedPricePerToken: 0.2e-6, CacheWritePricePerToken: 2.5e-6, CacheWriteKnown: true}
	// 1,000 prompt tokens: 600 read from cache, 300 written, 100 uncached.
	got, exact := priced.Cost(1000, 10, 600, 300)
	want := 100*2e-6 + 600*0.2e-6 + 300*2.5e-6 + 10*8e-6
	if !exact || math.Abs(got-want) > 1e-15 {
		t.Fatalf("cost = %v exact=%t, want %v exact", got, exact, want)
	}
	unknown := priced
	unknown.CacheWritePricePerToken, unknown.CacheWriteKnown = 0, false
	got, exact = unknown.Cost(1000, 10, 600, 300)
	if exact || math.Abs(got-(400*2e-6+600*0.2e-6+10*8e-6)) > 1e-15 {
		t.Fatalf("unknown write rate: cost = %v exact=%t; want input rate, not exact", got, exact)
	}
	free := priced
	free.CacheWritePricePerToken = 0
	if got, exact := free.Cost(1000, 10, 600, 300); !exact || math.Abs(got-(100*2e-6+600*0.2e-6+10*8e-6)) > 1e-15 {
		t.Fatalf("explicitly free writes: cost = %v exact=%t", got, exact)
	}
}

// A price configured for one connection's model never prices another
// connection that serves the same model ID, and wins over the catalog.
func TestConfiguredPriceBelongsToItsConnection(t *testing.T) {
	SetModelPrice("shared-model-id", ModelPrice{InputPricePerToken: 1e-6, OutputPricePerToken: 1e-6})
	configured := &Provider{Model: "shared-model-id"}
	configured.SetConfiguredPrice(ModelPrice{InputPricePerToken: 5e-6, OutputPricePerToken: 5e-6})
	other := &Provider{Model: "shared-model-id"}
	if cost, known, source := configured.DispatchRate("shared-model-id").Cost(100, 0, 0, 0, ""); !known || source != "configured" || math.Abs(cost-5e-4) > 1e-15 {
		t.Fatalf("configured connection: cost=%v known=%t source=%q", cost, known, source)
	}
	if cost, _, source := other.DispatchRate("shared-model-id").Cost(100, 0, 0, 0, ""); source == "configured" || math.Abs(cost-1e-4) > 1e-15 {
		t.Fatalf("other connection used the configured price: cost=%v source=%q", cost, source)
	}
}

// Settings configure input, output and cache-read prices only. A configured
// connection keeps the catalog's cache-write premium, scaled to its own input
// rate, instead of pricing writes as plain input.
func TestConfiguredPriceKeepsTheCatalogCacheWritePremium(t *testing.T) {
	SetModelPrice("configured-writes-model", ModelPrice{InputPricePerToken: 3e-6, OutputPricePerToken: 15e-6, CacheWritePricePerToken: 3.75e-6, CacheWriteKnown: true})
	configured := &Provider{Model: "configured-writes-model"}
	configured.SetConfiguredPrice(ModelPrice{InputPricePerToken: 2e-6, OutputPricePerToken: 10e-6})
	cost, known, source := configured.DispatchRate("configured-writes-model").Cost(1000, 0, 0, 1000, "")
	if !known || source != "configured; catalog cache-write premium" || math.Abs(cost-1000*2.5e-6) > 1e-15 {
		t.Fatalf("cost=%v known=%t source=%q; want writes at 1.25 times the configured input rate", cost, known, source)
	}
}
