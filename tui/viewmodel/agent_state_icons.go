package viewmodel

import (
	"strings"

	"crude/agent/sessiondb"
	"crude/tui/ui"
	"crude/types/statuscenter"
	"crude/workspace/agentstate"
)

// agentState is the one presentation of an agent's state. Agent tabs, the
// Agents view, the Workspace panel and saved agents use it, so a shape has
// one meaning everywhere. Word is the short text beside the icon; an idle
// agent shows its own icon and no word.
type agentState struct {
	icon ui.ActionIcon
	tone ui.SemanticColor
	word string
	// rank orders Current agents: what waits for the person first, idle last.
	rank int
	// working agents breathe in their tab instead of showing the play icon.
	working bool
	idle    bool
}

// Ranks, most urgent first.
const (
	agentRankNeedsYou = iota
	agentRankProblem
	agentRankWorking
	agentRankBackground
	agentRankPaused
	agentRankIdle
)

var (
	agentRunningIcon    = ui.ActionIcon{Text: ">", Nerd: "\uf04b"} // nf-fa-play
	agentQuestionIcon   = ui.ActionIcon{Text: "?", Nerd: "\uf128"} // nf-fa-question
	agentApprovalIcon   = ui.ActionIcon{Text: "!", Nerd: "\uf132"} // nf-fa-shield
	agentAttentionIcon  = ui.ActionIcon{Text: "!", Nerd: "\uf0f3"} // nf-fa-bell
	agentRetryIcon      = ui.ActionIcon{Text: "~", Nerd: "\uf021"} // nf-fa-refresh
	agentCompactIcon    = ui.ActionIcon{Text: "=", Nerd: "\uf066"} // nf-fa-compress
	agentSubagentsIcon  = ui.ActionIcon{Text: ">", Nerd: "\uf0e8"} // nf-fa-sitemap
	agentBackgroundIcon = ui.ActionIcon{Text: "$", Nerd: ui.JobsIcon.Nerd}
	agentStoppingIcon   = ui.ActionIcon{Text: "#", Nerd: "\uf04d"}  // nf-fa-stop
	agentPausedIcon     = ui.ActionIcon{Text: "||", Nerd: "\uf04c"} // nf-fa-pause
	agentFinishedTone   = ui.ColorSuccess
	agentNeedsYouTone   = ui.ColorWarning
	agentProgressTone   = ui.ColorAccent
	agentQuietTone      = ui.ColorMuted
	agentRunningTone    = ui.ColorSuccess
	agentProblemTone    = ui.ColorError
	agentBackgroundTone = ui.ColorAccent
)

// stateFailed is the word of a run that ended with an error.
const stateFailed = "failed"

// stateOfAgentPhase maps one live phase.
func stateOfAgentPhase(status statuscenter.AgentStatusSnapshot) agentState {
	switch status.Phase {
	case statuscenter.AgentQuestion:
		return agentState{icon: agentQuestionIcon, tone: agentNeedsYouTone, word: "question", rank: agentRankNeedsYou}
	case statuscenter.AgentApproval:
		return agentState{icon: agentApprovalIcon, tone: agentNeedsYouTone, word: "approval", rank: agentRankNeedsYou}
	case statuscenter.AgentNeedsAttention:
		return agentState{icon: agentAttentionIcon, tone: agentNeedsYouTone, word: "needs you", rank: agentRankNeedsYou}
	case statuscenter.AgentFailed:
		return agentState{icon: ui.ErrorIcon, tone: agentProblemTone, word: stateFailed, rank: agentRankProblem}
	case statuscenter.AgentRetrying:
		return agentState{icon: agentRetryIcon, tone: agentNeedsYouTone, word: "retrying", rank: agentRankProblem}
	case statuscenter.AgentRecovering:
		return agentState{icon: agentRetryIcon, tone: agentProgressTone, word: "recovering", rank: agentRankWorking}
	case statuscenter.AgentCompacting:
		return agentState{icon: agentCompactIcon, tone: agentProgressTone, word: "compacting", rank: agentRankWorking}
	case statuscenter.AgentChildren:
		return agentState{icon: agentSubagentsIcon, tone: agentProgressTone, word: "subagents", rank: agentRankWorking}
	case statuscenter.AgentCancelling:
		return agentState{icon: agentStoppingIcon, tone: agentQuietTone, word: "stopping", rank: agentRankWorking}
	case statuscenter.AgentOpening, statuscenter.AgentSending, statuscenter.AgentPreparing, statuscenter.AgentUploading,
		statuscenter.AgentWaiting, statuscenter.AgentThinking, statuscenter.AgentResponding, statuscenter.AgentTool:
		return agentState{icon: agentRunningIcon, tone: agentRunningTone, word: "running", rank: agentRankWorking, working: true}
	case statuscenter.AgentBackground:
		return agentState{icon: agentBackgroundIcon, tone: agentBackgroundTone, word: "background", rank: agentRankBackground}
	case statuscenter.AgentInterrupted:
		return agentState{icon: agentPausedIcon, tone: agentQuietTone, word: "paused", rank: agentRankPaused}
	case statuscenter.AgentCancelled:
		return agentState{icon: agentPausedIcon, tone: agentQuietTone, word: "cancelled", rank: agentRankPaused}
	case statuscenter.AgentCompleted:
		return agentState{icon: ui.SuccessIcon, tone: agentFinishedTone, word: "finished", rank: agentRankIdle}
	}
	return agentState{tone: agentQuietTone, rank: agentRankIdle, idle: true}
}

// liveAgentState reads the agent's published phase and corrects it with the
// node's own run flags, which change before the next status publication.
func (m *App) liveAgentState(node *agentstate.Node) agentState {
	if node == nil {
		return stateOfAgentPhase(statuscenter.AgentStatusSnapshot{})
	}
	status, _ := m.ws.Status().Agent(node.ID)
	if node.State != nil {
		if node.State.Cancelling {
			status.Phase = statuscenter.AgentCancelling
		} else if node.IsActive() && (status.Phase == "" || status.Phase == statuscenter.AgentIdle || status.Phase == statuscenter.AgentBackground ||
			status.Phase == statuscenter.AgentCompleted || status.Phase == statuscenter.AgentCompactionResult) {
			status.Phase = statuscenter.AgentPreparing
		}
	}
	if status.Phase == "" && node.IsCompleted() {
		status.Phase = statuscenter.AgentCompleted
	}
	return stateOfAgentPhase(status)
}

// tabStatus shows the same state in a chat tab. The icon of its model breathes
// while the agent works. A state that a person must see takes the place of the
// icon, so the tab keeps its width and the tabs beside it do not move.
func (s agentState) tabStatus(icon string) ui.TabStatus {
	switch {
	case s.working:
		return ui.TabStatus{NerdIcon: firstNonempty(icon, ui.AgentIcon.Nerd), Color: agentProgressTone, Pulse: true}
	case s.idle:
		return ui.TabStatus{NerdIcon: firstNonempty(icon, ui.AgentIcon.Nerd), Color: agentQuietTone}
	}
	return ui.TabStatus{NerdIcon: s.icon.Nerd, Color: s.tone}
}

// savedAgentState maps a saved agent's committed outcome. A saved agent is
// never live, so it never shows the play icon: one that stopped before it
// finished shows the pause icon.
func savedAgentState(outcome string) agentState {
	switch strings.ToLower(strings.TrimSpace(outcome)) {
	case "completed":
		return agentState{icon: ui.SuccessIcon, tone: agentFinishedTone, word: "Finished"}
	case "blocked":
		return agentState{icon: ui.WarningIcon, tone: agentNeedsYouTone, word: "Blocked"}
	case "in-progress":
		return agentState{icon: agentPausedIcon, tone: agentQuietTone, word: "Unfinished"}
	}
	return agentState{icon: ui.AgentIcon, tone: agentQuietTone, idle: true}
}

// savedSubagentState maps a saved subagent's last run.
func savedSubagentState(child sessiondb.SavedSubagent) agentState {
	switch child.RunState {
	case "succeeded":
		return agentState{icon: ui.SuccessIcon, tone: agentFinishedTone, word: "Finished"}
	case "failed":
		return agentState{icon: ui.ErrorIcon, tone: agentProblemTone, word: "Failed"}
	case "cancelled":
		return agentState{icon: agentPausedIcon, tone: agentQuietTone, word: "Cancelled"}
	case "interrupted":
		return agentState{icon: agentPausedIcon, tone: agentQuietTone, word: "Unfinished"}
	}
	return agentState{icon: ui.AgentIcon, tone: agentQuietTone, idle: true}
}
