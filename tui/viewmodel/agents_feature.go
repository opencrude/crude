package viewmodel

import (
	"crude/tui/screens/decision"
	"crude/types/setting"
)

// agentsFeature is the shell state of the agent list: open agent prompts, the
// list sections and folded agents. AgentView keeps the selection.
type agentsFeature struct {
	headerMenu           *agentHeaderMenu
	privacyPending       string
	prompt               *agentPromptState
	prompts              []*agentPromptState
	chats, home          chatRowsCache   // the rows of the sidebar and of the start page
	openFamilies         map[string]bool // saved chats that show their agents
	familyRevision       uint64
	busy, unread         map[string]bool // open chats that work, and that finished unseen
	folded               map[string]bool // explicit fold decisions; absent follows descendant activity
	foldRevision         uint64
	pendingOrchestrators map[string]paneMenuOwner
	closing              map[string]*unusedAgentClose
	models               map[string][]setting.ModelEntry // the last answer of each account, for the lists of models
	foreign              foreignSessions                 // sessions of other agents in this folder
	stopping             map[*decision.Screen]stopPrompt
}
