package ui

import (
	"strings"
	"testing"

	"crude/types/conversation"
	"crude/types/setting"
)

func TestTextFieldStateCommitsInitialValue(t *testing.T) {
	f := TextFieldState("tab-size", "Tab size", "4", "Number of spaces.")
	if f.Type != FieldText {
		t.Fatalf("type=%v want FieldText", f.Type)
	}
	if f.Value.String() != "4" || f.Initial.String() != "4" {
		t.Fatalf("value=%q initial=%q want both 4", f.Value.String(), f.Initial.String())
	}
	if f.Description != "Number of spaces." {
		t.Fatalf("description=%q", f.Description)
	}
	if f.Dirty {
		t.Fatal("new field must not start dirty")
	}
}

func TestPasswordFieldStateIsMaskedText(t *testing.T) {
	f := PasswordFieldState("api-key", "API key", "secret", "Stored locally.")
	if f.Type != FieldPassword {
		t.Fatalf("type=%v want FieldPassword", f.Type)
	}
	if f.Value.String() != "secret" {
		t.Fatalf("value=%q", f.Value.String())
	}
}

func TestCycleFieldStateBuildsOptionsFromValues(t *testing.T) {
	f := CycleFieldState("syntax", "Syntax theme", []string{"catppuccin", "dracula"}, "dracula", "Color grammar.")
	if f.Type != FieldCycle {
		t.Fatalf("type=%v want FieldCycle", f.Type)
	}
	if len(f.Options) != 2 || f.Options[0].ID != "catppuccin" || f.Options[1].ID != "dracula" {
		t.Fatalf("options=%+v", f.Options)
	}
	if f.Value.String() != "dracula" {
		t.Fatalf("value=%q want dracula", f.Value.String())
	}
}

func TestBoolFieldStateMapsOnOff(t *testing.T) {
	on := BoolFieldState("word-wrap", "Word wrap", true, "Wrap long lines.")
	off := BoolFieldState("word-wrap", "Word wrap", false, "Wrap long lines.")
	if on.Type != FieldCycle || off.Type != FieldCycle {
		t.Fatalf("bool fields must be FieldCycle, got %v/%v", on.Type, off.Type)
	}
	if on.Value.String() != "on" || off.Value.String() != "off" {
		t.Fatalf("values=%q/%q want on/off", on.Value.String(), off.Value.String())
	}
	if len(on.Options) != 2 || on.Options[0].ID != "on" || on.Options[1].ID != "off" {
		t.Fatalf("options=%+v want [on off]", on.Options)
	}
	if !BoolFieldValue(on) || BoolFieldValue(off) {
		t.Fatal("BoolFieldValue must read back the constructor value")
	}
}

func TestSelectFieldStateKeepsOptions(t *testing.T) {
	options := []FormOption{{ID: "mistral", Label: "Mistral", Detail: "Fast inference"}}
	f := SelectFieldState("provider", "Provider", "mistral", options, "The service used.")
	if f.Type != FieldSelect {
		t.Fatalf("type=%v want FieldSelect", f.Type)
	}
	if len(f.Options) != 1 || f.Options[0].Detail != "Fast inference" {
		t.Fatalf("options=%+v", f.Options)
	}
}

func TestSeparatorFieldStateIsNotFocusable(t *testing.T) {
	f := SeparatorFieldState("connection", "Connection")
	if f.Type != FieldSeparator {
		t.Fatalf("type=%v want FieldSeparator", f.Type)
	}
	if f.Label != "Connection" {
		t.Fatalf("label=%q", f.Label)
	}
}

func TestModelFieldStateOffersListedAndManualIDs(t *testing.T) {
	f := ModelFieldState("model", "Model", "", nil, "Default model.")
	if f.Type != FieldSelect {
		t.Fatalf("type=%v want FieldSelect", f.Type)
	}
	if !f.AllowCustomValue || f.Placeholder != "Choose or enter a model ID" {
		t.Fatalf("placeholder=%q", f.Placeholder)
	}
}

func TestThinkingFieldStateSharesCanonicalLevels(t *testing.T) {
	f := ThinkingFieldState("thinking-effort", "low", "Reasoning budget.")
	if f.Type != FieldCycle {
		t.Fatalf("type=%v want FieldCycle", f.Type)
	}
	if f.Label != "Thinking level" {
		t.Fatalf("label=%q want canonical Thinking level", f.Label)
	}
	if len(f.Options) != len(conversation.ThinkingLevels) {
		t.Fatalf("options=%d want %d canonical levels", len(f.Options), len(conversation.ThinkingLevels))
	}
	if f.Placeholder != "Provider default" {
		t.Fatalf("placeholder=%q", f.Placeholder)
	}
}

func TestModelOptionsFallsBackToIDAndFormatsContext(t *testing.T) {
	options := ModelOptions([]setting.ModelEntry{
		{ID: "llama-3.3-70b", Name: "Llama 3.3 70B", ContextWindow: 131072},
		{ID: "mystery-model"},
	})
	if len(options) != 2 {
		t.Fatalf("options=%d want 2", len(options))
	}
	if options[0].Label != "Llama 3.3 70B" || options[0].Detail == "" {
		t.Fatalf("option[0]=%+v want name label + context detail", options[0])
	}
	if options[1].Label != "mystery-model" || options[1].Detail != "" {
		t.Fatalf("option[1]=%+v want ID fallback, no detail", options[1])
	}
}

func TestModelOptionsShowsPriceAndCapabilities(t *testing.T) {
	options := ModelOptions([]setting.ModelEntry{{
		ID: "model", InputPrice: 0.000002, OutputPrice: 0.000008,
		CacheReadPrice: 0.000000125,
		Modalities:     []string{"image", "pdf"}, SupportsTools: true,
	}})
	detail := options[0].Detail
	for _, want := range []string{"in $2.00 per 1M", "out $8.00 per 1M", "cached read $0.125 per 1M", "image", "pdf", "tools"} {
		if !strings.Contains(detail, want) {
			t.Fatalf("detail %q missing %q", detail, want)
		}
	}
}

func TestModelOptionsDistinguishContextLimits(t *testing.T) {
	opts := ModelOptions([]setting.ModelEntry{{ID: "one", ContextWindow: 272000, MaxContextWindow: 872000}, {ID: "two", ContextWindow: 64000}})
	if !strings.Contains(opts[0].Detail, "272K default") || !strings.Contains(opts[0].Detail, "872K max") || strings.Contains(opts[1].Detail, "max") {
		t.Fatalf("model context details: %+v", opts)
	}
}
