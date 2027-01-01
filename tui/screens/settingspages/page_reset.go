package settingspages

import (
	"encoding/json"
	"reflect"
	"slices"
	"strings"

	"crude/types/setting"
)

// pageOwnership is the set of stored settings paths a page edits. Several
// pages share a stored section (Memory and the Memory Agent, Security and
// the Auto Review Agent, Code Intelligence and Language Servers), so a reset
// removes exactly the page's own paths and nothing a neighbor owns.
type pageOwnership struct {
	include [][]string
	exclude [][]string
}

// autoReviewIdentity are the Auto Review Agent fields edited on Agents; the
// rest of safety.auto_permission is the Auto Review Policy page.
// memoryAgentRecall are the memory settings that the Memory Agent page owns.
var memoryAgentRecall = [][]string{
	{"memory", "recall_during_work"}, {"memory", "recall_every_rounds"}, {"memory", "recall_account_id"},
	{"memory", "recall_model"}, {"memory", "recall_model_type"},
}

var autoReviewIdentity = [][]string{
	{"safety", "auto_permission", "enabled"}, {"safety", "auto_permission", "account_id"},
	{"safety", "auto_permission", "model"}, {"safety", "auto_permission", "provider"},
	{"safety", "auto_permission", "instructions"}, {"safety", "auto_permission", "service_tier"},
	{"safety", "auto_permission", "model_type"},
}

// pageOwnershipFor reports the paths a preference page owns. Collections
// (Accounts, Skills, MCP, Sources, Language Servers) and Network have no page
// reset: their items are reset or removed individually.
func pageOwnershipFor(category int, scope setting.Scope) (pageOwnership, bool) {
	switch category {
	case catAppearance:
		return pageOwnership{include: append([][]string{{"theme"}}, appearanceUIPaths...)}, true
	case catEditor:
		return pageOwnership{include: [][]string{{"editor"}}}, true
	case catLSP:
		include := [][]string{{"lsp"}, {"agents", "errand_quiet"}, {"agents", "errand_project_offers"}}
		if scope == setting.ScopeWorkspace {
			include = append(include, []string{"analysis"}, []string{"prediction"})
		}
		return pageOwnership{include: include, exclude: [][]string{{"lsp", "languages"}, {"lsp", "server_priorities"}}}, true
	case catUI:
		include := [][]string{{"ui"}}
		if scope == setting.ScopeApplication {
			include = append(include, []string{"updates"}, []string{"history"})
		} else {
			include = append(include, []string{"history", "enabled"})
		}
		return pageOwnership{include: include, exclude: append([][]string{{"ui", "desktop_notifications"}, {"ui", "usage_account"}, {"ui", "skip_lfs_track_confirmation"}}, appearanceUIPaths...)}, true
	case catNotifications:
		return pageOwnership{include: [][]string{{"ui", "desktop_notifications"}}}, true
	case catVoice:
		if scope != setting.ScopeApplication {
			return pageOwnership{}, false // a workspace cannot change voice
		}
		return pageOwnership{include: [][]string{{"voice"}}}, true
	case catGit:
		// The Git panel owns the repositories that a workspace leaves out.
		return pageOwnership{include: [][]string{{"git"}, {"ui", "skip_lfs_track_confirmation"}, {"safety", "agent_commits"}, {"safety", "agent_pushes"}}, exclude: [][]string{{"git", "excluded"}}}, true
	case catMemory:
		// The Memory Agent page owns how memories are chosen.
		return pageOwnership{include: [][]string{{"memory"}}, exclude: append([][]string{{"memory", "memory_category"}}, memoryAgentRecall...)}, true
	case catSafety:
		return pageOwnership{include: [][]string{{"safety"}}, exclude: [][]string{{"safety", "auto_permission"}, {"safety", "agent_commits"}, {"safety", "agent_pushes"}, {"safety", "full_access"}}}, true
	case catAutoReviewPolicy:
		return pageOwnership{include: [][]string{{"safety", "auto_permission"}}, exclude: autoReviewIdentity}, true
	case catHistory:
		return pageOwnership{include: [][]string{{"local_history"}}}, true
	case catTerminal:
		return pageOwnership{include: [][]string{{"terminal"}}}, true
	case catAcquisition:
		return pageOwnership{include: [][]string{{"capabilities", "acquisition"}}}, true
	case catAgents, catMain, catResearcher, catCrafter, catErrand:
		// The application agent catalog has no reset: built-in roles are edited
		// and named agents removed individually. A workspace returns the whole
		// catalog to the application's agents.
		if scope != setting.ScopeWorkspace {
			return pageOwnership{}, false
		}
		include := append([][]string{{"agents"}, {"memory", "memory_category"}}, autoReviewIdentity...)
		include = append(include, memoryAgentRecall...)
		return pageOwnership{include: include, exclude: [][]string{{"agents", "errand_quiet"}, {"agents", "errand_project_offers"}}}, true
	}
	return pageOwnership{}, false
}

// Appearance and General share the stored UI section. Use Appearance's field
// bindings to divide that section, rather than a second list of leaf names.
var appearanceUIPaths = func() [][]string {
	var paths [][]string
	for _, path := range controlFieldPaths[catAppearance] {
		if strings.HasPrefix(path, "ui.") {
			paths = append(paths, strings.Split(path, "."))
		}
	}
	slices.SortFunc(paths, slices.Compare[[]string])
	return paths
}()

// workspaceOverridesOwned reports that the workspace stores a value which the
// page owns, for the sections that several pages share.
func (m *Model) workspaceOverridesOwned(category int) bool {
	owner, _ := pageOwnershipFor(category, setting.ScopeWorkspace)
	for section, stored := range map[string]json.RawMessage{
		"ui": m.storedOverrides.UI, "theme": m.storedOverrides.Theme, "git": m.storedOverrides.Git, "safety": m.storedOverrides.Safety,
		"agents": m.storedOverrides.Agents, "history": m.storedOverrides.History,
	} {
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(stored, &keys)
		for key, value := range keys {
			if string(value) != "{}" && string(value) != "null" && owner.owns([]string{section, key}) {
				return true
			}
		}
	}
	return false
}

// owns reports whether path is one of the page's settings.
func (o pageOwnership) owns(path []string) bool {
	under := func(prefix []string) bool {
		return len(path) >= len(prefix) && slices.Equal(path[:len(prefix)], prefix)
	}
	if !slices.ContainsFunc(o.include, under) {
		return false
	}
	return !slices.ContainsFunc(o.exclude, under)
}

// resetEdits removes every stored value the page owns. Paths come from the
// settings type rather than stored values, so explicit false/zero choices are
// removed too and absent keys are harmless no-ops.
func (o pageOwnership) resetEdits() []setting.Edit {
	var edits []setting.Edit
	root := reflect.TypeFor[setting.App]()
	for _, include := range o.include {
		t, ok := fieldType(root, include)
		if !ok {
			continue
		}
		edits = appendRemovals(edits, include, t, o.exclude)
	}
	return edits
}

func appendRemovals(edits []setting.Edit, path []string, t reflect.Type, exclude [][]string) []setting.Edit {
	if slices.ContainsFunc(exclude, func(e []string) bool { return slices.Equal(e, path) }) {
		return edits
	}
	nested := slices.ContainsFunc(exclude, func(e []string) bool {
		return len(e) > len(path) && slices.Equal(e[:len(path)], path)
	})
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if !nested || t.Kind() != reflect.Struct {
		return append(edits, setting.Edit{Path: slices.Clone(path)})
	}
	for f := range t.Fields() {
		name := jsonName(f)
		if name == "" {
			continue
		}
		edits = appendRemovals(edits, append(slices.Clone(path), name), f.Type, exclude)
	}
	return edits
}

func fieldType(t reflect.Type, path []string) (reflect.Type, bool) {
	for _, key := range path {
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.Kind() != reflect.Struct {
			return nil, false
		}
		found := false
		for field := range t.Fields() {
			if jsonName(field) == key {
				t, found = field.Type, true
				break
			}
		}
		if !found {
			return nil, false
		}
	}
	return t, true
}

// jsonName is the field's settings path segment, matching SettingsEdits.
func jsonName(f reflect.StructField) string {
	if f.PkgPath != "" {
		return ""
	}
	name, _, _ := strings.Cut(f.Tag.Get("json"), ",")
	if name == "-" {
		return ""
	}
	if name == "" {
		return f.Name
	}
	return name
}

// PageResetEdits returns the edits that make the selected page inherit: in
// Workspace scope it drops the page's workspace choices, in Application scope
// its explicit application choices (built-in defaults apply).
func (m *Model) PageResetEdits() ([]setting.Edit, bool) {
	ownership, ok := pageOwnershipFor(m.selected, m.Scope())
	if !ok {
		return nil, false
	}
	return ownership.resetEdits(), true
}

// CanResetPage reports whether the selected page has a page reset.
func (m *Model) CanResetPage() bool {
	_, ok := pageOwnershipFor(m.selected, m.Scope())
	return ok
}
