package provider

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// OpenRouterDirectory lists suggestions, never a constraint on typed IDs.
// Only exact endpoint tags carry prices. A base slug can cover many variants.
type OpenRouterDirectory struct {
	Providers []string             `json:"providers,omitempty"`
	Endpoints []OpenRouterEndpoint `json:"endpoints,omitempty"`
	Stale     bool                 `json:"stale,omitempty"`
}

// OpenRouterEndpoint keeps unknown rates and uptime distinct from zero.
// Status is the gateway's own code, not a local decision about eligibility.
type OpenRouterEndpoint struct {
	Tag          string   `json:"tag"`
	Quantization string   `json:"quantization,omitempty"`
	Status       *int     `json:"status,omitempty"`
	Uptime       *float64 `json:"uptime_last_5m,omitempty"`
	Input        *float64 `json:"input_usd_per_token,omitempty"`
	Output       *float64 `json:"output_usd_per_token,omitempty"`
	CacheRead    *float64 `json:"cache_read_usd_per_token,omitempty"`
	CacheWrite   *float64 `json:"cache_write_usd_per_token,omitempty"`
}

var errDirectory = errors.New("could not list OpenRouter providers")

// FetchOpenRouterDirectory uses the account's API base and network policy.
// The directory API speaks bearer auth by default, independent of chat wire.
// Never redirect an account header or fall back from a proxy to a public API.
func (p *Provider) FetchOpenRouterDirectory(ctx context.Context, model string) (OpenRouterDirectory, error) {
	var empty OpenRouterDirectory
	if !p.SupportsOpenRouter() {
		return empty, errDirectory
	}
	path := "providers"
	if model != "" {
		author, slug, ok := strings.Cut(model, "/")
		if !ok || !validRouteName(model) || strings.ContainsAny(model, `\%?#`) ||
			author == "" || author == "." || author == ".." || slug == "" || slug == "." || slug == ".." || strings.Contains(slug, "/") {
			return empty, errDirectory
		}
		path = "models/" + model + "/endpoints"
	}
	c, err := p.Client()
	if err != nil {
		return empty, errDirectory
	}
	defer c.hc.CloseIdleConnections()
	base, err := resolveAPIBase(p.BaseURL, "")
	if err != nil {
		return empty, errDirectory
	}
	c.headerSource = p.headerSource(&OpenAIStandard{}, "")
	timeout := c.dial.RequestTimeout
	if timeout <= 0 {
		timeout = listingRequestTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	resp, err := withoutRedirects(c).do(ctx, http.MethodGet, joinPath(base, path), nil)
	if err != nil {
		return empty, errDirectory
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return empty, errDirectory
	}
	body, err := readBounded(resp.Body, maxModelsResponseBytes)
	if err != nil {
		return empty, errDirectory
	}
	return decodeOpenRouterDirectory(body, model)
}

func decodeOpenRouterDirectory(body []byte, model string) (OpenRouterDirectory, error) {
	var result OpenRouterDirectory
	if model == "" {
		var reply struct {
			Data []struct{ Slug string }
		}
		if json.Unmarshal(body, &reply) != nil || reply.Data == nil {
			return result, errDirectory
		}
		for _, row := range reply.Data {
			if validProviderSlug(row.Slug) {
				result.Providers = append(result.Providers, row.Slug)
			}
		}
		if len(reply.Data) > 0 && len(result.Providers) == 0 {
			return result, errDirectory
		}
	} else {
		var reply struct {
			Data struct {
				ID        string
				Endpoints []struct {
					Tag, Quantization string
					Status            *int
					Uptime            *float64 `json:"uptime_last_5m"`
					Pricing           map[string]json.RawMessage
				}
			}
		}
		if json.Unmarshal(body, &reply) != nil || reply.Data.Endpoints == nil {
			return result, errDirectory
		}
		// Some routing suffixes (e.g. :nitro) resolve to the underlying model.
		base, _, _ := strings.Cut(model, ":")
		if id := reply.Data.ID; id != "" && id != model && id != base {
			return result, errDirectory
		}
		for _, row := range reply.Data.Endpoints {
			if !validProviderSlug(row.Tag) {
				continue
			}
			if slug, _, variant := strings.Cut(row.Tag, "/"); variant {
				result.Providers = append(result.Providers, slug)
			}
			result.Providers = append(result.Providers, row.Tag)
			if !validRouteName(row.Quantization) {
				row.Quantization = ""
			}
			if row.Uptime != nil && (*row.Uptime < 0 || *row.Uptime > 100) {
				row.Uptime = nil
			}
			result.Endpoints = append(result.Endpoints, OpenRouterEndpoint{
				Tag: row.Tag, Quantization: row.Quantization, Status: row.Status, Uptime: row.Uptime,
				Input: listedRate(row.Pricing["prompt"]), Output: listedRate(row.Pricing["completion"]),
				CacheRead: listedRate(row.Pricing["input_cache_read"]), CacheWrite: listedRate(row.Pricing["input_cache_write"]),
			})
		}
		if len(reply.Data.Endpoints) > 0 && len(result.Endpoints) == 0 {
			return result, errDirectory
		}
	}
	slices.Sort(result.Providers)
	result.Providers = slices.Compact(result.Providers)
	return result, nil
}
