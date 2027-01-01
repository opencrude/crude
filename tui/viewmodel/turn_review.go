package viewmodel

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/core/shellport"
	historyscreen "crude/tui/screens/localhistory"
	"crude/tui/screens/shellchat"
	"crude/workspace/agentstate"
	"crude/workspace/localhistory"
	"crude/workspace/transcript"
)

// A projection owns only the summary of the last finished turn. Reviews
// opened from it retain their own immutable scope when a new turn starts.
type turnReviewRead struct {
	owner                      shellport.Workspace
	generation, turn, revision uint64
	source                     *transcript.Conversation
	cancel                     context.CancelFunc
	data                       shellchat.TurnReview
}

type turnReviewMsg struct {
	read *turnReviewRead
	data shellchat.TurnReview
}

func (p *subPaneProjection) clearTurnReview() {
	if p.review != nil && p.review.cancel != nil {
		p.review.cancel()
	}
	p.review = nil
}

func (r *turnReviewRead) current(m *App, state *agentstate.State) bool {
	if r == nil || r.owner != m.ws || r.generation != m.workspaces.switchGen.Load() || state == nil || state.IsActive() || state.TurnIdentity.Generation != r.turn || state.Messages != r.source {
		return false
	}
	if state.RuntimeIdentity().RunID != r.data.RunID {
		return false
	}
	return r.data.RunID != "" || r.revision == state.Messages.Version()
}

func (m *App) turnReview(p *subPaneProjection, agentID string, active bool) shellchat.TurnReview {
	var empty shellchat.TurnReview
	node := m.ws.AgentMgr().Node(agentID)
	if active || node == nil || node.State == nil || node.State.IsActive() || node.State.Cancelling || node.State.Messages.Empty() {
		p.clearTurnReview()
		return empty
	}
	state := node.State
	if p.review.current(m, state) {
		return p.review.data
	}
	p.clearTurnReview()
	owner := m.ws.SessionForAgent(agentID)
	if owner == nil || owner.SessionID == "" || owner.Incognito {
		return empty
	}
	r := &turnReviewRead{owner: m.ws, generation: m.workspaces.switchGen.Load(), source: state.Messages, turn: state.TurnIdentity.Generation, revision: state.Messages.Version()}
	p.review = r
	data := shellchat.TurnReview{AgentID: agentID, SessionID: owner.SessionID, RunID: state.RuntimeIdentity().RunID}
	if data.RunID == "" {
		data.MessageID = state.Messages.LastPromptID()
	}
	r.data = data
	if data.RunID == "" && data.MessageID == "" || !m.ws.LoadAppSettings().LocalHistory.EnabledValue() {
		return empty
	}
	store := m.ws.LocalHistory()
	if store == nil {
		return empty
	}
	q := localhistory.AgentReceiptQuery{SessionID: data.SessionID, AgentID: agentID, RunID: data.RunID, MessageID: data.MessageID, SummaryOnly: true}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	r.cancel = cancel
	m.runDetachedAsyncCmd(m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		page, err := store.AgentReceipts(ctx, q)
		if err != nil {
			data.Failed = true
		} else {
			data.Files, data.Added, data.Removed, data.Partial = page.Files, page.Added, page.Removed, page.Partial
		}
		return turnReviewMsg{read: r, data: data}
	}))
	return empty
}

func (m *App) applyTurnReview(msg turnReviewMsg) {
	if msg.read == nil || msg.read.owner != m.ws || msg.read.generation != m.workspaces.switchGen.Load() {
		return
	}
	p := m.subPaneProjections.Existing(msg.data.AgentID)
	node := m.ws.AgentMgr().Node(msg.data.AgentID)
	if p == nil || node == nil || p.review != msg.read || !msg.read.current(m, node.State) {
		return
	}
	p.review.cancel = nil
	p.review.data = msg.data
	p.finishedReview = p.review
	if msg.data.Files != 0 || msg.data.Failed {
		m.rootHost.MarkLayout()
		m.forceFrame()
	}
}

func (m *App) openTurnReview(review shellchat.TurnReview) tea.Cmd {
	p := m.subPaneProjections.Existing(review.AgentID)
	node := m.ws.AgentMgr().Node(review.AgentID)
	if p == nil || node == nil || !p.review.current(m, node.State) || p.review.data != review || review.RunID == "" && review.MessageID == "" {
		return nil
	}
	if review.Failed {
		p.clearTurnReview()
		m.forceFrame()
		return nil
	}
	return m.openHistoryEdits(historyscreen.AgentRef{SessionID: review.SessionID, AgentID: review.AgentID, Name: m.agentLabel(node), RunID: review.RunID, MessageID: review.MessageID})
}
