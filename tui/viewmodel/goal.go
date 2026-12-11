package viewmodel

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	"crude/tui/screens/decision"
	"crude/tui/tools"
	"crude/types/conversation"
	"crude/workspace"
)

type goalActionResultMsg struct {
	owner      shellport.Workspace
	generation uint64
	agentID    string
	action     string
	err        error
}

const goalUsage = "/goal <objective> starts a goal; /goal pause, resume, edit or clear manage it."

// goalCommand handles /goal. The goal belongs to the selected session's main
// agent, which keeps working on it across turns until an independent
// verifier confirms it.
func (m *App) goalCommand(agentID, argument string) tea.Cmd {
	if agentID == "" {
		m.Feedback.NotifyError("No active session")
		return nil
	}
	if node := m.ws.AgentMgr().OrchestratorFor(agentID); node != nil {
		agentID = node.ID
	}
	argument = strings.TrimSpace(argument)
	verb, rest, _ := strings.Cut(argument, " ")
	goal, exists := m.ws.GoalForAgent(agentID)
	switch strings.ToLower(verb) {
	case "":
		if !exists {
			m.openSessionInfo("Goal", "No goal is set.\n\n"+goalUsage+"\n\nA goal continues across turns and completes only after independent verification.")
			return nil
		}
		m.openSessionInfo("Goal", goalDetails(goal, m.ws.PlanModeForAgent(agentID)))
		return nil
	case workspace.GoalPause, workspace.GoalResume, workspace.GoalClear:
		if rest == "" {
			return m.goalAction(agentID, strings.ToLower(verb), "")
		}
	case workspace.GoalEdit:
		if !exists {
			m.Feedback.NotifyError("No goal to edit. " + goalUsage)
			return nil
		}
		if strings.TrimSpace(rest) == "" {
			// Editing starts from the current objective, in the composer.
			m.composer.input.SetReferenceDraft("/goal edit "+goal.Objective, nil)
			return nil
		}
		return m.goalAction(agentID, workspace.GoalEdit, rest)
	}
	if exists && goal.Unfinished() {
		m.openSessionDecision(agentID, "Goal", decision.Spec{
			Purpose: "goal_replace", Title: "Replace the current goal?", Hint: "The current goal stops; the new one starts now.",
			Facts: []decision.Fact{
				{Label: "Current", Value: goal.Objective},
				{Label: "New", Value: argument},
			},
			Confirm:        decision.Answer{Label: "Replace goal", Shortcut: "y"},
			Cancel:         decision.Answer{Label: "Keep current", Shortcut: "n"},
			SemanticsLabel: "Replace the current goal",
		}, true)
		if projection := m.activeSessionProjection(); projection != nil {
			projection.decisionData = argument
		}
		return nil
	}
	return m.goalAction(agentID, workspace.GoalSet, argument)
}

func (m *App) goalAction(agentID, action, objective string) tea.Cmd {
	owner, generation := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		_, _, err := owner.GoalAction(agentID, action, objective)
		return goalActionResultMsg{owner: owner, generation: generation, agentID: agentID, action: action, err: err}
	}
}

// applyGoalActionResult reports only failures: the change itself appears as
// a transcript row and in the header in every shell.
func (m *App) applyGoalActionResult(msg goalActionResultMsg) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() || msg.err == nil {
		return
	}
	m.Feedback.NotifyFailure("Could not change the goal", msg.err)
}

// offerGoalResume asks, when a session opens with a goal that is not being
// worked on (paused, blocked, or waiting after a reopen or fork), whether to
// continue it.
func (m *App) offerGoalResume(agentID string) {
	if m.queueCoreRestartStartup(agentID) {
		return
	}
	if goal, ok := m.ws.GoalForAgent(agentID); ok && goalCanResume(goal) {
		m.offerSessionDecision(func(focus bool) {
			latest, ok := m.ws.GoalForAgent(agentID)
			if ok && latest.ID == goal.ID && goalCanResume(latest) {
				m.showGoalResume(agentID, latest, focus)
			}
		})
	}
}

func goalCanResume(goal conversation.Goal) bool {
	return goal.Status == conversation.GoalPaused || goal.Status == conversation.GoalBlocked || goal.Status == conversation.GoalActive && goal.Waiting
}

func (m *App) showGoalResume(agentID string, goal conversation.Goal, focus bool) {
	if m.ws.SessionsByAgent()[agentID] != m.ActiveSession {
		return
	}
	facts := []decision.Fact{{Label: "Objective", Value: goal.Objective}, {Label: "Status", Value: tools.GoalStatusLabel(goal)}}
	if goal.Reason != "" {
		facts = append(facts, decision.Fact{Label: "Why", Value: goal.Reason})
	}
	m.openSessionDecision(agentID, "Goal", decision.Spec{
		Purpose: "goal_resume", Title: "Resume the goal?", Hint: "Not now keeps it; /goal resume continues it later.",
		Facts:          facts,
		Confirm:        decision.Answer{Label: "Resume goal", Shortcut: "y"},
		Cancel:         decision.Answer{Label: "Not now", Shortcut: "n"},
		SemanticsLabel: "Resume the session goal",
		ReviewFirst:    true,
	}, focus)
}

func goalDetails(goal conversation.Goal, planMode bool) string {
	status := tools.GoalStatusLabel(goal)
	if planMode && goal.Status == conversation.GoalActive && !goal.Verifying && !goal.Waiting {
		status = "active; automatic continuation waits for Plan mode to end"
	}
	var text strings.Builder
	fmt.Fprintf(&text, "Snapshot · reopen /goal to refresh\n\nStatus: %s\n", status)
	if goal.TimeUsed >= time.Second {
		fmt.Fprintf(&text, "Active time: %s\n", tools.FormatGoalDuration(goal.TimeUsed))
	}
	if goal.TokenBudget > 0 {
		fmt.Fprintf(&text, "Tokens: %s / %s\n", tools.FormatGoalTokens(goal.TokensUsed), tools.FormatGoalTokens(goal.TokenBudget))
	} else if goal.TokensUsed > 0 {
		fmt.Fprintf(&text, "Tokens: %s\n", tools.FormatGoalTokens(goal.TokensUsed))
	}
	text.WriteString("\nObjective\n")
	text.WriteString(goal.Objective)
	if goal.Reason != "" {
		text.WriteString("\n\n")
		text.WriteString(goal.Reason)
	}
	text.WriteString("\n\n" + goalUsage)
	return text.String()
}

// goalHeaderText labels the selected session's goal in the header.
func (m *App) goalHeaderText(agentID string) string {
	goal, ok := m.ws.GoalForAgent(agentID)
	if !ok {
		return ""
	}
	label := tools.GoalStatusLabel(goal)
	if m.ws.PlanModeForAgent(agentID) && goal.Status == conversation.GoalActive && !goal.Verifying && !goal.Waiting {
		label = "plan wait"
	}
	return "Goal · " + label
}
