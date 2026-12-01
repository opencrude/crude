package provider

import (
	"encoding/json"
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
