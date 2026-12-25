package viewmodel

import (
	"sync"
	"sync/atomic"

	"crude/agent/prompthistory"
	"crude/agent/provider"
	"crude/agent/session"
	"crude/tui/input"
	"crude/tui/screens/shellinput"
	"crude/tui/ui"
	"crude/workspace"
)

// composerFeature is the shell state that keeps composer drafts in sync with
// the core.
type composerFeature struct {
	// Composer state changes at session activation, never from Paint. Warm
	// sessions retain their editor; cold persisted drafts load asynchronously.
	hydratedFor *workspace.Session
	draftEpoch  uint64
	draftClient *composerDraftClient
	draftErr    error
	// draftOwners has one owner for each session ID. A core restart can
	// publish a session again as a new object; it keeps the same draft.
	draftOwners   map[string]*composerDraftOwner
	draftWrites   sync.WaitGroup
	draftStopping atomic.Bool
	input         input.Model
	agentCommands agentCommandList
	// firstInputs are first messages for new sessions whose tab is
	// still pending; each is sent once its session reaches this shell.
	firstInputs map[string][]provider.UserInput
	// carried has the prompts of cleared conversations until they are in the
	// composer of a new agent, oldest first. They outlive a workspace switch.
	carried        []*carriedDraft
	admissions     map[*session.InputAdmissionIntent]struct{}
	attachmentOpen *attachmentOpenState
	pastedText     []pastedTextStoredMsg
	// attachTarget is the draft that opened Attach files.
	attachTarget      composerTarget
	history           *prompthistory.Store
	historyPath       string
	historyGeneration uint64
	rect              ui.Rect
	screen            *shellinput.Screen
}
