package viewmodel

import (
	"crude/tui/screens/activitylist"
	"crude/tui/screens/decision"
)

// agentsFeature is the shell state of the agent list: open agent prompts, the
// list sections and folded agents. AgentView keeps the selection.
type agentsFeature struct {
	headerMenu     *agentHeaderMenu
	privacyPending string
	prompt         *agentPromptState
	prompts        []*agentPromptState
	// The Agents view's open sections for this attachment, its section specs
	// published every frame, and the cached Previous agents rows.
	accordion            agentSectionState
	sectionSpecs         [3]activitylist.Section
	folded               map[string]bool // explicit fold decisions; absent follows descendant activity
	foldRevision         uint64
	pendingOrchestrators map[string]paneMenuOwner
	closing              map[string]*unusedAgentClose
	previousRows         previousAgentRows
	stopping             map[*decision.Screen]stopPrompt
}
