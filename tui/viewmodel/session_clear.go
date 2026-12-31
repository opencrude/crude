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
	"crude/agent/session"
	"crude/core/coreprotocol"
	"crude/core/shellport"
	"crude/tui/input"
	"crude/tui/ui"
	"crude/types/usertext"
	"crude/workspace"
)

const sessionClearOverlay ui.OverlayID = "session-clear"

// Only the composer asks for a replacement. A row deletion, including a
// batch with just one item, must never start another agent.
type sessionReplacement struct {
	source   *workspace.Session
	pane     paneMenuOwner
	next     newAgentRequest
	sequence uint64
}

type sessionClearPreviewMsg struct {
	owner      shellport.Workspace
	generation uint64
	plans      []coreprotocol.SessionClearPlan
	err        error
	replace    *sessionReplacement
}

type sessionClearedMsg struct {
	owner         shellport.Workspace
	generation    uint64
	err, draftErr error
	cleared       []string
	keepPrompts   bool
	replace       *sessionReplacement
	copies        attachmentCopies // of the prompt that moves to the new agent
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
	return m.reviewSessionClear(nil, ids...)
}

func (m *App) previewAgentReplacement() tea.Cmd {
	source := m.ActiveSession
	tab := m.Win.ActiveTab()
	if tab == nil || source.AgentID == "" || tab.Title != m.agentTabTitle(source.AgentID) {
		m.Feedback.NotifyInfo("Open the main agent to clear this conversation.")
		return nil
	}
	next := newAgentRequest{incognito: source.Incognito, afterClear: true}
	if source.Settings != nil {
		chosen := source.Settings.Overrides[session.CategoryDefault]
		next.lead = sessionLead{role: source.Settings.Effective.SessionMainAgent, account: chosen.AccountID, model: chosen.Model}
	}
	return m.reviewSessionClear(&sessionReplacement{source: source, pane: m.paneOwner(tab.ID, tab.Group), next: next}, source.SessionID)
}

func (m *App) reviewSessionClear(replace *sessionReplacement, ids ...string) tea.Cmd {
	service, ok := m.ws.(shellport.SessionCleaner)
	if !ok {
		m.Feedback.NotifyInfo("Connect to the core to delete an agent.")
		return nil
	}
	owner, gen := m.ws, m.workspaces.switchGen.Load()
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		result := sessionClearPreviewMsg{owner: owner, generation: gen, replace: replace}
		for _, id := range ids {
			plan, err := service.PreviewSessionClear(ctx, id)
			if err != nil {
				result.err = err
				break
			}
			if plan.SessionID != id || len(result.plans) > 0 && plan.Keep != result.plans[0].Keep ||
				plan.Incognito != (replace != nil && replace.next.incognito) {
				result.err = usertext.InputError("The selection or the delete settings changed. Review the agents again.")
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
		title := "The agent cannot be deleted"
		if msg.replace != nil {
			title = "Could not clear the conversation"
		}
		m.showOperationError(title, msg.err)
		return
	}
	if len(msg.plans) == 0 {
		return
	}
	plan := msg.plans[0]
	verb, noun := "Delete", "agent"
	detail := clearReviewDetail(plan)
	if msg.replace != nil {
		verb, noun = "Clear", "conversation"
		if !plan.Incognito {
			detail += "Crude starts a new agent in this pane.\n"
		}
		if model := m.draftModel(plan.SessionID); model != nil && model.Value() != "" {
			detail += "The prompt that you are writing moves to the new agent.\n"
		}
	}
	detail += "Project files and file restore points stay. You cannot undo this."
	if len(msg.plans) > 1 {
		detail += "\nCrude stops at the first error."
	}
	name := func(p coreprotocol.SessionClearPlan) string { return p.Label }
	if msg.replace != nil {
		// The question is about the conversation, not about its agent.
		detail = plan.Label + "\n" + detail
		name = func(coreprotocol.SessionClearPlan) string { return "" }
	}
	reviewBatch(m, sessionClearOverlay, verb, noun, detail, msg.plans, name, func(plans []coreprotocol.SessionClearPlan) tea.Cmd {
		if r := msg.replace; r != nil {
			if !r.pane.valid(m) || m.ActiveSession != r.source || m.ws.SessionsByID()[plan.SessionID] != r.source ||
				r.source.Incognito != r.next.incognito || m.sessions.lifecyclePending || m.workspaces.attachPending {
				m.showOperationFailure("Conversation not cleared", "Open the agent and run /clear again.")
				return nil
			}
			if model := m.draftModel(r.source.SessionID); model != nil && model.HasPendingPastes() {
				m.showOperationFailure("Conversation not cleared", "An attachment of your prompt is still loading. Wait for it, then run /clear again.")
				return nil
			}
			r.next.draft = m.carryDraft(r.source)
			m.sessions.lifecycleSequence++
			r.sequence = m.sessions.lifecycleSequence
			m.sessions.lifecyclePending = true
			m.sessions.replacingTab = r.pane.tab
		}
		return m.clearReviewedSessions(msg, plans)
	})
}

func clearReviewDetail(plan coreprotocol.SessionClearPlan) string {
	if plan.Incognito {
		return "Crude removes this conversation and its attachments, then starts a new Incognito agent.\n"
	}
	var remove, keep []string
	remove = append(remove, "conversation", "attachments", "notices")
	for _, item := range []struct {
		name string
		keep bool
	}{{"saved prompts", plan.Keep.KeepPrompts}, {"memories", plan.Keep.KeepMemory}, {"Board history", plan.Keep.KeepBoard}} {
		if item.keep {
			keep = append(keep, item.name)
		} else {
			remove = append(remove, item.name)
		}
	}
	detail := "Crude removes the " + listing(remove) + ".\n"
	if len(keep) > 0 {
		detail += "It keeps the " + listing(keep) + ".\n"
	}
	return detail
}

// listing joins names as a sentence does: a, b and c.
func listing(names []string) string {
	last := len(names) - 1
	if last <= 0 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:last], ", ") + " and " + names[last]
}

func (m *App) clearReviewedSessions(msg sessionClearPreviewMsg, plans []coreprotocol.SessionClearPlan) tea.Cmd {
	service := msg.owner.(shellport.SessionCleaner)
	client := m.composer.draftClient
	records := make([]*composerDraftRecord, len(plans))
	if client != nil {
		for i, p := range plans {
			records[i] = client.record(p.SessionID)
		}
	}
	var prompt input.PromptFragment
	if msg.replace != nil && msg.replace.next.draft != nil {
		prompt = msg.replace.next.draft.fragment
	}
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		result := sessionClearedMsg{owner: msg.owner, generation: msg.generation, keepPrompts: plans[0].Keep.KeepPrompts, replace: msg.replace}
		// Before anything is removed: an attachment that cannot be read stops
		// the clear.
		if result.copies, result.err = copyAttachments(ctx, prompt); result.err != nil {
			return result
		}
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
}

func (m *App) applySessionCleared(msg sessionClearedMsg) tea.Cmd {
	m.settleDraftSource(msg) // also after a switch to another workspace
	if msg.owner != m.ws || msg.generation != m.workspaces.switchGen.Load() {
		return nil
	}
	if r := msg.replace; r != nil && (!m.sessions.lifecyclePending || r.sequence != m.sessions.lifecycleSequence) {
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
	var start tea.Cmd
	if r := msg.replace; r != nil {
		m.sessions.lifecyclePending = false
		if msg.err != nil || len(msg.cleared) != 1 {
			m.sessions.replacingTab = 0
		} else {
			destination := r.pane
			destination.tab = 0 // The reviewed tab is gone. Keep its pane.
			if destination.valid(m) && !m.workspaces.attachPending {
				start = m.startRemoteLifecycle("", r.next, destination)
			} else {
				m.showOperationFailure("Conversation cleared", "The pane closed. Start a new agent in another pane.")
			}
		}
	}
	if msg.err != nil {
		headline := "Could not finish deleting the agent"
		if msg.replace != nil {
			headline = "Could not finish clearing the conversation"
		}
		if len(msg.cleared) > 0 {
			headline = fmt.Sprintf("Deleted %d agents before the operation stopped", len(msg.cleared))
		}
		m.showOperationError(headline, errors.Join(msg.err, msg.draftErr))
	} else if msg.draftErr != nil {
		m.Feedback.NotifyErrorDetail(usertext.Join("Agent deleted. Crude could not delete the draft for it in this window", usertext.Reason(msg.draftErr)), usertext.Detail(msg.draftErr))
	} else if len(msg.cleared) > 1 {
		m.Feedback.NotifyInfo(fmt.Sprintf("Deleted %d agents.", len(msg.cleared)))
	} else if msg.replace == nil {
		m.Feedback.NotifyInfo("Agent deleted.")
	}
	return tea.Batch(start, m.loadRemotePromptHistory(), m.refreshMemoryBrowser())
}
