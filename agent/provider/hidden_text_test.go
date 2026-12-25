package provider

import "testing"

// The families are those of Anthropic's progress updates reference; the
// answers of Opus 5, Opus 5.5 and 5.6, Sonnet 5, 5.5 and 5.6 and Haiku 5.5
// were also checked on the real models.
func TestHidesTextBesideTools(t *testing.T) {
	for model, want := range map[string]bool{
		"claude-opus-5-6": true, "claude-opus-5-5": true, "claude-sonnet-5-5": true, "claude-sonnet-5-6": true,
		"claude-fable-5": true, "claude-fable-5-2": true, "claude-mythos-5-1": true, "claude-opus-6": true,
		"anthropic/claude-opus-5.6": true, "us.anthropic.claude-sonnet-5-5-v1:0": true, "~anthropic/claude-opus-latest": true,
		"claude-opus-5": false, "claude-sonnet-5": false, "claude-haiku-5-5": false, "claude-opus-4-8": false,
		"claude-sonnet-4-20250514": false, "claude-3-7-sonnet-20250219": false,
		"gpt-6-luna": false, "gemini-3.8-flash": false, "test-model": false, "": false,
	} {
		if got := HidesTextBesideTools(model); got != want {
			t.Errorf("HidesTextBesideTools(%q) = %t, want %t", model, got, want)
		}
	}
}
