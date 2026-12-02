package provider

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// Explicit Standard is not the same request as inheriting the model default.
func TestCodexSpeedReachesTheWire(t *testing.T) {
	for _, tc := range []struct {
		name, accountTier, roleTier, want string
	}{
		{"default sends no tier", "", "", ""},
		{"role fast is priority", "", "fast", "priority"},
		{"saved role priority is fast", "", "priority", "priority"},
		{"role ultrafast", "", "ultrafast", "ultrafast"},
		{"account fast", "priority", "", "priority"},
		{"account ultrafast", "ultrafast", "", "ultrafast"},
		{"role standard overrides account fast", "priority", "standard", "default"},
		{"account standard", "default", "", "default"},
		{"role flex", "", "flex", "flex"},
		{"flex overrides account fast", "priority", "flex", "flex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var sent map[string]any
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if err := json.Unmarshal(raw, &sent); err != nil {
					t.Errorf("request body: %v", err)
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[],\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n")
			}))
			defer server.Close()
			p := &Provider{ID: "codex", BaseURL: server.URL, Model: "gpt-6.2-astra"}
			if err := p.SetProtocolID("codex"); err != nil {
				t.Fatal(err)
			}
			if tc.accountTier != "" {
				p.SetProtocolSettings(&ProtocolSettings{ServiceTier: tc.accountTier})
			}
			p.SetServiceTier(tc.roleTier)
			client, err := p.Client(WithMaxAttempts(1))
			if err != nil {
				t.Fatal(err)
			}
			stream, err := client.Stream(t.Context(), &ChatRequest{Model: p.Model, Stream: true,
				Messages: []ChatMessage{NewTextMessage("system", "s"), NewTextMessage("user", "hi")}})
			if err != nil {
				t.Fatal(err)
			}
			for {
				if _, err := stream.Next(); errors.Is(err, io.EOF) {
					break
				} else if err != nil {
					t.Fatal(err)
				}
			}
			stream.Close()
			got, present := sent["service_tier"]
			if tc.want == "" && present {
				t.Fatalf("service_tier = %v, want it omitted", got)
			}
			if tc.want != "" && got != tc.want {
				t.Fatalf("service_tier = %v, want %q", got, tc.want)
			}
			if sent["store"] != false {
				t.Fatalf("speed changed the store contract: %v", sent["store"])
			}
		})
	}
}

// Every Speed control reads the account's choices from the protocol: a Codex
// account offers Standard, Fast and Ultrafast, and its own Service tier list
// starts with Standard as the default.
func TestCodexAccountOffersPlanSpeeds(t *testing.T) {
	tiers, known := AccountServiceTiers(Account{ProviderID: "codex", Connection: Template{APIStandard: "codex"}})
	if !known {
		t.Fatal("codex protocol tiers are unknown")
	}
	if got, want := ServiceTierChoicesFor(tiers), []string{"standard", "fast", "ultrafast", "flex"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("codex speeds = %v, want %v", got, want)
	}
	if tiers[0] != "default" {
		t.Fatalf("codex default tier = %q, want default", tiers[0])
	}
	tiers[0] = "mutated"
	if again, _ := AccountServiceTiers(Account{ProviderID: "codex", Connection: Template{APIStandard: "codex"}}); again[0] != "default" {
		t.Fatal("protocol tiers are shared with callers")
	}
}
