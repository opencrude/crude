package coreprotocol

import (
	"time"

	"crude/workspace/transcript"

	"crude/types/setting"
	"crude/workspace"
	"crude/workspace/terminalruntime"
)

// ConversationUpdate carries only transcript changes. Agent metadata is sent
// separately when it changes, not repeated for every text suffix.
type ConversationUpdate struct {
	AgentID       string
	LastTokenTime time.Time
	Delta         transcript.Delta
}

// WorkspaceUpdate is one atomic publication from the retained workspace. A
// snapshot is only a boundary/reset; ordinary publications contain changed data,
// never instructions to fetch it in a chain of round trips.
type WorkspaceUpdate struct {
	Snapshot        *WorkspaceSnapshot
	Changes         AgentChangesResult
	Conversations   []ConversationUpdate
	Sessions        *SessionSnapshotList
	Files           []FileChange
	Reductions      []workspace.AgentReduction
	Notices         []workspace.AgentNotice
	TerminalEffects []terminalruntime.EffectsMsg
}

// WorkspaceState is a conflated state-topic value, independently sequenced
// from the workspace log. Exactly one projection is present for its topic.
type WorkspaceState struct {
	Registry      *SessionRegistry
	Settings      *SettingsFetchResult
	AgentDefaults *setting.Agents
	Status        *StatusSnapshot
	LSP           *LSPSnapshot
	Terminals     *TerminalInfos
	Git           *GitSnapshotResult
	Board         *BoardSnapshotResult
	Presence      *PresenceSnapshot
	Fault         *Fault
}

const (
	TopicStatus            = "state.status"
	TopicSettings          = "state.settings"
	TopicLSP               = "state.lsp"
	TopicTerminalInventory = "state.terminals"
	TopicRegistry          = "state.registry"
	TopicGit               = "state.git"
	TopicBoard             = "state.board"
)
