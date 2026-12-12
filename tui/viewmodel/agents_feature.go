package viewmodel

import (
	"crude/tui/screens/activitylist"
)

// agentsFeature is the shell state of the agent list: open agent prompts, the
// list sections and folded agents. AgentView keeps the selection.
type agentsFeature struct {
	prompt  *agentPromptState
	prompts []*agentPromptState
	// The Agents view's open sections for this attachment, its section specs
	// published every frame, and the cached Previous agents rows.
	accordion            agentSectionState
	sectionSpecs         [2]activitylist.Section
	folded               map[string]bool // explicit fold decisions; absent follows descendant activity
	foldRevision         uint64
	pendingOrchestrators map[string]bool
	previousRows         previousAgentRows
	stopping             stopTarget
}
