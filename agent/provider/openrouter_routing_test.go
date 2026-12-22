package provider

import (
	"encoding/json"
	"math"
	"reflect"
	"slices"
	"testing"
)

func TestOpenRouterAccountRoutesActualRequestModel(t *testing.T) {
	const selected = "owner/name.v2:floor"
	route := &OpenRouterRouting{
		Default: OpenRouterRule{
			Only: []string{"google-vertex", "deepinfra"}, Ignore: []string{"novita"},
			Order: []string{"deepinfra"}, AllowFallbacks: new(false), RequireParameters: true,
			MaxInputPrice: new(1.25), MaxRequestPrice: new(0.0), DataCollection: "deny",
		},
		Models: map[string]OpenRouterRule{
			selected: {
				Only: []string{"google-vertex/us-east5"}, Ignore: []string{"deepinfra"}, ZDR: true,
				Sort: "price", SortPartition: "none", Quantizations: []string{"fp8"}, MaxOutputPrice: new(2.5),
				MinThroughput: map[string]float64{"p50": 35, "p75": 24},
				MaxLatency:    map[string]float64{"p90": 2.5, "p99": 6},
			},
		},
	}
	for _, wire := range []string{"openai", "openai-responses", "anthropic", "gemini"} {
		t.Run(wire, func(t *testing.T) {
			cfg := DefaultTemplates()["openrouter"]
			cfg.APIStandard, cfg.OpenRouter = wire, route
			p := &Provider{ID: "openrouter", Model: "owner/name.v2", APIKey: "test"}
			if err := cfg.Apply(p); err != nil {
				t.Fatal(err)
			}
			c, err := p.Client()
			if err != nil {
				t.Fatal(err)
			}
			for _, model := range []string{p.Model, selected, p.Model} {
				raw, err := c.encodeChatRequest(&ChatRequest{Model: model, Messages: []ChatMessage{NewTextMessage("user", "Hello")}})
				if err != nil {
					t.Fatal(err)
				}
				var body struct{ Provider map[string]any }
				if err := json.Unmarshal(raw, &body); err != nil {
					t.Fatal(err)
				}
				want := `{"only":["google-vertex","deepinfra"],"order":["deepinfra"],"ignore":["novita"],"require_parameters":true,"allow_fallbacks":false,"max_price":{"prompt":1.25,"request":0},"data_collection":"deny"}`
				if model == selected {
					want = `{"only":["google-vertex/us-east5"],"ignore":["novita","deepinfra"],"require_parameters":true,"allow_fallbacks":false,"max_price":{"prompt":1.25,"request":0,"completion":2.5},"data_collection":"deny","zdr":true,"sort":{"by":"price","partition":"none"},"quantizations":["fp8"],"preferred_min_throughput":{"p50":35,"p75":24},"preferred_max_latency":{"p90":2.5,"p99":6}}`
				}
				var expected map[string]any
				if err := json.Unmarshal([]byte(want), &expected); err != nil || !reflect.DeepEqual(expected, body.Provider) {
					t.Fatalf("model %s: got provider %v, want %s", model, body.Provider, want)
				}
			}
		})
	}
}

func TestOpenRouterLimitsNeverWidenOnModelChange(t *testing.T) {
	base := OpenRouterRule{Only: []string{"a", "b"}, Ignore: []string{"a/private"}, AllowFallbacks: new(false), MaxInputPrice: new(0.2), DataCollection: "deny"}
	for _, bad := range []OpenRouterRule{
		{SortPartition: "model"}, {Sort: "latency", SortPartition: "other"},
		{MinThroughput: map[string]float64{"p80": 1}}, {MaxLatency: map[string]float64{"p99": -1}},
		{Only: []string{"ab"}}, {Only: []string{"a/private/us"}}, {Order: []string{"a/private"}},
		{Ignore: []string{"a", "b"}}, {MaxInputPrice: new(0.20001)}, {AllowFallbacks: new(true)},
		{MaxOutputPrice: new(math.NaN())}, {MaxRequestPrice: new(-1.0)}, {DataCollection: "allow"},
		{Only: []string{"a", "a"}}, {Order: []string{"foo\nbar"}}, {Only: []string{""}},
	} {
		r := &OpenRouterRouting{Default: base, Models: map[string]OpenRouterRule{"x": bad}}
		if err := r.Validate(); err == nil {
			t.Errorf("accepted conflicting model rule: %+v", bad)
		}
	}
	r := &OpenRouterRouting{Default: base, Models: map[string]OpenRouterRule{"x": {Ignore: []string{"a"}, MaxInputPrice: new(0.0)}}}
	if err := r.Validate(); err != nil {
		t.Fatal(err)
	}
	rule, err := r.Effective("x")
	if err != nil || !slices.Equal(rule.Only, []string{"b"}) || *rule.MaxInputPrice != 0 {
		t.Fatalf("narrowed rule: %+v, %v", rule, err)
	}
	rule.Only[0], *rule.MaxInputPrice, *rule.AllowFallbacks = "c", 1, true
	if base.Only[1] != "b" || *r.Models["x"].MaxInputPrice != 0 || *base.AllowFallbacks {
		t.Fatal("edited result changed the stored settings")
	}
}

func TestOpenRouterRouteChangeAndContinuationIdentity(t *testing.T) {
	cfg := DefaultTemplates()["openrouter"]
	cfg.APIStandard = "openai-responses"
	a := Account{ID: "account", ProviderID: "openrouter", APIKey: "test", Connection: cfg}
	owner := NewAccountManager(map[string]Account{a.ID: a}, nil)
	bind := func() *Provider {
		p := &Provider{ID: a.ProviderID}
		if err := a.Connection.Apply(p); err != nil {
			t.Fatal(err)
		}
		if err := owner.Bind(p, a.ID); err != nil {
			t.Fatal(err)
		}
		return p
	}
	old := bind()
	a.Connection.OpenRouter = &OpenRouterRouting{Models: map[string]OpenRouterRule{"one": {Only: []string{"new-provider/fast"}}}}
	owner.Replace(map[string]Account{a.ID: a})
	if _, err := old.RequestHeaders(t.Context()); err == nil {
		t.Error("old client can still send a request without the new provider restriction")
	}
	next := bind()
	conflict := bind()
	conflict.SetExtraBody(map[string]any{"provider": "collision"})
	if conflict.ResponseContinuationScope("one") != "" || conflict.compactionScope("one") != "" {
		t.Fatal("invalid routing reused an unrestricted cache scope")
	}
	if old.webSearchObservationKey("one") == next.webSearchObservationKey("one") ||
		old.webSearchObservationKey("two") != next.webSearchObservationKey("two") {
		t.Fatal("search status did not follow only the changed model")
	}
	if old.ResponseContinuationScope("one") == next.ResponseContinuationScope("one") ||
		old.ResponseContinuationScope("two") != next.ResponseContinuationScope("two") {
		t.Fatal("continuation scope did not follow only the changed model")
	}
	copy := CloneAccount(a)
	copy.Connection.OpenRouter.Models["one"].Only[0] = "other"
	if got := a.Connection.OpenRouter.Models["one"].Only[0]; got != "new-provider/fast" {
		t.Fatal("account clone changed the original rule")
	}
}

func TestOpenRouterGatewayIdentityAndConflictingExtras(t *testing.T) {
	for _, bad := range []string{"https://openrouter.ai.example/api/v1", "https://openrouter.ai@evil.invalid/api/v1", "https://openrouter.ai/other", "https://example.test/api/v1?openrouter.ai"} {
		if IsOpenRouterURL(bad) {
			t.Fatalf("misidentified %s", bad)
		}
	}
	cfg := DefaultTemplates()["openrouter"]
	cfg.OpenRouter = &OpenRouterRouting{Default: OpenRouterRule{Only: []string{"openai"}}}
	for _, field := range []string{"provider", "model", "models"} {
		cfg.ExtraBody = map[string]any{field: "different"}
		if err := cfg.Validate(); err == nil {
			t.Errorf("accepted conflicting %s", field)
		}
	}
}

func TestOpenRouterConversationRoutingKeepsCacheIdentityPrivate(t *testing.T) {
	const owner = "private-workspace/session-id"
	key := func(p *Provider, thread string) string {
		c, err := p.Client(p.ForConversation(thread))
		if err != nil {
			t.Fatal(err)
		}
		headers, err := c.headerSource(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		return headers.Get("X-Session-Id")
	}
	for _, wire := range []string{"openai", "openai-responses", "anthropic"} {
		p := &Provider{ID: "openrouter", AccountID: "one", StandardName: wire, BaseURL: "https://openrouter.ai/api/v1", APIKey: "test"}
		id := key(p, owner)
		if len(id) != 36 || id == owner || key(p, owner) != id || key(p, "other") == id || key(p, "") != "" {
			t.Fatalf("%s: unstable or exposed routing ID", wire)
		}
		p.AccountID = "two"
		if key(p, owner) == id {
			t.Fatal("cache identity crossed accounts")
		}
		p.headers = map[string]string{"x-session-id": "chosen"}
		if key(p, owner) != "chosen" {
			t.Fatal("overwrote an explicit session header")
		}
		p.headers = nil
		p.SetExtraBody(map[string]any{"prompt_cache_key": "chosen"})
		if key(p, owner) != "" {
			t.Fatal("overrode an explicit cache key")
		}
		p.SetExtraBody(nil)
		p.ID, p.BaseURL = "custom", "https://other.invalid/v1"
		if key(p, owner) != "" {
			t.Fatal("sent OpenRouter header to unrelated server")
		}
	}
}
