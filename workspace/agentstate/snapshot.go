package agentstate

import (
	"time"

	"crude/types/conversation"
	"crude/types/reasoning"
	"crude/types/recovery"
	"crude/types/statuscenter"
	"crude/workspace/commandrun"
	"crude/workspace/transcript"
)

// Snapshot is detached semantic data; it includes no selected/hidden tab,
// width-dependent pane, service handle, logger or producer-owned mutable value.
type Snapshot struct {
	ShellAccess                                         commandrun.AccessView
	ID, ParentID, SessionID, Label, Model, Category     string
	Streaming, Thinking, Running, Cancelling, Completed bool
	Status                                              string
	TurnIdentity                                        conversation.TurnIdentity
	RuntimeIdentity                                     conversation.RuntimeEventIdentity
	ReasoningMode                                       reasoning.Kind
	Recovery                                            recovery.Status
	Yolo                                                bool
	ReviewOverride                                      string
	PendingConnection                                   conversation.TurnIdentity
	PlanMode                                            bool
	// Goal is the main agent's session goal; children have none.
	Goal *conversation.Goal
	// PlanReview is present only on a main agent with proposals.
	PlanReview           *conversation.PlanReview
	Loops                []conversation.Loop
	ActiveCompaction     transcript.TurnStatus
	LastTokenTime        time.Time
	Messages             []conversation.Message
	ConversationRevision uint64
	Prompt               *Prompt
	Usage                statuscenter.UsageSummary
	Activity             statuscenter.AgentActivityView
	// Question is the oldest question that waits for the person while the agent
	// goes on, and Questions is how many there are.
	Question  *Prompt
	Questions int
}

// InstallSnapshot installs metadata into a client-owned read mirror without
// replaying events, tools or lifecycle transitions. Transcript installation is a
// separate revision-checked Conversation.InstallDelta transaction.
func (a *State) InstallSnapshot(snapshot Snapshot) {
	a.ID = snapshot.ID
	a.Streaming, a.Thinking = snapshot.Streaming, snapshot.Thinking
	a.Running, a.Cancelling, a.Completed = snapshot.Running, snapshot.Cancelling, snapshot.Completed
	a.Status, a.TurnIdentity = snapshot.Status, snapshot.TurnIdentity
	a.runtimeIdentity = snapshot.RuntimeIdentity
	a.ReasoningMode, a.Recovery = snapshot.ReasoningMode, snapshot.Recovery
	a.LastTokenTime, a.ActiveCompaction = snapshot.LastTokenTime, snapshot.ActiveCompaction
	a.terminal = !snapshot.Running && !snapshot.Thinking && !snapshot.Streaming
	a.PendingBlockID = ""
	if snapshot.Prompt != nil {
		a.PendingBlockID = snapshot.Prompt.BlockID
	}
}
