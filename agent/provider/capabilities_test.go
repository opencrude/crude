package provider

import (
	"sync"
	"testing"
)

// resetDynamicCaps clears the dynamicCaps map for test isolation.
func resetDynamicCaps() {
	dynamicCapsMu.Lock()
	dynamicCaps = make(map[string]modelCap)
	dynamicCapsMu.Unlock()
}

func TestSupportsVision_DynamicCaps(t *testing.T) {
	resetDynamicCaps()

	// Before loading, unknown models return false
	if SupportsVision("gpt-4o") {
		t.Error("SupportsVision should return false before dynamicCaps is populated")
	}

	// Load some capabilities
	LoadModelCaps(map[string]ModelMeta{
		"gpt-4o":            {Modalities: []string{ModalityImage}, SupportsTools: true},
		"claude-3-5-sonnet": {Modalities: []string{ModalityImage}, SupportsTools: true},
		"deepseek-chat":     {SupportsTools: true},
		"o1-mini":           {SupportsTools: false},
	})

	// Vision models
	for _, m := range []string{"gpt-4o", "claude-3-5-sonnet"} {
		if !SupportsVision(m) {
			t.Errorf("SupportsVision(%q): expected true after LoadModelCaps", m)
		}
	}

	// Non-vision models
	for _, m := range []string{"deepseek-chat", "o1-mini"} {
		if SupportsVision(m) {
			t.Errorf("SupportsVision(%q): expected false after LoadModelCaps", m)
		}
	}
}

func TestSupportsVision_ProviderPrefix(t *testing.T) {
	resetDynamicCaps()
	LoadModelCaps(map[string]ModelMeta{
		"gpt-4o": {Modalities: []string{ModalityImage}, SupportsTools: true},
	})

	// Should strip provider prefix before lookup
	if !SupportsVision("openai/gpt-4o") {
		t.Error("SupportsVision should strip 'openai/' prefix")
	}
}

func TestSupportsVision_UnknownModel(t *testing.T) {
	resetDynamicCaps()

	// Unknown models default to false
	if SupportsVision("totally-unknown-model-xyz") {
		t.Error("SupportsVision should default to false for unknown models")
	}
	if supported, known := VisionCapability("totally-unknown-model-xyz"); supported || known {
		t.Fatalf("VisionCapability unknown = (%v, %v), want (false, false)", supported, known)
	}
}

func TestSupportsVision_CaseInsensitive(t *testing.T) {
	resetDynamicCaps()
	LoadModelCaps(map[string]ModelMeta{
		"gpt-4o": {Modalities: []string{ModalityImage}},
	})

	if !SupportsVision("GPT-4O") {
		t.Error("SupportsVision should be case-insensitive")
	}
	if !SupportsVision("Openai/GPT-4O") {
		t.Error("SupportsVision should be case-insensitive with prefix")
	}
}

func TestSupportsVision_NoFuzzyMatch(t *testing.T) {
	resetDynamicCaps()

	// Fuzzy heuristics are removed; the "vision" substring should NOT match
	if SupportsVision("my-custom-vision-model") {
		t.Error("SupportsVision should NOT use fuzzy 'vision' substring matching")
	}
	if SupportsVision("some-model-vl-large") {
		t.Error("SupportsVision should NOT use fuzzy '-vl-' pattern matching")
	}
}

func TestSupportsTools_DynamicCaps(t *testing.T) {
	resetDynamicCaps()

	// Before loading, unknown models default to true
	if !SupportsTools("totally-unknown-model-xyz") {
		t.Error("SupportsTools should default to true for unknown models")
	}

	// Load capabilities
	LoadModelCaps(map[string]ModelMeta{
		"gpt-4o":            {Modalities: []string{ModalityImage}, SupportsTools: true},
		"claude-3-5-sonnet": {Modalities: []string{ModalityImage}, SupportsTools: true},
		"o1-mini":           {SupportsTools: false},
		"deepseek-reasoner": {SupportsTools: false},
	})

	// Tool-supporting models
	for _, m := range []string{"gpt-4o", "claude-3-5-sonnet"} {
		if !SupportsTools(m) {
			t.Errorf("SupportsTools(%q): expected true after LoadModelCaps", m)
		}
	}

	// Non-tool models
	for _, m := range []string{"o1-mini", "deepseek-reasoner"} {
		if SupportsTools(m) {
			t.Errorf("SupportsTools(%q): expected false after LoadModelCaps", m)
		}
	}
}

func TestSupportsTools_ProviderPrefix(t *testing.T) {
	resetDynamicCaps()
	LoadModelCaps(map[string]ModelMeta{
		"gpt-4o": {SupportsTools: true},
	})

	if !SupportsTools("openai/gpt-4o") {
		t.Error("SupportsTools should strip provider prefix")
	}
}

func TestSetModelCap(t *testing.T) {
	resetDynamicCaps()

	SetModelCap("test-model", true, false)

	if !SupportsVision("test-model") {
		t.Error("SetModelCap should set vision capability")
	}
	if SupportsTools("test-model") {
		t.Error("SetModelCap should not set tools capability when false")
	}
}

func TestMergeModelCapDoesNotEraseCatalogCapabilities(t *testing.T) {
	resetDynamicCaps()
	SetModelCap("vision-model", true, true)
	MergeModelCap("vision-model", false, false)
	if !SupportsVision("vision-model") || !SupportsTools("vision-model") {
		t.Fatal("missing config flags erased catalog capabilities")
	}
}

func TestMergeModelCapDoesNotTurnMissingVisionFlagIntoKnownFalse(t *testing.T) {
	resetDynamicCaps()
	MergeModelCap("custom-alias", false, true)
	if supported, known := VisionCapability("custom-alias"); supported || known {
		t.Fatalf("VisionCapability after tools-only merge = (%v, %v), want unknown", supported, known)
	}
	if !SupportsTools("custom-alias") {
		t.Fatal("tools-only merge lost affirmative tool capability")
	}
}

func TestSetModelCapRecordsKnownNonVision(t *testing.T) {
	resetDynamicCaps()
	SetModelCap("text-only", false, true)
	if supported, known := VisionCapability("text-only"); supported || !known {
		t.Fatalf("VisionCapability known non-vision = (%v, %v)", supported, known)
	}
}

func TestSetModelModalitiesIsAuthoritativeAndCanDisable(t *testing.T) {
	resetDynamicCaps()
	const model = "capability-toggle-model"
	SetModelModalities(model, []string{ModalityImage, ModalityPDF, ModalityAudio, ModalityVideo})
	for _, modality := range KnownModalities() {
		if supported, known := ModalityCapability(model, modality); !supported || !known {
			t.Fatalf("enabled %s = supported:%v known:%v", modality, supported, known)
		}
	}
	SetModelModalities(model, []string{ModalityPDF})
	for _, modality := range []string{ModalityImage, ModalityAudio, ModalityVideo} {
		if supported, known := ModalityCapability(model, modality); supported || !known {
			t.Fatalf("disabled %s = supported:%v known:%v", modality, supported, known)
		}
	}
	if supported, known := ModalityCapability(model, ModalityPDF); !supported || !known {
		t.Fatalf("retained PDF = supported:%v known:%v", supported, known)
	}
}

func TestLoadModelCaps_Overwrite(t *testing.T) {
	resetDynamicCaps()

	SetModelCap("test-model", true, true)
	LoadModelCaps(map[string]ModelMeta{
		"test-model": {SupportsTools: false},
	})

	if SupportsVision("test-model") {
		t.Error("LoadModelCaps should overwrite existing entries")
	}
	if SupportsTools("test-model") {
		t.Error("LoadModelCaps should overwrite existing entries")
	}
}

func TestSupportsVision_ConcurrentAccess(t *testing.T) {
	resetDynamicCaps()
	t.Cleanup(resetDynamicCaps)
	SetModelCap("model", true, false)
	SetModelCap("vision", true, false)
	SetModelCap("text", false, true)

	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			if !SupportsVision("openai/Vision") || SupportsVision("text") {
				t.Error("concurrent update changed a different model")
			}
			// Read one snapshot: two separate getters can legitimately
			// straddle an update.
			caps, ok := lookupCaps("MODEL")
			if !ok || (caps != capVisionKnown|capToolsKnown|CapTools && caps != capVisionKnown|capToolsKnown|CapVision) {
				t.Errorf("partial capability snapshot: %b, found=%v", caps, ok)
			}
		})
		wg.Go(func() { SetModelCap("model", i%2 == 0, i%2 == 1) })
	}
	wg.Wait()
	if SupportsVision("model") == SupportsTools("model") {
		t.Fatal("final model does not match either writer")
	}
}
