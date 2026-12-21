package setting

import (
	"slices"
	"testing"

	"crude/agent/provider"
)

func TestModelEntriesRetainFullDiscoveredCard(t *testing.T) {
	const model = "settings-card-round-trip"
	provider.LoadModelMetas(map[string]provider.ModelMeta{model: {
		ContextWindow: 128000, MaxOutput: 8192, SupportsTools: true,
		Modalities: []string{provider.ModalityImage, provider.ModalityPDF},
	}})
	entries := ModelEntriesFromInfos([]provider.ModelInfo{{ID: model, Name: "Model card"}})
	got := entries[0]
	if got.ContextWindow != 128000 || got.MaxOutput != 8192 || !got.SupportsTools || !slices.Equal(got.Modalities, []string{provider.ModalityImage, provider.ModalityPDF}) {
		t.Fatalf("provider-to-UI conversion discarded discovered capabilities: %+v", got)
	}
}

func TestModelEntryUsesAccountInputsWithoutChangingSharedCard(t *testing.T) {
	const id = "shared-media-name"
	provider.LoadModelMetas(map[string]provider.ModelMeta{id: {
		Modalities: []string{"image", "pdf", "audio"}, ModalitySupport: map[string]bool{"image": true, "audio": true},
	}})
	entries := ModelEntriesFromInfos([]provider.ModelInfo{{ID: id, InputSupport: map[string]bool{"image": true, "audio": false}}, {ID: id}})
	if entries[0].ModalitySupport["audio"] || !slices.Equal(entries[0].Modalities, []string{"image", "pdf"}) ||
		!slices.Contains(entries[1].Modalities, "audio") || !entries[1].ModalitySupport["audio"] {
		t.Fatal("account input evidence leaked across connections", entries)
	}
}

func TestModelEntryUsesListingCapabilities(t *testing.T) {
	for _, tc := range []struct {
		protocol, body string
	}{
		{"codex", `{"models":[{"slug":"new-card","input_modalities":["text","image"],"supports_parallel_tool_calls":true}]}`},
		{"ollama", `{"models":[{"name":"new-card","capabilities":["vision","tools"]}]}`},
		{"openai-responses", `{"data":[{"id":"new-card","supported_parameters":["tools"],"architecture":{"input_modalities":["text","file","image"]}}]}`},
	} {
		wire, _ := provider.ProtocolByID(tc.protocol)
		page, err := wire.(provider.ModelLister).DecodeModelsPage([]byte(tc.body))
		if err != nil || len(page.Models) != 1 {
			t.Fatalf("%s: listing: %v", tc.protocol, err)
		}
		entry := ModelEntriesFromInfos(page.Models)[0]
		if !slices.Equal(entry.Modalities, []string{"image"}) || !entry.SupportsTools {
			t.Errorf("%s: incorrect capabilities %+v", tc.protocol, entry)
		}
	}
}
