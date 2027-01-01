package viewmodel

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	tea "charm.land/bubbletea/v2"

	"crude/tui/screens/details"
	historyscreen "crude/tui/screens/localhistory"
	"crude/workspace/localhistory"
)

const detailsFileLimit = 8

// A read is tied to the settled review, not to the next turn being written.
type detailsChanges struct {
	requested, shown *turnReviewRead
	rows             []details.Row
	receipts         map[string]localhistory.AgentReceiptQuery
}

type detailsChangesMsg struct {
	read     uint64
	review   *turnReviewRead
	rows     []details.Row
	receipts map[string]localhistory.AgentReceiptQuery
}

func (m *App) detailsReview() *turnReviewRead {
	chat := &m.details.chat
	if chat.node == nil || chat.owner == nil || chat.owner.Incognito || m.subPaneProjections == nil {
		return nil
	}
	p := m.subPaneProjections.Existing(chat.node.ID)
	if p == nil {
		return nil
	}
	r := p.finishedReview
	if r == nil || r.owner != m.ws || r.generation != m.workspaces.switchGen.Load() || r.data.SessionID != chat.owner.SessionID || r.data.AgentID != chat.node.ID || chat.node.State == nil || r.source != chat.node.State.Messages {
		return nil
	}
	return r
}

func (m *App) readDetailsChanges() tea.Cmd {
	d := &m.details
	changes := &d.chat.changes
	review := m.detailsReview()
	if review == changes.requested {
		return nil
	}
	d.cancelRead()
	if review == nil || review.data.Files == 0 || review.data.Failed {
		*changes = detailsChanges{requested: review}
		return nil
	}
	store := m.ws.LocalHistory()
	if store == nil {
		return nil
	}
	changes.requested = review
	data := review.data
	q := localhistory.AgentReceiptQuery{SessionID: data.SessionID, AgentID: data.AgentID, RunID: data.RunID, MessageID: data.MessageID}
	root := m.ws.RootPath()
	msg := detailsChangesMsg{review: review, read: d.read, receipts: make(map[string]localhistory.AgentReceiptQuery)}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	d.cancel = cancel
	return m.clientIOCommand(ctx, func(ctx context.Context) tea.Msg {
		defer cancel()
		page, err := store.AgentReceipts(ctx, q)
		if err != nil {
			return nil
		}
		// Read at most the eight visible immutable pairs, one at a time.
		// The same preparation as the History preview supplies their counts.
		for _, change := range page.Changes {
			if ctx.Err() != nil {
				return nil
			}
			if len(msg.rows) == detailsFileLimit {
				break
			}
			if len(msg.rows) > 0 && msg.rows[len(msg.rows)-1].FilePath == change.Path {
				continue
			}
			exact := q
			exact.OperationID, exact.Path = change.OperationID, change.Path
			key := "edit:" + historyscreen.ReceiptKey(exact)
			row := details.Row{ID: key, FilePath: change.Path, Label: filepath.Base(change.Path), Value: change.Path, Compact: true, Action: true}
			if pair, err := store.AgentReceipts(ctx, exact); err == nil && len(pair.Changes) == 1 && pair.Changes[0].File != nil {
				if files, err := prepareHistoryFiles(ctx, root, []localhistory.EventFile{*pair.Changes[0].File}); err == nil && len(files) == 1 {
					row.Added, row.Removed = files[0].Added, files[0].Removed
				}
			}
			msg.rows = append(msg.rows, row)
			msg.receipts[key] = exact
		}
		if data.Files > detailsFileLimit {
			msg.rows = append(msg.rows, details.Row{ID: "all-edits", Label: fmt.Sprintf("Show all %d files", data.Files), Action: true})
		}
		if ctx.Err() != nil {
			return nil
		}
		return msg
	})
}

func (m *App) applyDetailsChanges(msg detailsChangesMsg) {
	d := &m.details
	if !d.open || d.read != msg.read || m.detailsChatChanged() || msg.review == nil || msg.review != m.detailsReview() || msg.review != d.chat.changes.requested {
		return
	}
	d.cancel = nil
	d.chat.changes = detailsChanges{requested: msg.review, shown: msg.review, rows: msg.rows, receipts: msg.receipts}
}

func (m *App) openDetailsChange(id string) tea.Cmd {
	chat := &m.details.chat
	changes := chat.changes
	exact, ok := changes.receipts[id]
	if !ok && id != "all-edits" || changes.shown == nil || changes.shown != m.detailsReview() {
		return nil
	}
	data := changes.shown.data
	ref := historyscreen.AgentRef{AgentID: data.AgentID, SessionID: data.SessionID, RunID: data.RunID, MessageID: data.MessageID, Name: m.agentLabel(chat.node)}
	m.detailsDestination()
	cmd := m.openHistoryEdits(ref)
	if ok && m.history.panel != nil {
		m.history.panel.RevealReceipt(exact)
	}
	return cmd
}
