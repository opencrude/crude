package provider

import (
	"encoding/json"
	"testing"
)

func TestProviderReplayProofSurvivesContextEncoding(t *testing.T) {
	for _, protocol := range ModelAPIProtocols() {
		t.Run(protocol.Info().ID, func(t *testing.T) {
			p := &Provider{ID: "fixture", BaseURL: "https://fixture.invalid", StandardName: protocol.Info().ID}
			history := []ChatMessage{NewTextMessage("user", "Continue this task."), NewTextMessage("tool", "shell output: \xff\xfe")}
			answer := NewTextMessage("assistant", "Done.")
			answer.ReplayScope, answer.ReplaySourceModel = p.ReplayScope(), "fixture"
			answer.ReplayPrefixHash = MessagePrefixHash(history)
			// Incoming native output can use pretty JSON and literal HTML
			// characters. Nested JSON gets compacted and escaped by SQLite's
			// message encoder, as it is by the provider request encoder.
			answer.ProviderItems = StampProviderItems([]Item{{
				Standard: protocol.Info().ID, Type: "fixture",
				Data: json.RawMessage(`{ "type": "fixture", "opaque": "x<&>🐈", "order": [2, 1] }`),
			}}, p, "fixture", answer.ReplayPrefixHash)
			BindResponseReference(&answer, &ResponseReference{ID: "accepted", Scope: "scope", InputHash: answer.ReplayPrefixHash})
			history = append(history, answer, NewTextMessage("user", "Continue after reopening."))
			_, before := ProjectReplayMessages(history, p)
			data, err := json.Marshal(history)
			if err != nil {
				t.Fatal(err)
			}
			var restored []ChatMessage
			if err := json.Unmarshal(data, &restored); err != nil {
				t.Fatal(err)
			}
			projected, after := ProjectReplayMessages(restored, p)
			if before != after || len(projected[2].ProviderItems) != 1 {
				t.Fatal("SQLite message encoding changed the accepted replay prefix")
			}
			ProveChain("scope", true)
			plan := PlanResponseContinuation(&ChatRequest{Messages: projected, ResponseContinuationScope: "scope"})
			if plan.PreviousResponseID != "accepted" || plan.Start != 3 {
				t.Fatalf("reopened request lost its stored anchor: %+v", plan)
			}
		})
	}
}

func TestConversationRoutingIsStableAndScoped(t *testing.T) {
	const root = "test-local-root-agent"
	route := func(standard, endpoint, account, owner, explicitKey string) (string, any) {
		t.Helper()
		p := &Provider{ID: "fixture", StandardName: standard, BaseURL: endpoint, AccountID: account, authType: AuthNone}
		if explicitKey != "" {
			p.extraBody = map[string]any{"prompt_cache_key": explicitKey}
		}
		client, err := p.Client(p.ForConversation(owner))
		if err != nil {
			t.Fatal(err)
		}
		headers, err := client.headerSource(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		id := headers.Get("session-id")
		if id != headers.Get("thread-id") || id == owner {
			t.Fatal("routing headers disagree or disclose the local owner")
		}
		return id, client.requestExtras["prompt_cache_key"]
	}
	const url = "https://fixture.invalid"
	first, key := route("codex", url, "account-a", root, "")
	again, againKey := route("codex", url, "account-a", root, "")
	if first == "" || key != first || again != first || againKey != first {
		t.Fatal("a client rebuild changed the thread's route")
	}
	child, _ := route("codex", url, "account-a", "other-agent", "")
	account, _ := route("codex", url, "account-b", root, "")
	endpoint, _ := route("codex", "https://other.invalid", "account-a", root, "")
	if child == first || account == first || endpoint == first {
		t.Fatal("independent owners or provider connections shared a route")
	}
	withOverride, key := route("codex", url, "account-a", root, "chosen-key")
	if withOverride != first || key != "chosen-key" {
		t.Fatal("automatic routing overrode an explicit cache key")
	}
	other, key := route("openai-responses", url, "account-a", root, "")
	if other != "" || key != nil {
		t.Fatal("a wire without session routing acquired Codex headers or fields")
	}
}
