package settingspages

import (
	"context"
	"maps"
	"math"
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"

	"crude/agent/provider"
	"crude/tui/ui"
	"crude/types/usertext"
)

const (
	openRouterNav    = "openrouter-routing"
	openRouterScope  = "openrouter-scope"
	openRouterOpen   = "settings.account.openrouter"
	openRouterRemove = "settings.account.remove-model-rule"
	// No exact model ID can be a space; the shared picker trims typed IDs.
	openRouterDefaults = " "
	openRouterTitle    = "OpenRouter routing"
	openRouterPickHelp = "Choose Account defaults, or choose or enter an exact model ID."
)

// OpenRouter rule fields keep their raw values, including unfinished numbers,
// for the life of the enclosing account draft. Selecting another model only
// changes which fields the form shows; only Update account writes settings.
type openRouterEditor struct {
	open                bool
	picker              *ui.FieldState
	rules               map[string]*ui.FormModel // empty key is the account default
	revision            uint64
	options             []ui.FormOption
	directoryModel      string
	directoryNotice     string
	directoryGeneration uint64
	cancelDirectory     context.CancelFunc
	view                *ui.FormModel
	viewModel           string
}

func (e *accountEdit) routingAvailable() bool {
	return e != nil && (e.draft.SupportsOpenRouter() || e.draft.Connection.OpenRouter != nil)
}

func (e *accountEdit) routingOpen() bool {
	return e != nil && !e.connecting && e.routing != nil && e.routing.open
}

func (e *accountEdit) routingRevision() uint64 {
	if e != nil && e.routing != nil {
		return e.routing.revision
	}
	return 0
}

func (e *accountEdit) initOpenRouterEditor() {
	if e.routing != nil {
		return
	}
	r := &openRouterEditor{
		picker: ui.ModelFieldState(openRouterScope, "Rules for", openRouterDefaults, nil, openRouterPickHelp),
		rules:  make(map[string]*ui.FormModel),
	}
	var defaults provider.OpenRouterRule
	if saved := e.draft.Connection.OpenRouter; saved != nil {
		defaults = saved.Default
		for id, rule := range saved.Models {
			r.rules[id] = r.ruleForm(id, rule)
		}
	}
	r.rules[""] = r.ruleForm("", defaults)
	e.routing = r
	e.syncOpenRouterModels()
}

func (r *openRouterEditor) modelID() string {
	if value := r.picker.Value.String(); value != openRouterDefaults {
		return value
	}
	return ""
}

func (r *openRouterEditor) selectModel(id string) {
	if id != r.directoryModel {
		r.resetDirectory()
	}
	value := id
	if id == "" {
		value = openRouterDefaults
	}
	r.picker.Value = ui.StringValue(value)
	r.picker.Initial, r.picker.Dirty = r.picker.Value, false
	r.picker.Errors = nil
	if r.rules[id] == nil {
		r.rules[id] = r.ruleForm(id, provider.OpenRouterRule{})
	}
	r.syncProviderFields()
}

func (e *accountEdit) syncOpenRouterModels() {
	if e.routing == nil {
		return
	}
	r := e.routing
	options := ui.ModelOptions(e.check.entries)
	seen := map[string]bool{}
	for _, option := range options {
		seen[option.ID] = true
	}
	for _, id := range slices.Sorted(maps.Keys(r.rules)) {
		if id != "" && !seen[id] && (id == r.modelID() || r.rules[id].AnyDirty() || !openRouterRuleFromForm(r.rules[id]).Empty()) {
			options = append(options, ui.FormOption{ID: id, Label: id})
		}
	}
	r.picker.Options = append([]ui.FormOption{{ID: openRouterDefaults, Label: "Account defaults"}}, options...)
	r.picker.Loading, r.picker.LoadMessage = e.check.running, "Fetching models…"
	r.picker.Description = openRouterPickHelp
	if e.check.err != "" {
		r.picker.Description = "Could not list models. Enter the exact model ID or check the account."
	} else if r.modelID() != "" {
		r.picker.Description = "A model can tighten account limits. Leave fields empty to use the account settings."
	}
}

func (m *Model) openRouterView() *ui.FormModel {
	e := m.accountEditor
	r := e.routing
	id := r.modelID()
	if r.view == nil || r.viewModel != id {
		r.viewModel = id
		fields := []*ui.FieldState{
			r.picker, ui.ReadOnlyFieldState("openrouter-cost", "Cache costs",
				"A provider change can miss the cache and raise input costs.", "Allow one provider to pin it. A provider order replaces automatic cache routing."),
		}
		fields = append(fields, r.rules[id].Fields()...)
		r.view = formModel(fields...)
		r.view.OnChanged(func(fieldID string) {
			if fieldID == openRouterScope {
				r.selectModel(r.modelID())
				e.syncOpenRouterModels()
			} else {
				r.revision++
				if field := r.rules[id].Field(fieldID); field != nil && field.AllowCustomValue {
					r.syncSlugOptions(field)
				}
			}
			r.picker.Errors = nil
			m.accountError = ""
		})
	}
	for _, field := range r.view.Fields() {
		field.Disabled = m.accountBusy
	}
	return r.view
}

func (m *Model) openRouterModels() tea.Cmd {
	e := m.accountEditor
	if !e.routingOpen() || !e.draft.SupportsOpenRouter() || e.check.done && e.check.err == "" {
		return nil
	}
	return m.fetchAccountEditorModels()
}

func slugOptions(ids []string) []ui.FormOption {
	out := make([]ui.FormOption, 0, len(ids))
	for _, id := range ids {
		out = append(out, ui.FormOption{ID: id, Label: id})
	}
	return out
}

func (r *openRouterEditor) syncSlugOptions(field *ui.FieldState) {
	options := r.options
	if field.ID == "openrouter-quantizations" {
		options = slugOptions([]string{"int4", "int8", "fp4", "mxfp4", "nvfp4", "fp6", "fp8", "mxfp8", "fp16", "bf16", "fp32", "unknown"})
	}
	for _, id := range field.Value.Strings() {
		if !slices.ContainsFunc(options, func(option ui.FormOption) bool { return option.ID == id }) {
			options = append(slices.Clip(options), ui.FormOption{ID: id, Label: id})
		}
	}
	field.Options = options
}

func (r *openRouterEditor) ruleForm(model string, rule provider.OpenRouterRule) *ui.FormModel {
	inherit, blank := "OpenRouter default", "Leave empty to use OpenRouter's routing."
	if model != "" {
		inherit, blank = "Use account setting", "Leave empty to use the account setting."
	}
	choices := func(id, label, value, help string, opts ...ui.FormOption) *ui.FieldState {
		field := ui.SelectFieldState(id, label, value, append([]ui.FormOption{{Label: inherit}}, opts...), help)
		field.Placeholder = inherit
		return field
	}
	restrict := func(id, label string, on bool, option, help string) *ui.FieldState {
		value := ""
		if on {
			value = "on"
		}
		return choices(id, label, value, help, ui.FormOption{ID: "on", Label: option})
	}
	list := func(id, label string, initial []string, help string) *ui.FieldState {
		value := ui.StringsValue(initial)
		f := &ui.FieldState{
			ID: id, Label: label, Type: ui.FieldMultiSelect, Value: value, Initial: value,
			Placeholder: inherit, Description: help, AllowCustomValue: true,
		}
		r.syncSlugOptions(f)
		return f
	}
	fallback := ""
	if rule.AllowFallbacks != nil {
		fallback = "deny"
		if *rule.AllowFallbacks {
			fallback = "allow"
		}
	}
	fields := []*ui.FieldState{
		list("openrouter-only", "Allowed providers", rule.Only, "Only use providers on this list. You can also enter a provider ID. "+blank),
		list("openrouter-ignore", "Excluded providers", rule.Ignore, "Do not use providers on this list. You can also enter a provider ID."),
		list("openrouter-order", "Provider order", rule.Order, "Pick providers in order. An explicit order replaces automatic cache routing. Leave empty to keep it."),
		choices("openrouter-fallbacks", "Fallback providers", fallback, "Allow another eligible provider when the first one fails.",
			ui.FormOption{ID: "allow", Label: "Allow"}, ui.FormOption{ID: "deny", Label: "Block"}),
		advancedSettings("Show sorting, privacy, price and performance settings."),
		ui.SeparatorFieldState("openrouter-selection", "Provider selection"),
		choices("openrouter-sort", "Sort providers by", rule.Sort, "Change which eligible providers OpenRouter tries first.",
			ui.FormOption{ID: "price", Label: "Price"}, ui.FormOption{ID: "latency", Label: "Latency"}, ui.FormOption{ID: "throughput", Label: "Throughput"}),
		choices("openrouter-partition", "Group by model", rule.SortPartition, "Choose a sort order first. Group by model to try the primary model first. Otherwise, rank all endpoints together.",
			ui.FormOption{ID: "model", Label: "Group by model"}, ui.FormOption{ID: "none", Label: "Sort all endpoints together"}),
		list("openrouter-quantizations", "Quantizations", rule.Quantizations, "Only use endpoints with one of these number formats. "+blank),
		restrict("openrouter-parameters", "Request parameters", rule.RequireParameters, "Require all", "Only use providers that accept all the parameters in the request."),
		ui.SeparatorFieldState("openrouter-privacy", "Data privacy"),
		choices("openrouter-collection", "Data collection", rule.DataCollection, "Choose whether to use providers that collect your data.",
			ui.FormOption{ID: "allow", Label: "Allow"}, ui.FormOption{ID: "deny", Label: "Block"}),
		restrict("openrouter-zdr", "Zero data retention", rule.ZDR, "Require", "Only use endpoints that do not retain request data."),
		restrict("openrouter-distillable", "Distillation rights", rule.EnforceDistillableText, "Require", "Only use models whose output you can use to train another model."),
		ui.SeparatorFieldState("openrouter-price", "Price limits"),
		openRouterNumber("openrouter-max-input", "Max input price", rule.MaxInputPrice, "USD / 1M tokens", blank),
		openRouterNumber("openrouter-max-output", "Max output price", rule.MaxOutputPrice, "USD / 1M tokens", blank),
		openRouterNumber("openrouter-max-request", "Max request fee", rule.MaxRequestPrice, "USD / request", "This limit does not include token charges. "+blank),
		openRouterNumber("openrouter-max-image", "Max image price", rule.MaxImagePrice, "USD / image", blank),
	}
	// The gateway accepts any subset of these cutoffs. Fields stay typed and
	// share the price editor's number validation and draft handling.
	for _, group := range []struct {
		id, title, unit string
		values          map[string]float64
	}{
		{"min-throughput", "Preferred minimum throughput", "tokens/s", rule.MinThroughput},
		{"max-latency", "Preferred maximum latency", "s", rule.MaxLatency},
	} {
		prefix := "openrouter-" + group.id
		fields = append(fields, ui.SeparatorFieldState(prefix, group.title))
		for _, key := range provider.OpenRouterPercentiles() {
			var initial *float64
			if n, ok := group.values[key]; ok {
				initial = &n
			}
			label := strings.ToUpper(key)
			if key == "p50" {
				label = "P50 (median)"
			}
			fields = append(fields, openRouterNumber(prefix+"-"+key, label, initial, group.unit, "OpenRouter prefers endpoints that meet all these targets. It can still use others."))
		}
	}
	return formModel(fields...)
}

func openRouterNumber(id, label string, n *float64, unit, help string) *ui.FieldState {
	text := ""
	if n != nil {
		text = strconv.FormatFloat(*n, 'f', -1, 64)
	}
	field := ui.TextFieldState(id, label, text, help)
	field.Unit = unit
	field.Validator = func(value ui.FieldValue) []string {
		if _, ok := parseOpenRouterNumber(value.String()); !ok {
			return []string{"Enter a non-negative number or leave it empty."}
		}
		return nil
	}
	return field
}

func parseOpenRouterNumber(value string) (*float64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, true
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || n < 0 || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil, false
	}
	return &n, true
}

func openRouterRuleFromForm(form *ui.FormModel) provider.OpenRouterRule {
	value := func(id string) string { return form.Field("openrouter-" + id).Value.String() }
	list := func(id string) []string {
		if values := form.Field("openrouter-" + id).Value.Strings(); len(values) != 0 {
			return values
		}
		return nil
	}
	number := func(id string) *float64 {
		n, _ := parseOpenRouterNumber(value(id))
		return n
	}
	cutoffs := func(id string) map[string]float64 {
		var limits map[string]float64
		for _, key := range provider.OpenRouterPercentiles() {
			if n := number(id + "-" + key); n != nil {
				if limits == nil {
					limits = make(map[string]float64)
				}
				limits[key] = *n
			}
		}
		return limits
	}
	rule := provider.OpenRouterRule{
		Only: list("only"), Ignore: list("ignore"), Order: list("order"),
		DataCollection: value("collection"), ZDR: value("zdr") == "on",
		RequireParameters: value("parameters") == "on", EnforceDistillableText: value("distillable") == "on",
		Sort: value("sort"), SortPartition: value("partition"), Quantizations: list("quantizations"),
		MinThroughput: cutoffs("min-throughput"), MaxLatency: cutoffs("max-latency"),
		MaxInputPrice: number("max-input"), MaxOutputPrice: number("max-output"),
		MaxRequestPrice: number("max-request"), MaxImagePrice: number("max-image"),
	}
	if fallback := value("fallbacks"); fallback != "" {
		rule.AllowFallbacks = new(fallback == "allow")
	}
	return rule
}

func (r *openRouterEditor) value() *provider.OpenRouterRouting {
	var out *provider.OpenRouterRouting
	for id, form := range r.rules {
		out = out.SetRule(id, openRouterRuleFromForm(form))
	}
	return out
}

func (r *openRouterEditor) invalidNumber() bool {
	for _, form := range r.rules {
		for _, field := range form.Fields() {
			if field.HasErrors() {
				return true
			}
		}
	}
	return false
}

// validateOpenRouterEditor picks the draft view and field to reveal when an
// individual number or a combined provider rule prevents the account save.
func (m *Model) validateOpenRouterEditor() error {
	e := m.accountEditor
	route := e.draft.Connection.OpenRouter
	if e.routing != nil {
		for _, id := range slices.Sorted(maps.Keys(e.routing.rules)) {
			form := e.routing.rules[id]
			form.ValidateAll()
			for _, field := range form.Fields() {
				if field.HasErrors() {
					e.routing.selectModel(id)
					e.syncOpenRouterModels()
					e.routing.open = true
					return usertext.InputError("Check the highlighted routing field.")
				}
			}
		}
	}
	if route != nil && !e.draft.SupportsOpenRouter() {
		err := usertext.InputError("Use an OpenRouter address or clear the OpenRouter routing rules.")
		m.fieldAt(catAccounts, accountFieldEndpoint).Errors = []string{err.Error()}
		return err
	}
	if id, err := route.InvalidRule(); err != nil {
		e.initOpenRouterEditor()
		r := e.routing
		r.open = true
		r.selectModel(id)
		e.syncOpenRouterModels()
		r.picker.Errors = []string{usertext.Reason(err)}
		return err
	}
	return nil
}

func (e *accountEdit) removeOpenRouterModel() {
	r := e.routing
	if id := r.modelID(); id != "" {
		delete(r.rules, id)
		r.selectModel("")
		r.revision++
		e.syncOpenRouterModels()
	}
}
