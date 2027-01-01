package coreprotocol

import (
	"crude/types/conversation"
	"crude/types/setting"
	"crude/types/statuscenter"
	"crude/types/voicelink"
	"crude/workspace"
	"crude/workspace/commandrun"
	"crude/workspace/localhistory"
)

// Workspace-owner operations a connected shell requests. Each names its exact
// agent/session target; none depends on which tab a shell has selected.
const (
	AgentYolo = "agent.yolo"
	// ShellAccess accepts a human choice on an attached shell only.
	ShellAccess = "shell.access"
	// AgentReview changes the session's opt-in to bounded review, not its limits.
	AgentReview = "agent.review"
	// ChildConnection selects a connection for one live or stopped child.
	ChildConnection     = "agent.child_connection"
	AgentPlanMode       = "agent.plan_mode"
	AgentPlanEvidence   = "agent.plan_evidence"
	AgentPlanReviewOpen = "agent.plan_review_open"
	AgentPlanComment    = "agent.plan_comment"
	AgentPlanSettle     = "agent.plan_review_settle"
	AgentGoal           = "agent.goal"
	AgentLoop           = "agent.loop"
	AgentAppendMessages = "agent.append_messages"
	AgentRecover        = "agent.recover"
	AgentRecoverCancel  = "agent.recover_cancel"
	AgentStopCommand    = "agent.stop_command"
	AgentCompact        = "agent.compact"
	AgentCommands       = "agent.commands"
	// CommandViewOpen creates a private terminal mirror; all subsequent
	// operations use the existing terminal row, stream and lease contracts.
	CommandViewOpen       = "command_view.open"
	WorkspaceOpenFolder   = "workspace.open_folder"
	WorkspaceStartup      = "workspace.startup"
	WorkspaceOverrides    = "workspace.overrides"
	WorkspaceOverridesSet = "workspace.overrides_save"
	HistoryUndoScopes     = "history.undo_scopes"
	GitStagePaths         = "git.stage_paths"
	GitUnstagePaths       = "git.unstage_paths"
	GitExplain            = "git.explain"
	GitCommitMessage      = "git.commit_message"
	VoiceAnswer           = "voice.answer"
	VoiceModels           = "voice.models"
	GitCommitModel        = "git.commit_model"
	// CancelRequest cancels the requester's own in-flight job.
	CancelRequest = "request.cancel"
)

type CancelRequestPayload struct {
	RequestID string `json:"request_id"`
}

// ShellAccessRequest carries one human decision, never an OS credential.
type ShellAccessRequest struct{ Decision commandrun.AccessDecision }

type AgentYoloRequest struct {
	AgentID string `json:"agent_id"`
	Enabled bool   `json:"enabled"`
}

// AgentReviewRequest chooses manual (off), automatic (on) or inherited (empty) review.
type AgentReviewRequest struct {
	AgentID   string `json:"agent_id"`
	SessionID string `json:"session_id"`
	Mode      string `json:"mode"`
}

// ChildConnectionRequest fences the child's requested change by turn generation.
type ChildConnectionRequest struct {
	AgentID   string                    `json:"agent_id"`
	SessionID string                    `json:"session_id"`
	Choice    conversation.TurnIdentity `json:"choice"`
}

// AgentPlanModeRequest sets Plan mode for the session that owns AgentID.
type AgentPlanModeRequest struct {
	AgentID string `json:"agent_id"`
	Enabled bool   `json:"enabled"`
}

type AgentPlanReviewOpenRequest struct {
	AgentID  string
	Revision int
}

type AgentPlanReviewOpenResult struct {
	Path string
}

type AgentPlanEvidenceRequest struct {
	AgentID  string
	Revision int
	Digest   string
}

type AgentPlanEvidenceResult struct {
	Text string
}

type AgentPlanCommentRequest struct {
	AgentID string
	Edit    conversation.PlanCommentEdit
}

type AgentPlanSettleRequest struct {
	AgentID string
	Settle  conversation.PlanReviewSettle
}

type AgentPlanSettleResult struct {
	Settlement conversation.PlanReviewSettlement
}

// AgentGoalRequest applies one user action (workspace.GoalSet, …) to the
// goal of the session whose main agent is AgentID.
type AgentGoalRequest struct {
	AgentID   string `json:"agent_id"`
	Action    string `json:"action"`
	Objective string `json:"objective,omitempty"`
}

// AgentGoalResult is the goal after the action; Goal is nil once cleared.
type AgentGoalResult struct {
	Goal  *conversation.Goal `json:"goal,omitempty"`
	Error *Fault             `json:"error,omitempty"`
}

// AgentLoopRequest applies an explicit user action to an exact session loop.
// Interval is a time.Duration in nanoseconds, not a wall-clock deadline.
type AgentLoopRequest struct {
	AgentID  string `json:"agent_id"`
	Action   string `json:"action"`
	ID       string `json:"id,omitempty"`
	Prompt   string `json:"prompt,omitempty"`
	Interval int64  `json:"interval,omitempty"`
}

type AppendMessagesRequest struct {
	AgentID  string                 `json:"agent_id"`
	Messages []conversation.Message `json:"messages"`
	Stopped  bool                   `json:"stopped,omitempty"`
}

// RecoveryRequest fences an exact recovery incident and runtime generation.
type RecoveryRequest struct {
	AgentID    string `json:"agent_id"`
	IncidentID string `json:"incident_id"`
	Generation uint64 `json:"generation"`
}

type StopCommandRequest struct {
	AgentID string         `json:"agent_id"`
	Ref     commandrun.Ref `json:"ref"`
}

type CommandViewOpenRequest struct {
	AgentID string         `json:"agent_id"`
	Ref     commandrun.Ref `json:"ref"`
	Cols    int            `json:"cols"`
	Rows    int            `json:"rows"`
}

// AgentCommandsResult holds the slash commands of an agent program.
type AgentCommandsResult struct {
	Commands []conversation.AgentCommand
}

type AgentIDRequest struct {
	AgentID string `json:"agent_id"`
}

// BoolResult reports whether the exact target accepted the operation.
type BoolResult struct {
	OK    bool   `json:"ok"`
	Error *Fault `json:"error,omitempty"`
}

// StartupResult transfers pending startup diagnostics exactly once.
type StartupResult struct {
	Issues        []statuscenter.OperationIssue `json:"issues,omitempty"`
	RegistryError *Fault                        `json:"registry_error,omitempty"`
}

type OverridesResult struct {
	Overrides     setting.WorkspaceOverrides `json:"overrides"`
	AgentDefaults setting.Agents             `json:"agent_defaults"`
}

type UndoScopesRequest struct {
	SessionID string `json:"session_id"`
	AgentID   string `json:"agent_id"`
}

type UndoScopesResult struct {
	Scopes []localhistory.MessageScope `json:"scopes"`
}

type GitPathsRequest struct {
	RepositoryRoot string   `json:"repository,omitempty"`
	Paths          []string `json:"paths"`
}

// GitExplainRequest asks about one reviewed commit, range or conflict.
type GitExplainRequest struct {
	RepositoryRoot string
	Selection      workspace.GitHelpRequest
}

// GitExplainResult contains no executable operation.
type GitExplainResult struct{ Answer workspace.GitHelpResult }

type CommitMessageRequest struct {
	RepositoryRoot string `json:"repository,omitempty"`
	// Stage names the files that the commit stages first.
	Stage []string `json:"stage,omitempty"`
}

type CommitMessageResult struct {
	Message string `json:"message"`
}

// VoiceAnswerRequest asks what the person's spoken words mean for a request
// that waits for them.
type VoiceAnswerRequest struct {
	Question voicelink.Question `json:"question"`
}

// VoiceAnswerResult is what the words mean. It is empty when they do not
// answer the request.
type VoiceAnswerResult struct {
	Answer voicelink.Answer `json:"answer"`
}

// VoiceModelsRequest asks an account for its models of one voice job
// ("realtime", "speech" or "transcription").
type VoiceModelsRequest struct {
	AccountID string `json:"account_id"`
	Kind      string `json:"kind"`
}

// VoiceModelsResult is the list of an account, in its order.
type VoiceModelsResult struct {
	Models []voicelink.Model `json:"models"`
}

type CommitModelResult struct {
	Model string `json:"model"`
}
