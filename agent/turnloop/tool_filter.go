package turnloop

import (
	"slices"

	"crude/agent/codexio"
	"crude/agent/provider"
	"crude/agent/tools"
	"crude/types/setting"
)

type CategoryToolConfig struct {
	AllowedTools []string
	DeniedTools  []string
}

func CategoryToolDefaults(category string) CategoryToolConfig {
	switch category {
	case CatResearcher:
		return CategoryToolConfig{
			AllowedTools: []string{
				"read_file", "glob_files", "grep_files", "list_directory", "transcribe_audio",
				"web_search", "web_fetch",
				"execute_command",
				"publish_report", "question",
				"update_plan", "get_plan",
				"wait",
				"capability_search", "capability_activate", "mcp_read_resource", "mcp_get_prompt",
				"agent_list", "agent_inspect", "agent_send", "agent_respond",
				"artifact_read", "agent_wait", "board_read",
			},
			DeniedTools: []string{
				"write_file", "edit_file", "delete_file", "move_file", "copy_file",
				"async_execute_command",
			},
		}
	case CatCrafter:
		return CategoryToolConfig{
			AllowedTools: nil,
			DeniedTools:  []string{"delete_file"},
		}
	case CatErrand:
		// Errand is the workspace's errand runner and has full control: no
		// allow-list and no denied tools. The user's permission mode is its
		// only limit.
		return CategoryToolConfig{}
	default:
		return CategoryToolConfig{}
	}
}

func FilterTools(allTools []tools.ToolDef, specAllowed []string, specDenied []string, category string, isSubAgent bool) []tools.ToolDef {
	return filterToolsWithCategory(allTools, specAllowed, specDenied, CategoryToolDefaults(category))
}

// FilterToolsForModel resolves tool identity before applying allow/deny lists.
// A patch is one complete tool, never a set of selectively disabled operations.
func FilterToolsForModel(allTools []tools.ToolDef, specAllowed, specDenied []string, category string, isSubAgent bool, model string) []tools.ToolDef {
	if !codexio.IsGPT(model) {
		return FilterTools(allTools, specAllowed, specDenied, category, isSubAgent)
	}
	cat := CategoryToolDefaults(category)
	cat.AllowedTools = patchToolNames(cat.AllowedTools)
	cat.DeniedTools = patchToolNames(cat.DeniedTools)
	return filterToolsWithCategory(tools.WithModelCommands(tools.ForModel(allTools, model), model), patchToolNames(specAllowed), patchToolNames(specDenied), cat)
}

// OffersReply reports whether the agent talks to the user through the reply
// tool while it works. The user's choice (setting.Agents.WorkMessages) wins;
// Auto follows what is known about the model.
func OffersReply(choice, model string, denied []string) bool {
	if choice == setting.WorkMessagesOff || slices.Contains(denied, tools.ReplyTool.Function.Name) {
		return false
	}
	return choice == setting.WorkMessagesOn || provider.HidesTextBesideTools(model)
}

// WithReply adds the reply tool when OffersReply allows it. It is the agent's
// only channel to the user then, so it goes on after the tool filters: an
// allow-list of task tools does not remove it, only an explicit deny does.
func WithReply(defs []tools.ToolDef, choice, model string, denied []string) []tools.ToolDef {
	if !OffersReply(choice, model, denied) {
		return defs
	}
	return append(slices.Clip(defs), tools.ReplyTool)
}

// ModelToolSelection resolves the same native aliases used by schema filtering.
// Runtime dispatch and model-facing permissions must not retain old names after
// the schema adapter offered apply_patch or exec_command instead.
func ModelToolSelection(allowed, denied []string, model string) ([]string, []string) {
	if codexio.IsGPT(model) {
		return patchToolNames(allowed), patchToolNames(denied)
	}
	return append([]string(nil), allowed...), append([]string(nil), denied...)
}

func patchToolNames(names []string) []string {
	result := make([]string, 0, len(names))
	for _, name := range names {
		if name == "write_file" || name == "edit_file" {
			name = "apply_patch"
		}
		result = append(result, name)
		if name == "execute_command" {
			result = append(result, "exec_command", "write_stdin")
		}
	}
	return result
}

func filterToolsWithCategory(allTools []tools.ToolDef, specAllowed, specDenied []string, catCfg CategoryToolConfig) []tools.ToolDef {
	filtered := allTools

	if len(catCfg.DeniedTools) > 0 {
		denied := makeStringSet(catCfg.DeniedTools)
		filtered = filterToolSlice(filtered, func(t tools.ToolDef) bool {
			return !denied[t.Function.Name]
		})
	}

	if len(catCfg.AllowedTools) > 0 {
		allowed := makeStringSet(catCfg.AllowedTools)
		filtered = filterToolSlice(filtered, func(t tools.ToolDef) bool {
			return allowed[t.Function.Name]
		})
	}

	if len(specDenied) > 0 {
		denied := makeStringSet(specDenied)
		filtered = filterToolSlice(filtered, func(t tools.ToolDef) bool {
			return !denied[t.Function.Name]
		})
	}

	if len(specAllowed) > 0 {
		allowed := makeStringSet(specAllowed)
		filtered = filterToolSlice(filtered, func(t tools.ToolDef) bool {
			return allowed[t.Function.Name]
		})
	}

	return filtered
}

func ApplyOrchestratorOverrides(filtered []tools.ToolDef) []tools.ToolDef {
	return append([]tools.ToolDef(nil), filtered...)
}

func makeStringSet(items []string) map[string]bool {
	s := make(map[string]bool, len(items))
	for _, item := range items {
		s[item] = true
	}
	return s
}

func filterToolSlice(tds []tools.ToolDef, pred func(tools.ToolDef) bool) []tools.ToolDef {
	result := make([]tools.ToolDef, 0, len(tds))
	for _, t := range tds {
		if pred(t) {
			result = append(result, t)
		}
	}
	return result
}
