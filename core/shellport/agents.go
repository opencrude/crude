package shellport

import (
	"context"
	"time"

	"crude/workspace/agentstate"
	"crude/workspace/subpane"
	"crude/workspace/terminalruntime"

	"crude/agent/provider"
	"crude/agent/session"
	"crude/types/conversation"
	"crude/types/statuscenter"
	"crude/workspace"
	"crude/workspace/commandrun"
)

// Agents is the agent inventory, turn control and blocking-prompt surface.
type Agents interface {
	// AgentMgr is the agent tree and flat index (replicated state holder).
	AgentMgr() *agentstate.Manager
	// PaneMgr is the sub-pane display state (replicated state holder).
	PaneMgr() *subpane.PaneManager
	// AdvanceAgentState advances domain-owned lifecycle transitions. A consumer
	// may choose any presentation cadence without governing accepted semantic
	// evidence.
	AdvanceAgentState(now time.Time) workspace.AgentReduction
	// AgentActivity projects one owner's lifecycle and conversation without I/O or
	// inferring status from the presence of a rendered leaf.
	AgentActivity(agentID string) statuscenter.AgentActivityView
	// AgentModelIdentity is the current configuration for a root and the producing
	// identity for a retained child. It never borrows another tab's active
	// backend.
	AgentModelIdentity(agentID string) conversation.TurnIdentity
	// AgentTurnActive reports the backend lifecycle for the session owning
	// agentID.
	AgentTurnActive(agentID string) bool
	// UsageSummary returns one explicitly scoped, non-overlapping rollup.
	UsageSummary(agentID string, scope statuscenter.UsageScope) (statuscenter.UsageSummary, bool)
	// ReviewOverrideForAgent returns the session opt-in, empty to follow the workspace.
	ReviewOverrideForAgent(id string) string
	// PrepareAgentReview captures the owner for an approval change off Update.
	PrepareAgentReview(id, sessionID, mode string) func(context.Context) error
	// PrepareChildConnection captures a change to this child, not its parent.
	PrepareChildConnection(id, sessionID string, choice conversation.TurnIdentity) func(context.Context) error
	// ShellRights is an exact agent projection. DecideShellAccess requires a person.
	ShellRights(id string) commandrun.AccessView
	DecideShellAccess(context.Context, commandrun.AccessDecision) (terminalruntime.Info, error)
	// YoloForAgent reports the owning session's current live safety policy.
	YoloForAgent(agentID string) bool
	// SetYoloForAgent updates the owning session's live safety policy.
	SetYoloForAgent(agentID string, enabled bool) bool
	// PlanModeForAgent reports Plan mode of the session that owns agentID.
	PlanModeForAgent(agentID string) bool
	// SetPlanModeForAgent persists Plan mode for the owning session; it does
	// I/O, so shells call it from a command, never on their UI thread.
	SetPlanModeForAgent(agentID string, enabled bool) error
	// PlanReviewForAgent reads the main agent's detached review without I/O.
	PlanReviewForAgent(agentID string) (conversation.PlanReview, bool)
	// OpenPlanRevision, EditPlanComment and SettlePlanReview do I/O. Call
	// them from commands, never on the UI thread.
	ReadPlanEvidence(ctx context.Context, agentID string, revision int, digest string) (string, error)
	OpenPlanRevision(agentID string, revision int) (string, error)
	EditPlanComment(agentID string, edit conversation.PlanCommentEdit) error
	SettlePlanReview(agentID string, settle conversation.PlanReviewSettle) (conversation.PlanReviewSettlement, error)
	// AgentCommands are the slash commands of the agent program that runs an
	// agent; empty for a model. It does I/O, so shells call it from a command.
	AgentCommands(ctx context.Context, agentID string) ([]conversation.AgentCommand, error)
	// GoalForAgent is the goal of the session whose main agent is agentID.
	GoalForAgent(agentID string) (conversation.Goal, bool)
	// GoalAction applies a workspace.Goal* action; it does I/O, so shells call
	// it from a command. present is false once the goal is cleared.
	GoalAction(agentID, action, objective string) (goal conversation.Goal, present bool, err error)
	// OpenQuestion is the oldest question of a main agent that waits for the
	// person while the agent goes on, and how many wait.
	OpenQuestion(agentID string) (*agentstate.Prompt, int)
	// LoopsForAgent reads the core's detached session schedule projection.
	LoopsForAgent(agentID string) []conversation.Loop
	// LoopAction persists a user action outside the UI thread.
	LoopAction(agentID, action, id, task string, interval time.Duration) error
	// ApplyAgentEvent is the single semantic ingress for already-owned backend
	// events. It never uses focus, terminal width, a renderer or a client's clock.
	// Identity-free service events are admitted only for existing owners, except
	// explicit child registration under an existing parent.
	ApplyAgentEvent(evt agentstate.Event) workspace.AgentReduction
	// ApplyAgentStatusEvent reduces an accepted agent event into workspace status.
	// Call after applying the event to the owning agent state; ingress owns
	// identity and stale-upload rejection. Like AgentManager, it requires
	// serialized admission.
	ApplyAgentStatusEvent(evt agentstate.Event)
	// AppendAgentMessages admits neutral evidence and optionally normalizes a
	// cold stopped transcript. UI projection helpers cannot mutate Conversation
	// directly.
	AppendAgentMessages(id string, messages []conversation.Message, stopped bool) bool
	// RegisterAgentRoot establishes inventory independently of any rendered shell.
	// Workspace lifecycle and all methods in this file require serialized callers.
	RegisterAgentRoot(id string) *agentstate.Node
	// ForgetAgentInventory removes a terminated subtree from the semantic owner.
	// Call only after CloseAgent has routed cancellation with its ownership
	// intact.
	ForgetAgentInventory(id string)
	// SyncAgentStatusInventory reconciles semantic lifecycle facts only. Selection
	// and visibility are deliberately absent from shared status authority.
	SyncAgentStatusInventory()
	// CancelAgent requests cancellation for one exact runtime generation.
	// Submission is not proof the control applied; the owner publishes the
	// authoritative outcome.
	CancelAgent(agentID string)
	// CloseAgent stops the agent. When a root closes, its saved conversation
	// leaves the live inventory and can be reopened from the session registry.
	CloseAgent(agentID string)
	// PrepareUnusedAgentClose never requests cancellation. Run on a worker;
	// after success, apply on the local owner. Replicas receive publication
	// instead of applying any lifecycle change themselves.
	PrepareUnusedAgentClose(agentID string) (run func(context.Context) bool, apply func() bool)
	// BeginAgentCancellation publishes the stopping boundary independently of a
	// shell. Execution cancellation is separately routed to the exact backend.
	BeginAgentCancellation(id string) bool
	// SteerAgent publishes genuine human steering to one exact active run. Durable
	// delivery, epoch fencing and context admission are owned by Collaboration.
	SteerAgent(agentID string, input provider.UserInput) bool
	// ResolveQuestion sends formatted question answers, with each answer's
	// attachments by answer key, to the owning orchestrator.
	ResolveQuestion(agentID, blockID string, answers, questions map[string]string, references map[string][]string, cancelled bool) bool
	// RejectQuestion reports a frontend validation failure without attributing it
	// to the user. The model receives actionable feedback and can retry the tool.
	RejectQuestion(agentID, blockID, detail string) bool
	// ResolveConfirmation sends a request-correlated permission response to the
	// owning orchestrator.
	ResolveConfirmation(agentID, blockID, choice string) bool
	// RetryAgentRecovery captures an exact owner in the UI and does its durable
	// resume work off Update. It never switches tabs or consumes the composer.
	PrepareAgentRecovery(agentID, incidentID string, generation uint64) func() error
	PrepareCancelAgentRecovery(agentID, incidentID string, generation uint64) func() error
	// RejectAgentRecoveryCancellation restores only the incident whose Stop was
	// rejected. A replaced recovery or newer turn is never changed by a late
	// reply.
	RejectAgentRecoveryCancellation(id, incident string)
	PrepareAsyncCommandTermination(agentID string, ref commandrun.Ref) (func() error, error)
	// PrepareOpenCommandView captures the command owner; its body opens a
	// private, read-only resource through the existing terminal service.
	PrepareOpenCommandView(agentID string, ref commandrun.Ref, owner terminalruntime.Controller, cols, rows int) (func(context.Context) (terminalruntime.Info, error), error)
	// PrepareCompactForAgent registers lifecycle ownership synchronously so the
	// TUI can paint and cancel the operation before its tea.Cmd begins I/O.
	PrepareCompactForAgent(agentID string) (session.PreparedCompaction, conversation.CompactResultMsg)
	// HydrateSubAgents rebuilds completed review and unfinished recovery surfaces
	// under the root. Hydration never revives execution.
	HydrateSubAgents(parentID string) []string
	// PrepareAgentInputAdmission reserves an exact owner/generation without I/O.
	// Frontends call it while handling the submit gesture, then run the matching
	// commit in a command before projecting or clearing the accepted draft.
	PrepareAgentInputAdmission(agentID string, input provider.UserInput, draftRevision uint64) (*session.InputAdmissionIntent, error)
	// CommitAgentInputAdmission performs the durable publication off the UI
	// thread.
	CommitAgentInputAdmission(ctx context.Context, intent *session.InputAdmissionIntent) session.InputAdmissionResult
	// ApplyAgentInputAdmission commits the visible accepted input on the same
	// owner as runtime output. Only the originating client consumes its draft
	// afterward.
	ApplyAgentInputAdmission(intent *session.InputAdmissionIntent, result session.InputAdmissionResult, input provider.UserInput, labels []string) bool
	PrepareSkillInput(ctx context.Context, agentID, id, arguments string) (provider.UserInput, error)
}
