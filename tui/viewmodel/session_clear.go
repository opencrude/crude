package viewmodel

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/agent/prompthistory"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace"
)

const sessionClearOverlay ui.OverlayID = "session-clear"

type sessionClearPreviewMsg struct {
	owner      shellport.Workspace
	generation uint64
	plans      []coreprotocol.SessionClearPlan
	err        error
}

type sessionClearedMsg struct {
	owner         shellport.Workspace
	generation    uint64
	err, draftErr error
	cleared       []string
	keepPrompts   bool
}

// agentDeleteSession is the saved conversation that Delete agent… removes
// for an Agents row: a saved agent, or an open main agent with its
// subagents. A subagent belongs to its main agent's conversation, so it has
// no Delete of its own. Errand is permanent, and an Incognito agent is
// removed when it is terminated.
func (m *App) agentDeleteSession(item ui.ListItem) string {
	if _, child := item.Payload.(previousChildTarget); child {
		return ""
	}
	if id, ok := strings.CutPrefix(item.ID, sidebarItemPreviousPrefix); ok {
		return id
	}
	id, ok := strings.CutPrefix(item.ID, "agent:")
	if !ok || m.ws == nil || m.ws.AgentMgr() == nil {
		return ""
	}
	if node := m.ws.AgentMgr().Node(id); node == nil || node.Parent != nil {
		return ""
	}
	session := m.ws.SessionsByAgent()[id]
	if session == nil || session.Incognito || workspace.SessionIsErrand(session) {
		return ""
	}
	return session.SessionID
}

func (m *App) previewSessionClear(ids ...string) tea.Cmd {
	service, ok := m.ws.(shellport.SessionCleaner)
	if !ok {
		m.Feedback.NotifyInfo("Connect to the core to delete an agent.")
		return nil
	}
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result := sessionClearPreviewMsg{owner: owner, generation: gen}
		for _, id := range ids {
			plan, err := service.PreviewSessionClear(ctx, id)
			if err != nil {
				result.err = err
				break
			}
			if plan.SessionID != id || len(result.plans) > 0 && plan.Keep != result.plans[0].Keep {
				result.err = errors.New("the selection or the delete settings changed. Review the agents again")
				break
			}
			result.plans = append(result.plans, plan)
		}
		return result
	}
}

func (m *App) showSessionClearPreview(msg sessionClearPreviewMsg) {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return
	}
	if msg.err != nil {
		m.showOperationError("The agent cannot be deleted", msg.err)
		return
	}
	if len(msg.plans) == 0 {
		return
	}
	plan := msg.plans[0]
	var remove, keep []string
	remove = append(remove, "conversation, attachments and notices")
	for _, item := range []struct {
		name string
		keep bool
	}{{"saved prompts", plan.Keep.KeepPrompts}, {"memories and learning", plan.Keep.KeepMemory}, {"Board history", plan.Keep.KeepBoard}} {
		if item.keep {
			keep = append(keep, item.name)
		} else {
			remove = append(remove, item.name)
		}
	}
	detail := "Remove: " + strings.Join(remove, ", ") + ".\n"
	if len(keep) > 0 {
		detail += "Keep: " + strings.Join(keep, ", ") + ".\n"
	}
	detail += "Project files and file restore points stay. You cannot undo this."
	if len(msg.plans) > 1 {
		detail += "\nCrude stops at the first error."
	}
	reviewBatch(m, sessionClearOverlay, "Delete", "agent", detail, msg.plans, func(p coreprotocol.SessionClearPlan) string { return p.Label }, func(plans []coreprotocol.SessionClearPlan) tea.Cmd {
		service := msg.owner.(shellport.SessionCleaner)
		client := m.composer.draftClient
		records := make([]*composerDraftRecord, len(plans))
		if client != nil {
			for i, p := range plans {
				records[i] = client.record(p.SessionID)
			}
		}
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
			defer cancel()
			result := sessionClearedMsg{owner: msg.owner, generation: msg.generation, keepPrompts: plan.Keep.KeepPrompts}
			for i, p := range plans {
				if err := service.ClearSession(ctx, coreprotocol.SessionClearRequest{SessionID: p.SessionID, Token: p.Token}); err != nil {
					result.err = err
					break
				}
				result.cleared = append(result.cleared, p.SessionID)
				if records[i] != nil {
					result.draftErr = errors.Join(result.draftErr, records[i].forget(client, ctx))
				}
			}
			return result
		}
	})
}

func (m *App) applySessionCleared(msg sessionClearedMsg) tea.Cmd {
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}

	// The details of a deleted agent have nothing left to show.
	if p := m.hub.agents; p != nil && p.detail != nil && slices.Contains(msg.cleared, p.detail.sessionID) {
		m.closeWorkspaceAgentDetails()
	}
	if !msg.keepPrompts {
		project := m.ws.RootPath()
		m.forgetPromptReplica(func(entry prompthistory.Entry) bool {
			return slices.Contains(msg.cleared, entry.SessionID) && entry.Project == project
		})
	}
	if msg.err != nil {
		headline := "Could not finish deleting the agent"
		if len(msg.cleared) > 0 {
			headline = fmt.Sprintf("Deleted %d agents before the operation stopped", len(msg.cleared))
		}
		m.showOperationError(headline, errors.Join(msg.err, msg.draftErr))
	} else if msg.draftErr != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Agent deleted. Crude could not delete the draft for it in this window", usertext.Reason(msg.draftErr)), usertext.Detail(msg.draftErr))
	} else if len(msg.cleared) > 1 {
		m.Feedback.NotifyInfo(fmt.Sprintf("Deleted %d agents.", len(msg.cleared)))
	} else {
		m.Feedback.NotifyInfo("Agent deleted.")
	}
	return tea.Batch(m.loadRemotePromptHistory(), m.refreshMemoryBrowser())
}
