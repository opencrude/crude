package provider

import (
	_ "embed"
	"fmt"
	"maps"
	"math"
	"net/url"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"crude/types/usertext"
)

// Suggested provider slugs from https://openrouter.ai/api/v1/providers,
// 2026-12-22. Never use this snapshot to validate user choices: new, private
// and region-specific endpoint IDs need not appear in the public directory.
//
//go:embed openrouter_providers.txt
var openRouterProviders string

// OpenRouterProviders returns a fresh list of suggestions for the route picker.
func OpenRouterProviders() []string { return strings.Fields(openRouterProviders) }

// IsOpenRouterURL recognizes the public and regional OpenRouter API bases.
// A custom proxy, lookalike host or unrelated Chat Completions server must
// never acquire OpenRouter-specific requests through substring matching.
func IsOpenRouterURL(base string) bool {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		u.Fragment != "" || strings.TrimSuffix(u.EscapedPath(), "/") != "/api/v1" {
		return false
	}
	switch strings.TrimSuffix(strings.ToLower(u.Host), ":443") {
	case "openrouter.ai", "eu.openrouter.ai", "us.openrouter.ai":
		return true
	}
	return false
}

// SupportsOpenRouter reports a gateway capability, independent of the model
// and chat wire. An explicit OpenRouter account may use its own proxy.
func (a Account) SupportsOpenRouter() bool {
	return a.ProviderID == "openrouter" || IsOpenRouterURL(a.Connection.ProviderURL)
}

// SupportsOpenRouter uses the same account identity as Settings.
func (p *Provider) SupportsOpenRouter() bool {
	return p != nil && (Account{ProviderID: p.ID, Connection: Template{ProviderURL: p.BaseURL}}).SupportsOpenRouter()
}

// OpenRouterRouting holds the account's hard limits and exact model rules.
// A model may narrow a limit, never silently relax it.
type OpenRouterRouting struct {
	Default OpenRouterRule            `json:"default"`
	Models  map[string]OpenRouterRule `json:"models,omitempty"`
}

// OpenRouterRule uses provider slugs, not display names. Token price caps
// are USD per million; request and image caps are USD per item. A nil cap is
// unspecified; zero is an explicit ceiling.
type OpenRouterRule struct {
	Only                   []string           `json:"only,omitempty"`
	Ignore                 []string           `json:"ignore,omitempty"`
	Order                  []string           `json:"order,omitempty"`
	AllowFallbacks         *bool              `json:"allow_fallbacks,omitempty"`
	RequireParameters      bool               `json:"require_parameters,omitempty"`
	DataCollection         string             `json:"data_collection,omitempty"`
	ZDR                    bool               `json:"zdr,omitempty"`
	EnforceDistillableText bool               `json:"enforce_distillable_text,omitempty"`
	Quantizations          []string           `json:"quantizations,omitempty"`
	Sort                   string             `json:"sort,omitempty"`
	SortPartition          string             `json:"sort_partition,omitempty"`
	MinThroughput          map[string]float64 `json:"preferred_min_throughput,omitempty"`
	MaxLatency             map[string]float64 `json:"preferred_max_latency,omitempty"`
	MaxInputPrice          *float64           `json:"max_input_price,omitempty"`
	MaxOutputPrice         *float64           `json:"max_output_price,omitempty"`
	MaxRequestPrice        *float64           `json:"max_request_price,omitempty"`
	MaxImagePrice          *float64           `json:"max_image_price,omitempty"`
}

// OpenRouterPercentiles lists the performance cutoffs accepted by the gateway.
func OpenRouterPercentiles() [4]string { return [4]string{"p50", "p75", "p90", "p99"} }

func copyScalar[T any](p *T) *T {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func (r OpenRouterRule) clone() OpenRouterRule {
	r.Only = slices.Clone(r.Only)
	r.Ignore = slices.Clone(r.Ignore)
	r.Order = slices.Clone(r.Order)
	r.Quantizations = slices.Clone(r.Quantizations)
	r.AllowFallbacks = copyScalar(r.AllowFallbacks)
	r.MinThroughput = maps.Clone(r.MinThroughput)
	r.MaxLatency = maps.Clone(r.MaxLatency)
	r.MaxInputPrice = copyScalar(r.MaxInputPrice)
	r.MaxOutputPrice = copyScalar(r.MaxOutputPrice)
	r.MaxRequestPrice = copyScalar(r.MaxRequestPrice)
	r.MaxImagePrice = copyScalar(r.MaxImagePrice)
	return r
}

func (r *OpenRouterRouting) clone() *OpenRouterRouting {
	if r == nil {
		return nil
	}
	out := &OpenRouterRouting{Default: r.Default.clone(), Models: maps.Clone(r.Models)}
	for id, rule := range out.Models {
		out.Models[id] = rule.clone()
	}
	return out
}

// Empty distinguishes no choices from an explicit zero price or no fallbacks.
func (r OpenRouterRule) Empty() bool {
	return len(r.Only)+len(r.Ignore)+len(r.Order)+len(r.Quantizations) == 0 &&
		r.AllowFallbacks == nil && !r.RequireParameters && r.DataCollection == "" &&
		!r.ZDR && !r.EnforceDistillableText && r.Sort == "" && r.SortPartition == "" &&
		len(r.MinThroughput) == 0 && len(r.MaxLatency) == 0 && r.MaxInputPrice == nil &&
		r.MaxOutputPrice == nil && r.MaxRequestPrice == nil && r.MaxImagePrice == nil
}

// SetRule updates a detached account draft. An empty model selects the
// default, an empty rule removes it, and no rules means no request override.
// Callers must store the result and validate the full draft before saving.
func (r *OpenRouterRouting) SetRule(model string, rule OpenRouterRule) *OpenRouterRouting {
	if r == nil {
		r = &OpenRouterRouting{}
	}
	switch {
	case model == "":
		r.Default = rule.clone()
	case rule.Empty():
		delete(r.Models, model)
		if len(r.Models) == 0 {
			r.Models = nil
		}
	default:
		if r.Models == nil {
			r.Models = make(map[string]OpenRouterRule)
		}
		r.Models[model] = rule.clone()
	}
	if r.Default.Empty() && len(r.Models) == 0 {
		return nil
	}
	return r
}

// Validate checks all rules, including saved rules affected by a new limit.
func (r *OpenRouterRouting) Validate() error {
	_, err := r.InvalidRule()
	return err
}

// InvalidRule returns the exact model to show in the editor when a rule
// prevents saving. An empty ID denotes account defaults.
func (r *OpenRouterRouting) InvalidRule() (string, error) {
	if r == nil {
		return "", nil
	}
	if err := r.Default.validate(); err != nil {
		return "", err
	}
	for _, model := range slices.Sorted(maps.Keys(r.Models)) {
		if !validRouteName(model) {
			return model, usertext.InputError("Choose a model or enter its exact ID.")
		}
		if r.Models[model].Empty() {
			return model, fmt.Errorf("%s: set a routing preference or remove the rule", model)
		}
		if _, err := r.Effective(model); err != nil {
			return model, fmt.Errorf("%s: %w", model, err)
		}
	}
	return "", nil
}

func validRouteName(name string) bool {
	return name != "" && utf8.ValidString(name) && !strings.ContainsFunc(name, func(c rune) bool {
		return unicode.IsSpace(c) || unicode.IsControl(c) || c == ','
	})
}

// A provider slug includes its endpoint variants, but not a different
// provider with the same prefix (e.g. "foo" does not cover "foo-ai").
func coversSlug(list []string, name string) bool {
	for _, slug := range list {
		if name == slug || strings.HasPrefix(name, slug+"/") {
			return true
		}
	}
	return false
}

func (r OpenRouterRule) validate() error {
	for _, list := range [][]string{r.Only, r.Ignore, r.Order, r.Quantizations} {
		seen := make(map[string]bool, len(list))
		for _, name := range list {
			if !validRouteName(name) || strings.Contains(name, "//") || strings.Trim(name, "/") != name {
				return usertext.InputError("Use provider or quantization IDs without spaces.")
			}
			if seen[name] {
				return fmt.Errorf("%s is listed twice. Keep one entry", name)
			}
			seen[name] = true
		}
	}
	for _, name := range r.Only {
		if coversSlug(r.Ignore, name) {
			return fmt.Errorf("%s is both allowed and excluded. Change one list", name)
		}
	}
	for _, name := range r.Order {
		if coversSlug(r.Ignore, name) || len(r.Only) != 0 && !coversSlug(r.Only, name) {
			return fmt.Errorf("%s is not allowed. Remove it from the preferred order", name)
		}
	}
	switch r.DataCollection {
	case "", "allow", "deny":
	default:
		return usertext.InputError("Choose whether providers can collect data.")
	}
	switch r.Sort {
	case "", "price", "latency", "throughput":
	default:
		return usertext.InputError("Choose price, latency or throughput for provider sorting.")
	}
	if r.SortPartition != "" && (r.Sort == "" || r.SortPartition != "model" && r.SortPartition != "none") {
		return usertext.InputError("Choose a sort order and a valid grouping for providers.")
	}
	percentiles := OpenRouterPercentiles()
	for _, limits := range []map[string]float64{r.MinThroughput, r.MaxLatency} {
		for key, n := range limits {
			if !slices.Contains(percentiles[:], key) || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
				return usertext.InputError("Enter a non-negative number for p50, p75, p90 or p99.")
			}
		}
	}
	for _, n := range []*float64{r.MaxInputPrice, r.MaxOutputPrice, r.MaxImagePrice, r.MaxRequestPrice} {
		if n != nil && (*n < 0 || math.IsNaN(*n) || math.IsInf(*n, 0)) {
			return usertext.InputError("Enter a non-negative number for each price and performance limit.")
		}
	}
	return nil
}

// Effective resolves an exact model against the account. Preferences can
// change per model. Never let a model weaken cost, privacy or provider limits.
func (r *OpenRouterRouting) Effective(model string) (OpenRouterRule, error) {
	if r == nil {
		return OpenRouterRule{}, nil
	}
	d := r.Default.clone()
	m, ok := r.Models[model]
	if !ok {
		return d, d.validate()
	}
	if err := m.validate(); err != nil {
		return OpenRouterRule{}, err
	}
	if len(m.Only) != 0 {
		for _, name := range m.Only {
			if len(d.Only) != 0 && !coversSlug(d.Only, name) {
				return OpenRouterRule{}, fmt.Errorf("%s is outside the account's allowed providers", name)
			}
		}
		d.Only = slices.Clone(m.Only)
	}
	for _, name := range m.Ignore {
		if !coversSlug(d.Ignore, name) {
			d.Ignore = append(d.Ignore, name)
		}
	}
	// A model may exclude part of an inherited allowlist. Do not send an
	// empty only list: that would silently switch back to all providers.
	if len(d.Only) != 0 && len(m.Only) == 0 {
		d.Only = slices.DeleteFunc(d.Only, func(s string) bool { return coversSlug(d.Ignore, s) })
		if len(d.Only) == 0 {
			return OpenRouterRule{}, usertext.InputError("This rule excludes every allowed provider. Keep at least one.")
		}
	}
	if len(m.Order) != 0 || m.Sort != "" {
		d.Order, d.Sort, d.SortPartition = slices.Clone(m.Order), m.Sort, m.SortPartition
	} else {
		d.Order = slices.DeleteFunc(d.Order, func(s string) bool {
			return coversSlug(d.Ignore, s) || len(d.Only) != 0 && !coversSlug(d.Only, s)
		})
	}
	if len(m.Quantizations) != 0 {
		for _, q := range m.Quantizations {
			if len(d.Quantizations) != 0 && !slices.Contains(d.Quantizations, q) {
				return OpenRouterRule{}, fmt.Errorf("%s is outside the account's allowed quantizations", q)
			}
		}
		d.Quantizations = slices.Clone(m.Quantizations)
	}
	if m.AllowFallbacks != nil {
		if d.AllowFallbacks != nil && !*d.AllowFallbacks && *m.AllowFallbacks {
			return OpenRouterRule{}, usertext.InputError("The account does not allow fallback providers.")
		}
		d.AllowFallbacks = copyScalar(m.AllowFallbacks)
	}
	if m.DataCollection != "" {
		if d.DataCollection == "deny" && m.DataCollection == "allow" {
			return OpenRouterRule{}, usertext.InputError("The account does not allow data collection.")
		}
		d.DataCollection = m.DataCollection
	}
	d.RequireParameters = d.RequireParameters || m.RequireParameters
	d.ZDR = d.ZDR || m.ZDR
	d.EnforceDistillableText = d.EnforceDistillableText || m.EnforceDistillableText
	if len(m.MaxLatency) > 0 {
		d.MaxLatency = maps.Clone(m.MaxLatency)
	}
	if len(m.MinThroughput) > 0 {
		d.MinThroughput = maps.Clone(m.MinThroughput)
	}
	for _, cap := range []struct {
		base  **float64
		model *float64
	}{
		{&d.MaxInputPrice, m.MaxInputPrice}, {&d.MaxOutputPrice, m.MaxOutputPrice},
		{&d.MaxRequestPrice, m.MaxRequestPrice}, {&d.MaxImagePrice, m.MaxImagePrice},
	} {
		if cap.model == nil {
			continue
		}
		if *cap.base != nil && *cap.model > **cap.base {
			return OpenRouterRule{}, usertext.InputError("A model price limit exceeds the account limit. Lower it or leave it empty.")
		}
		*cap.base = copyScalar(cap.model)
	}
	return d, d.validate()
}

// routeScopeExtras keeps continuation, compaction and feature observations
// scoped to the effective route, not unrelated choices for other models.
func (p *Provider) routeScopeExtras(model string, extras map[string]any) (map[string]any, error) {
	if p.openRouter == nil {
		return extras, nil
	}
	out := maps.Clone(extras)
	if out == nil {
		out = make(map[string]any)
	}
	if err := p.applyOpenRouter(model, out); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// applyOpenRouter is the last step before encoding a model request. Always
// resolve the requested model, not the default selected in an agent editor.
// In particular, search may use an entirely different model on the account.
func (p *Provider) applyOpenRouter(model string, body map[string]any) error {
	if p == nil || p.openRouter == nil {
		return nil
	}
	if !p.SupportsOpenRouter() {
		return usertext.InputError("Check the OpenRouter account address before sending a request.")
	}
	if _, exists := body["provider"]; exists {
		return usertext.InputError("Two provider rules apply. Check the OpenRouter account settings.")
	}
	if id, exists := body["model"]; exists && id != model || body["models"] != nil {
		return usertext.InputError("The request changes the selected model. Check the OpenRouter account settings.")
	}
	rule, err := p.openRouter.Effective(model)
	if err != nil {
		return err
	}
	if !rule.Empty() {
		body["provider"] = rule.request()
	}
	return nil
}

func (r OpenRouterRule) request() map[string]any {
	wire := make(map[string]any)
	for key, ids := range map[string][]string{"only": r.Only, "ignore": r.Ignore, "order": r.Order, "quantizations": r.Quantizations} {
		if len(ids) > 0 {
			wire[key] = ids
		}
	}
	if r.AllowFallbacks != nil {
		wire["allow_fallbacks"] = *r.AllowFallbacks
	}
	if r.RequireParameters {
		wire["require_parameters"] = true
	}
	if r.ZDR {
		wire["zdr"] = true
	}
	if r.EnforceDistillableText {
		wire["enforce_distillable_text"] = true
	}
	if r.DataCollection != "" {
		wire["data_collection"] = r.DataCollection
	}
	if r.SortPartition != "" {
		wire["sort"] = map[string]string{"by": r.Sort, "partition": r.SortPartition}
	} else if r.Sort != "" {
		wire["sort"] = r.Sort
	}
	if len(r.MinThroughput) > 0 {
		wire["preferred_min_throughput"] = r.MinThroughput
	}
	if len(r.MaxLatency) > 0 {
		wire["preferred_max_latency"] = r.MaxLatency
	}
	price := make(map[string]float64)
	for key, limit := range map[string]*float64{"prompt": r.MaxInputPrice, "completion": r.MaxOutputPrice, "request": r.MaxRequestPrice, "image": r.MaxImagePrice} {
		if limit != nil {
			price[key] = *limit
		}
	}
	if len(price) != 0 {
		wire["max_price"] = price
	}
	return wire
}
