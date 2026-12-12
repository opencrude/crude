package provider

import (
	"encoding/json"
	"net/url"
	"testing"
)

func TestCodexDecodeModelsContextWindows(t *testing.T) {
	body, _ := json.Marshal(map[string]any{
		"models": []map[string]any{
			{"slug": "gpt-5.6-codex", "display_name": "GPT-5.6 Codex", "context_window": 1000000},
			{"slug": "gpt-5-codex", "display_name": "GPT-5 Codex", "context_window": 400000},
			{"slug": "gpt-5.4-codex", "display_name": "GPT-5.4 Codex", "context_window": 272000, "max_context_window": 872000},
			{"slug": "maximum-only", "max_context_window": 128000},
		},
	})
	std := &CodexStandard{}
	page, err := std.DecodeModelsPage(body)
	models := page.Models
	if err != nil {
		t.Fatalf("DecodeModels: %v", err)
	}
	got := map[string]int{}
	for _, m := range models {
		got[m.ID] = m.ContextWindow
		if m.ID == "gpt-5.4-codex" && m.MaxContextWindow != 872000 {
			t.Errorf("missing maximum: %+v", m)
		}
	}
	if got["maximum-only"] != 128000 {
		t.Fatal("lost the only published window")
	}
	if got["gpt-5.6-codex"] != 1000000 {
		t.Errorf("gpt-5.6-codex ctx = %d, want 1000000", got["gpt-5.6-codex"])
	}
	if got["gpt-5-codex"] != 400000 {
		t.Errorf("gpt-5-codex ctx = %d, want 400000", got["gpt-5-codex"])
	}
	if got["gpt-5.4-codex"] != 272000 {
		t.Errorf("gpt-5.4-codex ctx = %d, want 272000", got["gpt-5.4-codex"])
	}
}

// TestCodexDeclaresOneClientRelease pins the single release the Codex wire
// declares. The backend shows a model only to a client new enough for it, so a
// stale release hides model families from the picker, and discovery and
// inference must never disagree about it: /models filters the roster by
// client_version while a chat request is gated by the version header.
func TestCodexDeclaresOneClientRelease(t *testing.T) {
	std := &CodexStandard{}
	base, err := url.Parse("https://chatgpt.com/backend-api/codex")
	if err != nil {
		t.Fatalf("parse base: %v", err)
	}
	if got := std.ModelsURL(base, "").Query().Get("client_version"); got != codexClientVersion {
		t.Fatalf("models client_version = %q, want %q", got, codexClientVersion)
	}
	headers := std.SessionHeaders(AuthContext{}, "session")
	if got := headers.Get("version"); got != codexClientVersion {
		t.Fatalf("request version header = %q, want %q", got, codexClientVersion)
	}
	if got := headers.Get("User-Agent"); got != "crude/"+codexClientVersion {
		t.Fatalf("User-Agent = %q, want crude/%s", got, codexClientVersion)
	}
}
