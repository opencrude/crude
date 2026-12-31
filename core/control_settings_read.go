package core

import (
	"context"
	"encoding/json"
	"reflect"
	"slices"
	"strconv"
	"strings"

	"crude/types/control"
	"crude/types/setting"
)

// Settings reads are not the shell's bootstrap DTO. In particular a model
// should not need the provider roster, terminal probes or two copies of every
// preference just to determine one value.
type settingsRead struct {
	Scope  string `json:"scope"`
	Path   string `json:"path,omitempty"`
	Query  string `json:"query,omitempty"`
	Cursor string `json:"cursor,omitempty"`
}

// A settings query needs account identities, not endpoint configuration,
// credential material or the model cache used by the interactive picker.
type settingsAccount struct {
	Provider      string `json:"provider_id"`
	Label         string `json:"label"`
	Protocol      string `json:"protocol"`
	APIKeyPresent bool   `json:"api_key_present"`
	OAuthPresent  bool   `json:"oauth_present"`
}

// A peer may inspect the effective route and the session's explicit pins.
// Never expose unrelated configuration, URLs, credentials or instructions.
func peerConnectionField(name string) bool {
	switch name {
	case "main_agent", "value.Model", "value.ProviderID", "value.account_id", "value.APIStandard", "value.ThinkingEffort":
		return true
	}
	for _, prefix := range []string{"value.Agents.Categories.", "overrides."} {
		if path, ok := strings.CutPrefix(name, prefix); ok {
			// Only direct role fields. A key such as skill_modes.Model is
			// not a connection setting, even though its final name matches.
			role, field, found := strings.Cut(path, ".")
			if !found || role == "" {
				return false
			}
			switch field {
			case "Model", "Provider", "account_id", "APIStandard", "ThinkingEffort", "ModelModalities", "ModelSupportsTools", "ModelContextWindow", "ModelMaxOutput", "service_tier", "inherit":
				return true
			}
		}
	}
	return false
}

func (a *actor) prepareSettingsRead(in control.Request, peer bool) (func(context.Context) control.Result, func(control.Result) control.Result, bool) {
	var q settingsRead
	if err := controlDecode(in.Input, &q); err != nil {
		return controlFailure(in, control.Invalid, err.Error())
	}
	if len(q.Path)+len(q.Query) > 256 {
		return controlFailure(in, control.Invalid, "Use a shorter settings path or search.")
	}
	if q.Scope == "" {
		q.Scope = "workspace"
	}
	if peer && (in.CommandID != "settings.get" || q.Scope != "session") {
		return controlFailure(in, control.Denied, "Only session connection settings are available.")
	}
	var source any
	accounts := map[string]settingsAccount{}
	var overrides any
	var revision, base string
	switch q.Scope {
	case "application", "workspace":
		app := a.ws.AppDefaults()
		base = entityRevision(app)
		for id, account := range app.Accounts {
			accounts[id] = settingsAccount{Provider: account.ProviderID, Label: account.Label, Protocol: account.Connection.APIStandard, APIKeyPresent: account.APIKey != "", OAuthPresent: account.OAuth != nil}
		}
		if q.Scope == "application" {
			source = publicApp(app)
			revision = base
		} else {
			source = publicApp(a.ws.LoadAppSettings())
			edits := a.ws.LoadWorkspaceOverrides()
			revision = entityRevision(edits)
			overrides = publicWorkspaceOverrides(edits)
		}
		// This passive view shows the resolved choices even when the file has
		// no explicit value. It never writes these defaults back to the owner.
		if values, ok := source.(setting.App); ok {
			values.History.Enabled = new(values.History.EnabledValue())
			if values.History.HiddenSources == nil {
				values.History.HiddenSources = []string{}
			}
			if values.History.Folders == nil {
				values.History.Folders = []setting.HistoryFolder{}
			}
			policy := setting.ResolveErrandPolicy(values)
			values.Agents.ErrandQuiet = &policy.Quiet
			values.Agents.ErrandProjectOffers = &policy.ProjectOffers
			source = values
		}
	case "session":
		backend := a.ws.BackendSession(in.Target.SessionID)
		if backend == nil {
			return controlFailure(in, control.Unavailable, "Set target.session_id to an open session from session.list.")
		}
		snap := backend.SettingsSnapshots()
		source = publicSession(snap.Effective)
		revision = strconv.FormatUint(snap.Revision, 10)
	default:
		return controlFailure(in, control.Invalid, "scope must be application, workspace or session")
	}
	selection := q
	return func(ctx context.Context) control.Result {
		q := selection
		var overlay map[string]any
		if overrides != nil {
			raw, _ := json.Marshal(overrides)
			_ = json.Unmarshal(raw, &overlay)
		}
		page := map[string]any{"scope": q.Scope, "revision": revision}
		if q.Scope == "session" {
			page["session_id"] = in.Target.SessionID
			if peer {
				page["connection_only"] = true
			}
		}
		key := "effective"
		if q.Scope == "application" {
			key = "application"
		}
		if base != "" {
			page["application_revision"] = base
		}
		if q.Scope == "workspace" {
			page["workspace_revision"] = revision
		}
		// Bind continuation to the caller's exact selection and both layers.
		cursor := q.Cursor
		q.Cursor = ""
		stamp := entityRevision([]any{q, in.Target.SessionID, peer, revision, base, source})
		start := 0
		if cursor != "" {
			id, pos, _ := strings.Cut(cursor, ":")
			n, err := strconv.Atoi(pos)
			if err != nil || n < 1 || id != stamp {
				return failedControl(in, control.Stale, "Settings changed or the cursor is invalid. Repeat settings.get without cursor.")
			}
			start = n
		}
		overview := q.Path == "" && q.Query == ""
		var sections, protected, large []string
		values, explicit := map[string]any{}, map[string]any{}
		path := strings.ToLower(q.Path)
		if q.Scope == "session" && (path == "agents" || strings.HasPrefix(path, "agents.")) {
			path = "value." + path
		}
		words := strings.Fields(strings.ToLower(q.Query))
		index, returned, budget := 0, 0, 6200
		more := false
		visit := func(name string, v reflect.Value) {
			if more || ctx.Err() != nil || peer && !peerConnectionField(name) {
				return
			}
			section, _, _ := strings.Cut(name, ".")
			if !slices.Contains(sections, section) {
				sections = append(sections, section)
			}
			lower := strings.ToLower(name)
			if overview && !peer {
				switch lower {
				case "editor.tab_size", "editor.word_wrap", "theme.preset", "ui.use_nerd_font", "agents.enabled", "memory_enabled", "multi_agent", "main_agent", "value.model", "value.thinkingeffort":
				default:
					roleModel := strings.HasPrefix(lower, "agents.categories.") && strings.HasSuffix(lower, ".model")
					if !strings.HasPrefix(lower, "safety.auto_permission.") && !roleModel {
						return
					}
				}
			}
			if path != "" && lower != path && !strings.HasPrefix(lower, path+".") {
				return
			}
			search := lower
			if strings.Contains(lower, "auto_permission.") {
				search += " auto review reviewer approval"
			}
			for _, w := range words {
				if !strings.Contains(search, w) {
					return
				}
			}
			index++
			if index <= start {
				return
			}
			var raw json.RawMessage
			if settingVisible(name) {
				raw, _ = json.Marshal(v.Interface())
			}
			if len(raw) > 4096 {
				raw = json.RawMessage{}
			}
			cost := len(raw) + len(name) + 12
			if returned > 0 && (cost > budget || returned >= 64) {
				more = true
				return
			}
			if len(name) > 1024 {
				more = true
				return
			}
			budget -= cost
			returned++
			if raw == nil {
				protected = append(protected, name)
				return
			}
			if len(raw) == 0 {
				large = append(large, name)
				return
			}
			parts := strings.Split(name, ".")
			putSetting(values, parts, raw)
			var node any = overlay
			for _, part := range parts {
				m, _ := node.(map[string]any)
				node = m[part]
			}
			if node != nil {
				putSetting(explicit, parts, raw)
			}
		}
		controlSettingsWalk(reflect.ValueOf(source), "", visit)
		controlSettingsWalk(reflect.ValueOf(accounts), "accounts", visit)
		if ctx.Err() != nil {
			return failedControl(in, control.OperationFailed, "Settings read cancelled.")
		}
		if cursor != "" && start >= index {
			return failedControl(in, control.Invalid, "Cursor is outside the result. Repeat settings.get without cursor.")
		}
		page[key] = values
		if len(protected) > 0 {
			page["protected_fields"] = protected
		}
		if len(large) > 0 {
			page["large_fields"] = large
			page["hint"] = "Use settings.fields with the exact prefix to inspect a large value."
		}
		if len(explicit) > 0 {
			page["overrides"] = explicit
		}
		if overview || returned == 0 {
			page["sections"] = sections
			page["hint"] = `Use path for a section or field, or query for keywords. Auto Review: safety.auto_permission. Agent models: agents.Categories.`
			if peer {
				page["hint"] = `Only model and account settings are available. Use value.Agents.Categories.default for the main agent or overrides for session choices.`
			}
		}
		if more {
			if returned == 0 {
				return failedControl(in, control.Invalid, "A field name is too long. Narrow the settings path.")
			}
			q.Cursor = stamp + ":" + strconv.Itoa(start+returned)
			page["next"] = q
		}
		raw, err := json.Marshal(page)
		if err != nil || len(raw) > control.MaxValueBytes {
			return failedControl(in, control.Invalid, "Use settings.get with a narrower path or query.")
		}
		return control.Result{RequestID: in.ID, OperationID: in.ID, State: control.Committed, Output: raw}
	}, nil, true
}

func putSetting(dst map[string]any, path []string, value json.RawMessage) {
	for _, part := range path[:len(path)-1] {
		next, _ := dst[part].(map[string]any)
		if next == nil {
			next = map[string]any{}
			dst[part] = next
		}
		dst = next
	}
	dst[path[len(path)-1]] = value
}

// Read-only model choices and reviewer thresholds are not credentials. Never
// expose arbitrary launch arguments, URLs, credentials or instruction bodies.
func settingVisible(path string) bool {
	lower := strings.ToLower(strings.TrimPrefix(path, "value."))
	if strings.HasSuffix(lower, "url") || strings.HasSuffix(lower, "instructions") {
		return false
	}
	if strings.HasPrefix(path, "accounts.") {
		return true
	} // settingsAccount only
	if strings.HasPrefix(lower, "history.") {
		return true
	}
	if strings.HasPrefix(lower, "safety.auto_permission.") || lower == "multi_agent" || lower == "agents.enabled" || lower == "agents.errand_quiet" || lower == "agents.errand_project_offers" || lower == "agents.categories.errand.model" || lower == "agents.categories.errand.account_id" {
		return true
	}
	return !control.SettingsAuthority(strings.TrimPrefix(path, "value."))
}
