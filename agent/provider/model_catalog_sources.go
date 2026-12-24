package provider

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
)

// ModelSource is a public dataset, independent of configured provider accounts.
type ModelSource struct{ ID, URL, Format string }

// sourceEndpoint lets tests and air-gapped runs replace one public dataset
// URL. Every source has its own override, so a hermetic run can point all of
// them away from the internet.
func sourceEndpoint(env, fallback string) string {
	if endpoint := strings.TrimSpace(os.Getenv(env)); endpoint != "" {
		return endpoint
	}
	return fallback
}

func DefaultModelSources() []ModelSource {
	return []ModelSource{
		{ID: "openrouter", URL: sourceEndpoint("OPENROUTER_MODELS_URL", "https://openrouter.ai/api/v1/models"), Format: "openrouter"},
		{ID: "models.dev", URL: sourceEndpoint("MODELS_DEV_URL", "https://models.dev/api.json"), Format: "models.dev"},
		{ID: "litellm", URL: sourceEndpoint("LITELLM_MODELS_URL", "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json"), Format: "litellm"},
	}
}

// inputSupport interprets the same declaration in public and authenticated
// model lists. Generic file input does not establish native PDF support.
func inputSupport(input []string) map[string]bool {
	if input == nil {
		return nil
	}
	out := map[string]bool{}
	for _, modality := range KnownModalities() {
		out[modality] = slices.Contains(input, modality)
	}
	if slices.Contains(input, "file") && !slices.Contains(input, ModalityPDF) {
		delete(out, ModalityPDF)
	}
	return out
}

func parseModelSource(format string, body []byte) (map[string]ModelMeta, error) {
	models := map[string]ModelMeta{}
	add := func(id string, meta ModelMeta) {
		id = strings.ToLower(strings.TrimSpace(id))
		if id == "" || len(id) > 512 {
			return
		}
		for _, modality := range KnownModalities() {
			if meta.ModalitySupport[modality] {
				meta.Modalities = append(meta.Modalities, modality)
			}
		}
		models[id] = meta
	}
	switch format {
	case "models.dev":
		var data map[string]struct {
			Models map[string]struct {
				Cost *struct {
					Input, Output float64
					CacheRead     float64  `json:"cache_read"`
					CacheWrite    *float64 `json:"cache_write"`
				} `json:"cost"`
				Limit      struct{ Context, Output int } `json:"limit"`
				Modalities struct{ Input []string }      `json:"modalities"`
				Tools      *bool                         `json:"tool_call"`
			}
		}
		if err := json.Unmarshal(body, &data); err != nil {
			return nil, err
		}
		// Many resellers list the same bare ID with different inputs. The
		// OpenRouter section names publishers as publisher/id. Use a unique
		// publisher's own bare card for capabilities, not a reseller chosen
		// by alphabetical order. Do not mix endpoint limits or prices.
		publishers := make(map[string]string)
		for qualified := range data["openrouter"].Models {
			publisher, id, ok := strings.Cut(qualified, "/")
			if !ok || publisher == "" || strings.Contains(id, "/") {
				continue
			}
			if _, exists := publishers[id]; exists {
				publisher = ""
			}
			publishers[id] = publisher
		}
		// Sorting keeps duplicate provider entries deterministic.
		providers := make([]string, 0, len(data))
		for id := range data {
			providers = append(providers, id)
		}
		slices.Sort(providers)
		for _, providerID := range providers {
			for id, entry := range data[providerID].Models {
				if _, exists := models[strings.ToLower(id)]; exists {
					continue
				}
				if publisher := publishers[id]; publisher != "" {
					if direct, ok := data[publisher].Models[id]; ok {
						if direct.Modalities.Input != nil {
							entry.Modalities = direct.Modalities
						}
						if direct.Tools != nil {
							entry.Tools = direct.Tools
						}
					}
				}
				meta := ModelMeta{ContextWindow: entry.Limit.Context, MaxOutput: entry.Limit.Output, ModalitySupport: inputSupport(entry.Modalities.Input)}
				if entry.Cost != nil {
					meta.InputPrice, meta.OutputPrice, meta.CacheReadPrice, meta.PricingKnown = entry.Cost.Input/1e6, entry.Cost.Output/1e6, entry.Cost.CacheRead/1e6, true
					if entry.Cost.CacheWrite != nil && *entry.Cost.CacheWrite >= 0 {
						meta.CacheWritePrice, meta.CacheWriteKnown = *entry.Cost.CacheWrite/1e6, true
					}
				}
				if entry.Tools != nil {
					meta.ToolsKnown, meta.SupportsTools = true, *entry.Tools
				}
				add(id, meta)
			}
		}
	case "openrouter":
		// Public and account model lists use the same gateway schema. A
		// signed-in account listing must never populate the global catalog.
		page, err := (&OpenAIStandard{}).DecodeModelsPage(body)
		if err != nil {
			return nil, err
		}
		for _, model := range page.Models {
			meta := ModelMeta{ContextWindow: model.ContextWindow, MaxOutput: model.MaxOutput, ModalitySupport: model.InputSupport}
			if model.ToolSupport != nil {
				meta.ToolsKnown, meta.SupportsTools = true, *model.ToolSupport
			}
			if price := model.Prices; price != nil {
				meta.InputPrice, meta.OutputPrice, meta.PricingKnown = price.InputPricePerToken, price.OutputPricePerToken, true
				meta.CacheReadPrice, meta.CacheWritePrice, meta.CacheWriteKnown = price.InputCachedPricePerToken, price.CacheWritePricePerToken, price.CacheWriteKnown
			}
			add(model.ID, meta)
		}
	case "litellm":
		var data map[string]json.RawMessage
		if err := json.Unmarshal(body, &data); err != nil {
			return nil, err
		}
		for id, raw := range data {
			if id == "sample_spec" {
				continue
			}
			var entry struct {
				Context     int      `json:"max_input_tokens"`
				Output      int      `json:"max_output_tokens"`
				InputPrice  *float64 `json:"input_cost_per_token"`
				OutputPrice *float64 `json:"output_cost_per_token"`
				CachePrice  float64  `json:"cache_read_input_token_cost"`
				WritePrice  *float64 `json:"cache_creation_input_token_cost"`
				Image       *bool    `json:"supports_vision"`
				PDF         *bool    `json:"supports_pdf_input"`
				Audio       *bool    `json:"supports_audio_input"`
				Video       *bool    `json:"supports_video_input"`
				Tools       *bool    `json:"supports_function_calling"`
			}
			if err := json.Unmarshal(raw, &entry); err != nil {
				return nil, fmt.Errorf("model %s: %w", id, err)
			}
			meta := ModelMeta{ContextWindow: entry.Context, MaxOutput: entry.Output, ModalitySupport: map[string]bool{}}
			for modality, value := range map[string]*bool{ModalityImage: entry.Image, ModalityPDF: entry.PDF, ModalityAudio: entry.Audio, ModalityVideo: entry.Video} {
				if value != nil {
					meta.ModalitySupport[modality] = *value
				}
			}
			if entry.InputPrice != nil && entry.OutputPrice != nil && *entry.InputPrice >= 0 && *entry.OutputPrice >= 0 {
				meta.InputPrice, meta.OutputPrice, meta.CacheReadPrice, meta.PricingKnown = *entry.InputPrice, *entry.OutputPrice, entry.CachePrice, true
				if entry.WritePrice != nil && *entry.WritePrice >= 0 {
					meta.CacheWritePrice, meta.CacheWriteKnown = *entry.WritePrice, true
				}
			}
			if entry.Tools != nil {
				meta.ToolsKnown, meta.SupportsTools = true, *entry.Tools
			}
			add(id, meta)
		}
	default:
		return nil, fmt.Errorf("unknown model source format %q", format)
	}
	if len(models) == 0 || len(models) > 100000 {
		return nil, fmt.Errorf("invalid source model count %d", len(models))
	}
	return models, nil
}
